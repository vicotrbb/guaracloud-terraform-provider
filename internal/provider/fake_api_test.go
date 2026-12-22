// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

const fakeKey = "gk_live_test"

type obj = map[string]any

// contractOp is one operation of testdata/contract.json, which holds the
// schemas of the published OpenAPI document (https://guaracloud.com/openapi.json).
type contractOp struct {
	Status            int `json:"status"`
	request, response *jsonschema.Schema
}

var loadContract = sync.OnceValues(func() (map[string]*contractOp, error) {
	raw, err := os.ReadFile("testdata/contract.json")
	if err != nil {
		return nil, err
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	forbidUnknown(doc)
	ops := map[string]*contractOp{}
	if err := json.Unmarshal(raw, &ops); err != nil {
		return nil, err
	}
	schemas, _ := doc.(obj)
	for key, op := range ops {
		entry, _ := schemas[key].(obj)
		for part, target := range map[string]**jsonschema.Schema{"request": &op.request, "response": &op.response} {
			if entry[part] == nil {
				continue
			}
			c := jsonschema.NewCompiler()
			if err := c.AddResource("mem:///schema.json", entry[part]); err != nil {
				return nil, err
			}
			if *target, err = c.Compile("mem:///schema.json"); err != nil {
				return nil, fmt.Errorf("%s: %w", key, err)
			}
		}
	}
	return ops, nil
})

// forbidUnknown rejects properties that the contract does not know.
func forbidUnknown(v any) {
	switch v := v.(type) {
	case obj:
		if _, ok := v["properties"].(obj); ok && v["additionalProperties"] == nil {
			v["additionalProperties"] = false
		}
		for _, x := range v {
			forbidUnknown(x)
		}
	case []any:
		for _, x := range v {
			forbidUnknown(x)
		}
	}
}

// fakeAPI is an in-memory Guara Cloud. It checks each request and response
// against the contract, and applies changes in the background as the platform does.
type fakeAPI struct {
	t   *testing.T
	url string

	mu          sync.Mutex
	next        int
	calls       []string
	projects    map[string]obj
	services    map[string]obj
	sizing      map[string]obj
	env         map[string][]any
	deployments map[string][]obj // Newest first.
	busy        map[string]int   // Polls until a service settles.
	domains     map[string][]obj
	zones       map[string]obj
	records     map[string][]obj
	volumes     map[string]obj
	databases   map[string]obj
	access      map[string]obj
	crons       map[string]obj
	repaired    bool // Images named "broken" deploy.
}

type apiError struct {
	status int
	code   string
}

func fail(status int, code string) *apiError { return &apiError{status, code} }

type fakeRequest struct {
	*http.Request
	body obj
}

const fakeTime = "2026-03-02T14:10:00.000Z"

func newFakeAPI(t *testing.T) *fakeAPI {
	t.Helper()
	ops, err := loadContract()
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeAPI{
		t: t, projects: map[string]obj{}, services: map[string]obj{}, sizing: map[string]obj{}, env: map[string][]any{},
		deployments: map[string][]obj{}, busy: map[string]int{}, domains: map[string][]obj{}, zones: map[string]obj{},
		records: map[string][]obj{}, volumes: map[string]obj{}, databases: map[string]obj{}, access: map[string]obj{}, crons: map[string]obj{},
	}
	mux := http.NewServeMux()
	for pattern, handler := range f.routes() {
		op := ops[pattern]
		if op == nil {
			t.Fatalf("%s is not in the contract", pattern)
		}
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) { f.serve(w, r, pattern, op, handler) })
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		writeError(w, fail(http.StatusNotFound, "NOT_FOUND"))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	f.url = srv.URL
	return f
}

func writeError(w http.ResponseWriter, e *apiError) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(e.status)
	_ = json.NewEncoder(w).Encode(obj{"statusCode": e.status, "error": e.code, "message": "Fake error.", "details": obj{}, "requestId": "req-1"})
}

