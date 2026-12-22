// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type reply struct {
	status int
	body   string
}

// serve answers with each reply in turn, repeating the last one.
func serve(t *testing.T, replies ...reply) (*Client, *int) {
	t.Helper()
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		re := replies[min(calls, len(replies)-1)]
		calls++
		if re.status == http.StatusFound {
			w.Header().Set("Location", "https://example.invalid/")
		}
		w.WriteHeader(re.status)
		_, _ = w.Write([]byte(re.body))
	}))
	t.Cleanup(srv.Close)
	c, err := New(srv.URL, "key", "test")
	if err != nil {
		t.Fatal(err)
	}
	c.PollInterval = time.Millisecond
	return c, &calls
}

func TestRetries(t *testing.T) {
	ok := reply{200, `{"data":{}}`}
	for name, tt := range map[string]struct {
		method  string
		first   reply
		retried bool
	}{
		"read after 503":               {http.MethodGet, reply{503, ""}, true},
		"read after 408":               {http.MethodGet, reply{408, `{"error":"REQUEST_TIMEOUT"}`}, true},
		"create after 503":             {http.MethodPost, reply{503, ""}, false},
		"patch after 408":              {http.MethodPatch, reply{408, `{"error":"REQUEST_TIMEOUT"}`}, false},
		"create after 429":             {http.MethodPost, reply{429, `{"error":"RATE_LIMITED"}`}, true},
		"patch during a build":         {http.MethodPatch, reply{409, `{"error":"CONCURRENT_BUILD"}`}, true},
		"create with a taken name":     {http.MethodPost, reply{409, `{"error":"PROJECT_NAME_ALREADY_EXISTS"}`}, false},
		"read of a missing object":     {http.MethodGet, reply{404, `{"error":"PROJECT_NOT_FOUND"}`}, false},
		"read with an invalid key":     {http.MethodGet, reply{401, `{"error":"INVALID_API_KEY"}`}, false},
		"redirect is never followed":   {http.MethodGet, reply{302, ""}, false},
		"replace after a server error": {http.MethodPut, reply{500, ""}, true},
	} {
		t.Run(name, func(t *testing.T) {
			c, calls := serve(t, tt.first, ok)
			err := c.exec(context.Background(), tt.method, "/x", nil)
			if tt.retried != (err == nil) || tt.retried != (*calls == 2) {
				t.Errorf("retried = %v, want %v (calls %d, err %v)", *calls == 2, tt.retried, *calls, err)
			}
		})
	}
}

func TestRetriesGiveUp(t *testing.T) {
	c, calls := serve(t, reply{503, ""})
	if err := c.exec(context.Background(), http.MethodGet, "/x", nil); err == nil || *calls != maxAttempts {
		t.Errorf("err = %v after %d calls", err, *calls)
	}
}

func TestErrorMessage(t *testing.T) {
	c, _ := serve(t, reply{400, `{"statusCode":400,"error":"VALIDATION_ERROR","message":"Validation failed","requestId":"r1","details":{"fields":{"name":["too short"]}}}`})
	err := c.exec(context.Background(), http.MethodPost, "/x", nil)
	want := "Validation failed (VALIDATION_ERROR, HTTP 400, request ID r1)\n  name: too short"
	if err == nil || err.Error() != want {
		t.Errorf("got %v, want %s", err, want)
	}
}

func TestIsNotFound(t *testing.T) {
	for code, want := range map[string]bool{"SERVICE_NOT_FOUND": true, "NOT_FOUND": false} {
		if got := IsNotFound(&Error{StatusCode: 404, Code: code}); got != want {
			t.Errorf("%s: got %v", code, got)
		}
	}
	if IsNotFound(errors.New("x")) || IsNotFound(nil) {
		t.Error("only API errors count")
	}
}

func TestNewRejectsInsecureURLs(t *testing.T) {
	for u, ok := range map[string]bool{
		DefaultBaseURL: true, "http://localhost:3000/api/v1": true, "http://127.0.0.1:80": true,
		"http://api.guaracloud.com": false, "http://127.evil.example": false, "api.guaracloud.com": false, "": false,
	} {
		if _, err := New(u, "k", "v"); (err == nil) != ok {
			t.Errorf("%q: err = %v", u, err)
		}
	}
}

func TestPollStopsWithContext(t *testing.T) {
	c, _ := serve(t, reply{200, "{}"})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	err := c.Poll(ctx, "a thing", func() (bool, error) { return false, nil })
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "waiting for a thing") {
		t.Errorf("got %v", err)
	}
}
