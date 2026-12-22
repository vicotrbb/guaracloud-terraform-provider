// SPDX-License-Identifier: MPL-2.0

// Package client is a small client for the Guara Cloud REST API.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-log/tflog"
)

// DefaultBaseURL is the public Guara Cloud API.
const DefaultBaseURL = "https://api.guaracloud.com/api/v1"

const (
	maxAttempts     = 5
	conflictTimeout = 15 * time.Minute
)

// Error is an error response of the API.
type Error struct {
	StatusCode int    `json:"statusCode"`
	Code       string `json:"error"`
	Message    string `json:"message"`
	RequestID  string `json:"requestId"`
	Details    struct {
		Fields map[string][]string `json:"fields"`
	} `json:"details"`

	retryAfter time.Duration
}

func (e *Error) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s (%s, HTTP %d", e.Message, e.Code, e.StatusCode)
	if e.RequestID != "" {
		fmt.Fprintf(&b, ", request ID %s", e.RequestID)
	}
	b.WriteString(")")
	fields := make([]string, 0, len(e.Details.Fields))
	for f := range e.Details.Fields {
		fields = append(fields, f)
	}
	slices.Sort(fields)
	for _, f := range fields {
		fmt.Fprintf(&b, "\n  %s: %s", f, strings.Join(e.Details.Fields[f], "; "))
	}
	return b.String()
}

// IsNotFound reports whether the API said the resource does not exist. The
// generic NOT_FOUND of an unknown route does not count, so that a wrong base
// URL never looks like deleted infrastructure.
func IsNotFound(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.StatusCode == http.StatusNotFound && strings.HasSuffix(e.Code, "_NOT_FOUND")
}

// Client calls the Guara Cloud API.
type Client struct {
	baseURL   string
	apiKey    string
	userAgent string
	http      *http.Client

	// PollInterval is the wait between polls and the base of the retry backoff.
	PollInterval time.Duration

	locks keyedMutex
}

// New returns a client. The base URL must use HTTPS, except for loopback hosts.
func New(baseURL, apiKey, version string) (*Client, error) {
	u, err := url.Parse(baseURL)
	if err != nil {
		return nil, fmt.Errorf("invalid API URL: %w", err)
	}
	ip := net.ParseIP(u.Hostname())
	loopback := u.Hostname() == "localhost" || (ip != nil && ip.IsLoopback())
	if u.Host == "" || (u.Scheme != "https" && (u.Scheme != "http" || !loopback)) {
		return nil, fmt.Errorf("invalid API URL %q: it must be an https:// URL", baseURL)
	}
	return &Client{
		baseURL:      strings.TrimRight(baseURL, "/"),
		apiKey:       apiKey,
		userAgent:    "terraform-provider-guaracloud/" + version,
		PollInterval: 4 * time.Second,
		http: &http.Client{
			Timeout: 60 * time.Second,
			// Go forwards custom headers across redirects, which would leak the API key.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

type envelope[T any] struct {
	Data T `json:"data"`
}

// call sends a request and returns the data of the response.
func call[T any](ctx context.Context, c *Client, method, path string, body any) (T, error) {
	var out envelope[T]
	err := c.do(ctx, method, path, body, &out)
	return out.Data, err
}

// exec sends a request whose response has nothing of interest.
func (c *Client) exec(ctx context.Context, method, path string, body any) error {
	return c.do(ctx, method, path, body, nil)
}

func (c *Client) do(ctx context.Context, method, path string, body, out any) error {
	var payload []byte
	if body != nil {
		var err error
		if payload, err = json.Marshal(body); err != nil {
			return fmt.Errorf("encoding request: %w", err)
		}
	}
	start := time.Now()
	for attempt := 1; ; attempt++ {
		err := c.once(ctx, method, path, payload, out)
		if err == nil {
			return nil
		}
		wait, retry := c.retryDelay(method, err, attempt, time.Since(start))
		if !retry || ctx.Err() != nil {
			return err
		}
		tflog.Debug(ctx, "Retrying Guara Cloud API request", map[string]any{"method": method, "path": path, "attempt": attempt, "wait": wait.String(), "error": err.Error()})
		if sleep(ctx, wait) != nil {
			return err
		}
	}
}

func (c *Client) once(ctx context.Context, method, path string, payload []byte, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.userAgent)
	if c.apiKey != "" {
		req.Header.Set("X-API-Key", c.apiKey)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	// Bodies can hold secrets, so they are never logged.
	tflog.Debug(ctx, "Guara Cloud API request", map[string]any{"method": method, "path": path, "status": resp.StatusCode, "request_id": resp.Header.Get("X-Request-ID")})

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		e := &Error{}
		if json.Unmarshal(raw, e) != nil || e.Code == "" {
			e.Code, e.Message = "UNEXPECTED_RESPONSE", http.StatusText(resp.StatusCode)
		}
		e.StatusCode = resp.StatusCode
		if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil {
			e.retryAfter = time.Duration(s) * time.Second
		}
		return e
	}
	if out == nil || len(raw) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("decoding response of %s %s: %w", method, path, err)
	}
	return nil
}

// retryDelay decides whether a failed request is safe to send again. Creates
// and patches are not idempotent, so they are only repeated when the API
// refused them outright.
func (c *Client) retryDelay(method string, err error, attempt int, elapsed time.Duration) (time.Duration, bool) {
	backoff := c.PollInterval / 4 << (attempt - 1)
	idempotent := method == http.MethodGet || method == http.MethodPut || method == http.MethodDelete

	var e *Error
	if !errors.As(err, &e) {
		return backoff, idempotent && attempt < maxAttempts
	}
	switch {
	case e.StatusCode == http.StatusTooManyRequests:
		return max(e.retryAfter, backoff), attempt < maxAttempts
	case e.StatusCode == http.StatusConflict:
		busy := e.Code == "CONCURRENT_BUILD" || e.Code == "CATALOG_OPERATION_IN_PROGRESS" || e.Code == "SERVICE_MOVE_IN_PROGRESS"
		return c.PollInterval, busy && elapsed < conflictTimeout
	case e.StatusCode == http.StatusRequestTimeout || e.StatusCode >= 500:
		return backoff, idempotent && attempt < maxAttempts
	}
	return 0, false
}

// Poll calls check until it reports done, fails or the context ends.
func (c *Client) Poll(ctx context.Context, what string, check func() (done bool, err error)) error {
	for {
		done, err := check()
		if err != nil || done {
			return err
		}
		if err := sleep(ctx, c.PollInterval); err != nil {
			return fmt.Errorf("waiting for %s: %w", what, err)
		}
	}
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