func (f *fakeAPI) serve(w http.ResponseWriter, r *http.Request, pattern string, op *contractOp, handler func(fakeRequest) (any, *apiError)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("X-API-Key") != fakeKey {
		writeError(w, fail(http.StatusUnauthorized, "INVALID_API_KEY"))
		return
	}
	req := fakeRequest{Request: r}
	raw, _ := io.ReadAll(r.Body)
	if op.request != nil {
		v, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
		if err == nil {
			err = op.request.Validate(v)
		}
		if err != nil {
			f.t.Errorf("%s: request does not match the contract: %v\n%s", pattern, err, raw)
			writeError(w, fail(http.StatusBadRequest, "VALIDATION_ERROR"))
			return
		}
		_ = json.Unmarshal(raw, &req.body)
	} else if len(raw) > 0 {
		f.t.Errorf("%s takes no body, got %s", pattern, raw)
	}
	if r.Method != http.MethodGet {
		f.calls = append(f.calls, pattern)
	}
	data, apiErr := handler(req)
	if apiErr != nil {
		writeError(w, apiErr)
		return
	}
	if op.response == nil {
		w.WriteHeader(op.Status)
		return
	}
	body := obj{"data": data}
	if list, ok := data.(paged); ok {
		body = obj(list)
	}
	out, err := json.Marshal(body)
	if err != nil {
		f.t.Error(err)
	}
	v, _ := jsonschema.UnmarshalJSON(bytes.NewReader(out))
	dropUndocumented(v)
	if err := op.response.Validate(v); err != nil {
		f.t.Errorf("%s: fake response does not match the contract: %v\n%s", pattern, err, out)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(op.Status)
	_, _ = w.Write(out)
}

// dropUndocumented removes the fields of services that the live API returns
// although the contract does not list them.
func dropUndocumented(v any) {
	switch v := v.(type) {
	case obj:
		if _, isService := v["github_connection_stale"]; isService {
			delete(v, "catalog_slug")
			delete(v, "catalog_version")
			delete(v, "catalog_config")
		}
		for _, x := range v {
			dropUndocumented(x)
		}
	case []any:
		for _, x := range v {
			dropUndocumented(x)
		}
	}
}

type paged obj

func page(items any, n int) paged {
	return paged{"data": items, "meta": obj{"page": 1, "limit": 100, "total": n, "total_pages": 1, "has_next": false, "has_previous": false}}
}

func (f *fakeAPI) id() string {
	f.next++
	return fmt.Sprintf("00000000-0000-4000-8000-%012d", f.next)
}

// count returns how many times an operation that changes something was called.
func (f *fakeAPI) count(pattern string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c == pattern {
			n++
		}
	}
	return n
}

// only returns the single value of a map, to reach into the platform from tests.
func only[T any](f *fakeAPI, m map[string]T) T {
	f.t.Helper()
	if len(m) != 1 {
		f.t.Fatalf("expected one object, got %d", len(m))
	}
	for _, v := range m {
		return v
	}
	panic("unreachable")
}

func pick(src obj, keys ...string) obj {
	out := obj{}
	for _, k := range keys {
		if v, ok := src[k]; ok {
			out[k] = v
		}
	}
	return out
}

func or(v, def any) any {
	if v == nil {
		return def
	}
	return v
}

func text(v any) string {
	s, _ := v.(string)
	return s
}

func number(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case int:
		return float64(n)
	}
	return 0
}

// deploy starts a deployment that settles after a few polls.
func (f *fakeAPI) deploy(serviceID, trigger string) obj {
	s := f.services[serviceID]
	d := obj{
		"id": f.id(), "service_id": serviceID, "project_id": s["project_id"], "status": "pending", "trigger": trigger,
		"commit_sha": nil, "branch": nil, "build_type": nil, "build_duration_seconds": nil, "deploy_duration_seconds": nil,
		"error_code": nil, "rollback_from_id": nil, "triggered_by": nil, "created_at": fakeTime, "updated_at": fakeTime,
	}
	f.deployments[serviceID] = append([]obj{d}, f.deployments[serviceID]...)
	f.busy[serviceID] = 3
	return d
}

// tick moves the background work of a service forward. The service only leaves
// "running" at the second poll, as the platform starts deployments in the background.
func (f *fakeAPI) tick(id string) {
	s := f.services[id]
	left := f.busy[id]
	if s == nil || left == 0 {
		return
	}
	f.busy[id]--
	if left > 1 {
		if left == 2 && s["status"] != "creating" {
			s["status"] = "deploying"
		}
		return
	}
	s["status"], s["health_status"] = "running", "healthy"
	if len(f.deployments[id]) == 0 {
		return
	}
	d := f.deployments[id][0]
	d["status"] = "healthy"
	if s["build_method"] == "image" && strings.Contains(text(s["image_reference"]), "broken") && !f.repaired {
		d["status"], d["error_code"] = "failed", "deploy_crash_loop"
		// An older version keeps serving, if there is one.
		if len(f.deployments[id]) == 1 {
			s["status"], s["health_status"] = "failed", "crash_loop"
		}
	}
}

func (f *fakeAPI) newService(projectID, name, method string, port any) obj {
	id := f.id()
	slug := name + "-3de0c7"
	endpoint := func(kind, host, url string, enabled bool) obj {
		return obj{"id": f.id(), "type": kind, "is_enabled": enabled, "host": host, "port": port, "url": url, "created_at": fakeTime, "updated_at": fakeTime}
	}
	s := obj{
		"id": id, "project_id": projectID, "name": name, "slug": slug, "subdomain": name + "-acme.guaracloud.com",
		"github_repo_url": nil, "github_branch": "main", "github_connection_stale": false, "github_installation_id": nil, "github_repo_id": nil,
		"github_root_directory": "/", "dockerfile_path": "Dockerfile", "build_command": nil, "start_command": nil, "build_method": method,
		"service_type": "web", "image_reference": nil, "has_registry_credentials": false, "registry_credentials_verified_at": nil,
		"auto_deploy": true, "port": port, "status": "creating", "desired_state": "running", "health_status": "pending",
		"sizing_mode": "automatic", "replicas": 1, "autoscaling": obj{"enabled": false, "min_replicas": 1, "max_replicas": 3},
		"resources": obj{"cpu_request": "250m", "cpu_limit": "500m", "memory_request": "512Mi", "memory_limit": "512Mi"},
		"endpoints": []any{endpoint("private", slug, "", true), endpoint("public", name+"-acme.guaracloud.com", "https://"+name+"-acme.guaracloud.com", false)},
		"storage":   obj{"enabled": false, "size_mi": nil, "mount_path": nil}, "http_protocol": "http1", "created_at": fakeTime, "updated_at": fakeTime,
		"catalog_slug": nil, "catalog_version": nil, "catalog_config": nil,
	}
	f.services[id] = s
	f.refreshURLs(s)
	f.sizing[id] = obj{"size": obj{"mode": "automatic"}, "scaling": obj{"mode": "fixed", "replicas": 1}}
	return s
}

func (f *fakeAPI) endpoint(s obj, kind string) obj {
	list, _ := s["endpoints"].([]any)
	for _, e := range list {
		if o, _ := e.(obj); o["type"] == kind {
			return o
		}
	}
	return obj{}
}

func (f *fakeAPI) refreshURLs(s obj) {
	private, public := f.endpoint(s, "private"), f.endpoint(s, "public")
	private["port"] = s["port"]
	private["url"] = fmt.Sprintf("%v:%v", s["slug"], s["port"])
	s["url"] = private["url"]
	if public["is_enabled"] == true {
		s["url"] = public["url"]
	}
}

func (f *fakeAPI) service(r fakeRequest, param string) (obj, *apiError) {
	s := f.services[r.PathValue(param)]
	if s == nil || s["project_id"] != r.PathValue("projectId") {
		return nil, fail(http.StatusNotFound, "SERVICE_NOT_FOUND")
	}
	return s, nil
}

// idle refuses changes of a service while another one is in progress.
func (f *fakeAPI) idle(r fakeRequest, param string) (obj, *apiError) {
	s, err := f.service(r, param)
	if err == nil && f.busy[text(s["id"])] > 0 {
		return nil, fail(http.StatusConflict, "PROJECT_STATUS_BLOCKED")
	}
	return s, err
}

// changesCode tells the changes that also deploy a failed service.
func (f *fakeAPI) changesCode(r fakeRequest) bool {
	return r.body["image_reference"] != nil || r.body["build_method"] != nil
}

func (f *fakeAPI) routes() map[string]func(fakeRequest) (any, *apiError) {
	all := map[string]func(fakeRequest) (any, *apiError){}
	for _, group := range []map[string]func(fakeRequest) (any, *apiError){f.accountRoutes(), f.serviceRoutes(), f.catalogRoutes(), f.dnsRoutes(), f.volumeRoutes(), f.cronRoutes()} {
		maps.Copy(all, group)
	}
	return all
}

func (f *fakeAPI) accountRoutes() map[string]func(fakeRequest) (any, *apiError) {
	project := func(r fakeRequest) (obj, *apiError) {
		p := f.projects[r.PathValue("id")]
		if p == nil {
			return nil, fail(http.StatusNotFound, "PROJECT_NOT_FOUND")
		}
		return p, nil
	}
	return map[string]func(fakeRequest) (any, *apiError){
		"GET /auth/me": func(fakeRequest) (any, *apiError) {
			return obj{"id": "00000000-0000-4000-8000-00000000beef", "email": "dev@example.com", "name": "Dev", "tier": "pro-3gb", "api_key_scopes": []string{"write"}, "avatar_url": nil, "created_at": fakeTime}, nil
		},
		"GET /projects": func(fakeRequest) (any, *apiError) {
			return page(slices.Collect(maps.Values(f.projects)), len(f.projects)), nil
		},
		"POST /projects": func(r fakeRequest) (any, *apiError) {
			id := f.id()
			p := obj{
				"id": id, "name": r.body["name"], "slug": strings.ToLower(strings.ReplaceAll(text(r.body["name"]), " ", "-")), "description": r.body["description"],
				"status": "provisioning", "tier": "pro-3gb", "deploy_region": r.body["deploy_region"], "owner_id": id, "user_role": "owner",
				"member_count": 1, "service_count": 0, "is_default": false, "created_at": fakeTime, "updated_at": fakeTime,
			}
			f.projects[id] = p
			return p, nil
		},
		"GET /projects/{id}": func(r fakeRequest) (any, *apiError) {
			p, err := project(r)
			if err != nil {
				return nil, err
			}
			out := maps.Clone(p)
			switch p["status"] {
			case "provisioning":
				p["status"] = "active"
			case "deleting":
				delete(f.projects, r.PathValue("id"))
			}
			return out, nil
		},
		"PATCH /projects/{id}": func(r fakeRequest) (any, *apiError) {
			p, err := project(r)
			if err == nil {
				maps.Copy(p, r.body)
			}
			return p, err
		},
		"DELETE /projects/{id}": func(r fakeRequest) (any, *apiError) {
			p, err := project(r)
			if err == nil {
				p["status"] = "deleting"
			}
			return nil, err
		},
		"GET /github/repos": func(r fakeRequest) (any, *apiError) {
			repo := obj{
				"id": 712345678, "name": "store", "full_name": "acme/store", "default_branch": "main", "private": true, "language": nil,
				"html_url": "https://github.com/acme/store", "pushed_at": nil, "installation_id": 41234567,
			}
			return paged{"data": []any{repo}, "total_count": 1, "page": 1, "per_page": 100}, nil
		},
	}
}

func (f *fakeAPI) serviceRoutes() map[string]func(fakeRequest) (any, *apiError) {
	const base = "/projects/{projectId}/services/{id}"
	// change runs an operation that redeploys the service.
	change := func(apply func(s, body obj) *apiError) func(fakeRequest) (any, *apiError) {
		return func(r fakeRequest) (any, *apiError) {
			s, err := f.idle(r, "id")
			if err != nil {
				return nil, err
			}
			if err := apply(s, r.body); err != nil {
				return nil, err
			}
			f.refreshURLs(s)
			if s["status"] == "running" || f.changesCode(r) {
				f.deploy(text(s["id"]), "config_change")
			}
			return s, nil
		}
	}
	return map[string]func(fakeRequest) (any, *apiError){
		"GET /projects/{projectId}/services": func(r fakeRequest) (any, *apiError) {
			list := []any{}
			for _, s := range f.services {
				if s["project_id"] == r.PathValue("projectId") {
					list = append(list, s)
				}
			}
			return page(list, len(list)), nil
		},
		"POST /projects/{projectId}/services": func(r fakeRequest) (any, *apiError) {
			b := r.body
			s := f.newService(r.PathValue("projectId"), text(b["name"]), text(or(b["build_method"], "buildpack")), or(b["port"], 3000))
			maps.Copy(s, pick(b, "service_type", "http_protocol", "auto_deploy", "image_reference", "github_repo_url", "github_branch",
				"github_installation_id", "github_repo_id", "github_root_directory", "dockerfile_path", "build_command", "start_command"))
			s["has_registry_credentials"] = b["registry_credentials"] != nil
			if s["build_method"] != "image" {
				s["image_reference"] = "registry.guaracloud.com/built:1" // The live API reports the image it built.
			}
			f.endpoint(s, "public")["is_enabled"] = or(b["is_public"], false)
			f.refreshURLs(s)
			id := text(s["id"])
			f.env[id] = []any{}
			build, _ := b["build_env_keys"].([]any)
			vars, _ := b["env_vars"].(obj)
			for _, k := range slices.Sorted(maps.Keys(vars)) {
				f.env[id] = append(f.env[id], obj{"key": k, "value": vars[k], "availableAtBuild": slices.Contains(build, any(k))})
			}
			f.deploy(id, "manual")
			return s, nil
		},
		"GET " + base: func(r fakeRequest) (any, *apiError) {
			s, err := f.service(r, "id")
			if err != nil {
				return nil, err
			}
			f.tick(text(s["id"]))
			if s["status"] == "deleting" {
				delete(f.services, text(s["id"]))
			}
			return s, nil
		},
		"PATCH " + base: func(r fakeRequest) (any, *apiError) {
			s, err := f.service(r, "id")
			if err != nil {
				return nil, err
			}
			for _, k := range []string{"port", "github_branch", "build_method", "image_reference"} {
				if _, sent := r.body[k]; sent {
					f.t.Errorf("%s cannot be changed here once the service is set up", k)
					return nil, fail(http.StatusBadRequest, "VALIDATION_ERROR")
				}
			}
			if c, sent := r.body["registry_credentials"]; sent {
				s["has_registry_credentials"] = c != nil
				delete(r.body, "registry_credentials")
			}
			if r.body["service_type"] == "worker" && f.endpoint(s, "public")["is_enabled"] == true {
				return nil, fail(http.StatusBadRequest, "VALIDATION_ERROR")
			}
			maps.Copy(s, r.body)
			return s, nil
		},
		"DELETE " + base: func(r fakeRequest) (any, *apiError) {
			s, err := f.service(r, "id")
			if err != nil {
				return nil, err
			}
			for _, v := range f.volumes {
				if a, _ := v["attachment"].(obj); a["service_id"] == s["id"] {
					f.t.Error("service deleted before its volume was detached")
				}
			}
			s["status"], f.busy[text(s["id"])] = "deleting", 0
			return nil, nil
		},
		"PATCH " + base + "/port": change(func(s, body obj) *apiError { s["port"] = body["port"]; return nil }),
		"PATCH " + base + "/image": change(func(s, body obj) *apiError {
			s["image_reference"] = body["image_reference"]
			return nil
		}),
		"PATCH " + base + "/build-method": change(func(s, body obj) *apiError {
			s["dockerfile_path"], s["build_command"], s["start_command"] = "Dockerfile", nil, nil
			maps.Copy(s, body)
			return nil
		}),
		"PATCH " + base + "/http-protocol": func(r fakeRequest) (any, *apiError) {
			s, err := f.service(r, "id")
			if err == nil {
				maps.Copy(s, r.body)
			}
			return s, err
		},
		"PATCH /projects/{projectId}/services/{serviceId}/endpoints/{endpointId}": func(r fakeRequest) (any, *apiError) {
			s, err := f.service(r, "serviceId")
			if err != nil {
				return nil, err
			}
			e := f.endpoint(s, "public")
			if e["id"] != r.PathValue("endpointId") {
				return nil, fail(http.StatusUnprocessableEntity, "PRIVATE_ENDPOINT_IMMUTABLE")
			}
			e["is_enabled"] = r.body["is_enabled"]
			f.refreshURLs(s)
			return e, nil
		},
		"GET " + base + "/sizing": func(r fakeRequest) (any, *apiError) {
			s, err := f.service(r, "id")
			if err != nil {
				return nil, err
			}
			return f.sizingOf(text(s["id"])), nil
		},
		"PUT " + base + "/sizing": func(r fakeRequest) (any, *apiError) {
			s, err := f.idle(r, "id")
			if err != nil {
				return nil, err
			}
			f.sizing[text(s["id"])] = r.body
			if s["status"] == "running" {
				f.busy[text(s["id"])] = 2
			}
			return f.sizingOf(text(s["id"])), nil
		},
		"GET " + base + "/env": func(r fakeRequest) (any, *apiError) {
			_, err := f.service(r, "id")
			return obj{"variables": f.env[r.PathValue("id")]}, err
		},
		"PUT " + base + "/env": func(r fakeRequest) (any, *apiError) {
			s, err := f.idle(r, "id")
			if err != nil {
				return nil, err
			}
			f.env[text(s["id"])], _ = r.body["variables"].([]any)
			if s["status"] == "running" {
				f.deploy(text(s["id"]), "config_change")
			}
			return r.body, nil
		},
		"GET /projects/{projectId}/services/{serviceId}/deployments": func(r fakeRequest) (any, *apiError) {
			all := f.deployments[r.PathValue("serviceId")]
			return page(append([]obj{}, all[:min(1, len(all))]...), len(all)), nil
		},
		"POST /projects/{projectId}/services/{serviceId}/deployments": func(r fakeRequest) (any, *apiError) {
			s, err := f.idle(r, "serviceId")
			if err != nil {
				return nil, err
			}
			return f.deploy(text(s["id"]), "manual"), nil
		},
	}
}

func (f *fakeAPI) sizingOf(id string) obj {
	size := maps.Clone(f.sizing[id]["size"].(obj)) //nolint:forcetypeassert // Set by the fake.
	size["cpu_millis"], size["memory_mb"] = or(size["cpu_millis"], 250), or(size["memory_mb"], 512)
	resources := obj{"cpu_request": "250m", "cpu_limit": "500m", "memory_request": "512Mi", "memory_limit": "512Mi"}
	usage := obj{"total": 2000, "reserved_by_others": 0, "reserved_by_service": 250}
	return obj{
		"service_id": id, "size": size, "scaling": f.sizing[id]["scaling"], "resources": resources, "automatic_resources": resources,
		"options": obj{"cpu_millis": []int{250, 500}, "memory_mb": []int{512, 1024}},
		"limits":  obj{"max_replicas": 3, "default_max_replicas": 3, "target_percent": obj{"min": 50, "max": 99, "default": 70}, "autoscaling_locked_reason": nil},
		"pool":    obj{"cpu_millis": usage, "memory_mb": usage, "pods": usage},
	}
}
