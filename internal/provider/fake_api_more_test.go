// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"maps"
	"net/http"
	"strings"
)

func (f *fakeAPI) catalogRoutes() map[string]func(fakeRequest) (any, *apiError) {
	const base = "/projects/{projectId}/catalog-services/{serviceId}"
	database := func(r fakeRequest) (obj, *apiError) {
		s, err := f.service(r, "serviceId")
		if err != nil {
			return nil, err
		}
		if s["build_method"] != "catalog" {
			return nil, fail(http.StatusNotFound, "CATALOG_SERVICE_NOT_FOUND")
		}
		return s, nil
	}
	short := func(s obj) obj {
		out := pick(s, "id", "project_id", "name", "slug", "status", "catalog_slug", "catalog_version", "created_at", "updated_at")
		out["storage"] = pick(s["storage"].(obj), "enabled", "size_mi") //nolint:forcetypeassert // Set by the fake.
		return out
	}
	return map[string]func(fakeRequest) (any, *apiError){
		"GET /catalog/{slug}": func(r fakeRequest) (any, *apiError) {
			if r.PathValue("slug") != "postgres" {
				return nil, fail(http.StatusNotFound, "CATALOG_SERVICE_NOT_FOUND")
			}
			setting := func(key, kind string, def any) obj {
				return obj{"key": key, "label": key, "type": kind, "default": def, "required": false}
			}
			return obj{
				"slug": "postgres", "name": "PostgreSQL", "description": "Database", "category": "database", "icon": "postgres",
				"versions":     []obj{{"tag": "17-alpine", "label": "17", "default": true}, {"tag": "16-alpine", "label": "16", "default": false}},
				"capabilities": []string{"credentials"}, "defaultStorageSizeGi": 1, "maxStorageSizeGi": 50,
				"userConfig":  []obj{setting("databaseName", "string", "app"), setting("maxConnections", "number", 100), setting("verbose", "boolean", false)},
				"heroSummary": "", "overview": "", "highlights": []any{}, "useCases": []any{}, "operationalGuidance": []any{},
				"ports": []obj{{"name": "tcp-postgres", "port": 5432, "protocol": "TCP"}},
			}, nil
		},
		"POST /projects/{projectId}/catalog-services": func(r fakeRequest) (any, *apiError) {
			s := f.newService(r.PathValue("projectId"), text(r.body["name"]), "catalog", 5432)
			s["catalog_slug"], s["catalog_version"], s["catalog_config"] = r.body["catalog_slug"], "managed-17", or(r.body["user_config"], obj{"databaseName": "app"})
			s["storage"] = obj{"enabled": true, "size_mi": number(or(r.body["storage_size_gi"], 1)) * 1024, "mount_path": "/data"}
			id := text(s["id"])
			f.busy[id] = 3
			f.databases[id] = obj{
				"service_id": id, "healthy": true, "instances": []any{}, "ha": obj{"enabled": false, "allowed": true},
				"maintenance_window": obj{"day_of_week": 0, "hour_utc": 4}, "maintenance_window_allowed": true, "pending_update": nil,
				"pooler_limits": nil, "major_upgrade": obj{"allowed": true, "available_versions": []any{}},
				"pooler":     obj{"pool_mode": "transaction", "default_pool_size": 20, "max_client_conn": 200},
				"privileges": obj{"create_role": false, "create_role_available": true, "create_db": false, "bypass_rls": false},
				"extensions": []any{obj{"name": "vector", "version": nil, "available": true, "enabled": false, "desired": nil, "pending_restart": false, "compatible": true}},
			}
			f.access[id] = obj{
				"protocol": "postgresql", "allowed": true, "enabled": false, "host": nil, "port": 5432, "allowed_cidrs": []any{},
				"max_allowed_cidrs": 10, "connection_limit": 50, "sslmode": "require",
			}
			return short(s), nil
		},
		"PATCH " + base: func(r fakeRequest) (any, *apiError) {
			s, err := database(r)
			if err != nil {
				return nil, err
			}
			if config, ok := r.body["user_config"].(obj); ok {
				merged := maps.Clone(s["catalog_config"].(obj)) //nolint:forcetypeassert // Set by the fake.
				maps.Copy(merged, config)
				s["catalog_config"] = merged
			}
			f.busy[text(s["id"])] = 3
			return nil, nil
		},
		"PATCH " + base + "/resize": func(r fakeRequest) (any, *apiError) {
			s, err := database(r)
			if err != nil {
				return nil, err
			}
			s["storage"].(obj)["size_mi"] = number(r.body["new_size_gi"]) * 1024 //nolint:forcetypeassert // Set by the fake.
			return nil, nil
		},
		"DELETE " + base: func(r fakeRequest) (any, *apiError) {
			s, err := database(r)
			if err == nil {
				s["status"], f.busy[text(s["id"])] = "deleting", 0
			}
			return nil, err
		},
		"GET " + base + "/credentials": func(r fakeRequest) (any, *apiError) {
			_, err := database(r)
			return obj{"fields": obj{"username": "app", "password": "s3cret"}, "connection_string": "postgresql://app:s3cret@db:5432/app"}, err
		},
		"GET " + base + "/managed-database": func(r fakeRequest) (any, *apiError) {
			s, err := database(r)
			if err != nil {
				return nil, err
			}
			db := f.databases[text(s["id"])]
			out := maps.Clone(db)
			delete(out, "_next")
			if next, ok := db["_next"].(obj); ok { // Applied after the first read.
				maps.Copy(db, next)
				delete(db, "_next")
			}
			return out, nil
		},
		"PATCH " + base + "/managed-database": func(r fakeRequest) (any, *apiError) {
			s, err := database(r)
			if err != nil {
				return nil, err
			}
			db := f.databases[text(s["id"])]
			next := obj{}
			privileges := maps.Clone(db["privileges"].(obj)) //nolint:forcetypeassert // Set by the fake.
			for k, v := range r.body {
				switch k {
				case "ha_enabled":
					next["ha"] = obj{"enabled": v, "allowed": true}
				case "vector_enabled":
					next["extensions"] = []any{obj{"name": "vector", "version": "0.8.0", "available": true, "enabled": v, "desired": v, "pending_restart": false, "compatible": true}}
				case "maintenance_window", "pooler":
					next[k] = v
				default:
					privileges[strings.TrimSuffix(k, "_enabled")] = v
				}
			}
			next["privileges"] = privileges
			db["_next"] = next
			return nil, nil
		},
		"GET " + base + "/public-access": func(r fakeRequest) (any, *apiError) {
			_, err := database(r)
			return f.access[r.PathValue("serviceId")], err
		},
		"PUT " + base + "/public-access": func(r fakeRequest) (any, *apiError) {
			_, err := database(r)
			a := f.access[r.PathValue("serviceId")]
			if err == nil {
				maps.Copy(a, r.body)
				a["host"] = "db.guaracloud.com"
			}
			return a, err
		},
	}
}

func (f *fakeAPI) dnsRoutes() map[string]func(fakeRequest) (any, *apiError) {
	const domains = "/projects/{projectId}/services/{serviceId}/domains"
	const records = "/projects/{projectId}/dns-zones/{zoneId}/records"
	find := func(list []obj, id string) int {
		for i, o := range list {
			if o["id"] == id {
				return i
			}
		}
		return -1
	}
	return map[string]func(fakeRequest) (any, *apiError){
		"GET " + domains: func(r fakeRequest) (any, *apiError) {
			return append([]obj{}, f.domains[r.PathValue("serviceId")]...), nil
		},
		"POST " + domains: func(r fakeRequest) (any, *apiError) {
			d := obj{
				"id": f.id(), "domain": r.body["domain"], "unicode_domain": nil, "type": "custom", "status": "pending_dns", "cname_target": "ingress.guaracloud.com",
				"dns_records": []obj{{"type": "CNAME", "name": r.body["domain"], "value": "ingress.guaracloud.com", "when": "now"}}, "dns_zone": nil, "created_at": fakeTime,
			}
			if d["domain"] == "café.com.br" {
				d["domain"], d["unicode_domain"] = "xn--caf-dma.com.br", "café.com.br"
			}
			id := r.PathValue("serviceId")
			f.domains[id] = append(f.domains[id], d)
			return d, nil
		},
		"DELETE " + domains + "/{domainId}": func(r fakeRequest) (any, *apiError) {
			id := r.PathValue("serviceId")
			if i := find(f.domains[id], r.PathValue("domainId")); i >= 0 {
				f.domains[id] = append(f.domains[id][:i], f.domains[id][i+1:]...)
			}
			return nil, nil
		},
		"GET /dns-zones": func(fakeRequest) (any, *apiError) {
			list := []obj{}
			for _, z := range f.zones {
				z = maps.Clone(z)
				z["project"], z["user_role"] = obj{"id": z["project_id"], "name": "Acme", "slug": "acme"}, "owner"
				list = append(list, z)
			}
			return obj{"zones": list, "quota": obj{"used": len(list), "limit": nil}}, nil
		},
		"POST /projects/{projectId}/dns-zones": func(r fakeRequest) (any, *apiError) {
			z := obj{
				"id": f.id(), "project_id": r.PathValue("projectId"), "name": r.body["name"], "unicode_name": nil, "status": "pending", "published": true,
				"nameservers": []string{"ns1.guaradns.com", "ns2.guaradns.com"}, "delegation": obj{"state": "unknown", "observed_nameservers": []any{}, "checked_at": nil},
				"record_count": 0, "claim_expires_at": nil, "activated_at": nil, "created_at": fakeTime, "updated_at": fakeTime,
			}
			f.zones[text(z["id"])] = z
			return z, nil
		},
		"DELETE /projects/{projectId}/dns-zones/{zoneId}": func(r fakeRequest) (any, *apiError) {
			delete(f.zones, r.PathValue("zoneId"))
			return nil, nil
		},
		"GET " + records: func(r fakeRequest) (any, *apiError) {
			list := f.records[r.PathValue("zoneId")]
			return obj{"records": append([]obj{}, list...), "quota": obj{"used": len(list), "limit": nil}}, nil
		},
		"POST " + records: func(r fakeRequest) (any, *apiError) {
			rec := maps.Clone(r.body)
			zone := r.PathValue("zoneId")
			maps.Copy(rec, obj{"id": f.id(), "zone_id": zone, "ttl": or(r.body["ttl"], 3600), "managed": false, "created_at": fakeTime, "updated_at": fakeTime})
			rec["name"] = strings.TrimSuffix(text(rec["name"]), "."+text(f.zones[zone]["name"]))
			f.records[zone] = append(f.records[zone], rec)
			return rec, nil
		},
		"PUT " + records + "/{recordId}": func(r fakeRequest) (any, *apiError) {
			list := f.records[r.PathValue("zoneId")]
			i := find(list, r.PathValue("recordId"))
			if i < 0 {
				return nil, fail(http.StatusNotFound, "DNS_RECORD_NOT_FOUND")
			}
			maps.Copy(list[i], r.body)
			return list[i], nil
		},
		"DELETE " + records + "/{recordId}": func(r fakeRequest) (any, *apiError) {
			zone := r.PathValue("zoneId")
			i := find(f.records[zone], r.PathValue("recordId"))
			if i < 0 {
				return nil, fail(http.StatusNotFound, "DNS_RECORD_NOT_FOUND")
			}
			f.records[zone] = append(f.records[zone][:i], f.records[zone][i+1:]...)
			return nil, nil
		},
	}
}

func (f *fakeAPI) volumeRoutes() map[string]func(fakeRequest) (any, *apiError) {
	const base = "/projects/{projectId}/volumes/{volumeId}"
	action := func(from string, apply func(v, body obj)) func(fakeRequest) (any, *apiError) {
		return func(r fakeRequest) (any, *apiError) {
			v := f.volumes[r.PathValue("volumeId")]
			if v == nil {
				return nil, fail(http.StatusNotFound, "VOLUME_NOT_FOUND")
			}
			if from != "" && v["status"] != from {
				return nil, fail(http.StatusConflict, "VOLUME_INVALID_STATE")
			}
			apply(v, r.body)
			return public(v), nil
		}
	}
	attach := func(v, body obj) {
		service := f.services[text(body["service_id"])]
		v["status"] = "attaching"
		v["attachment"] = obj{
			"id": f.id(), "volume_id": v["id"], "service_id": body["service_id"], "service_name": service["name"], "service_slug": service["slug"],
			"mount_path": body["mount_path"], "status": "attaching", "created_at": fakeTime, "updated_at": fakeTime,
		}
	}
	return map[string]func(fakeRequest) (any, *apiError){
		"GET /projects/{projectId}/volumes": func(r fakeRequest) (any, *apiError) {
			list := []obj{}
			for id, v := range f.volumes {
				list = append(list, public(v))
				switch v["status"] { // Settles for the next read.
				case "creating":
					v["status"] = "ready"
				case "attaching":
					v["status"] = "attached"
					v["attachment"].(obj)["status"] = "attached" //nolint:forcetypeassert // Set by the fake.
				case "detaching":
					v["status"], v["attachment"] = "ready", nil
				case "resizing":
					v["status"], v["size_mi"] = v["_after"], v["_size"]
				case "deleting":
					delete(f.volumes, id)
				}
			}
			usage := obj{"current": 0, "limit": 100000}
			return obj{"volumes": list, "quota": obj{"pvc_count": usage, "storage_mi": usage, "per_volume_limit_mi": 15360}}, nil
		},
		"POST /projects/{projectId}/volumes": func(r fakeRequest) (any, *apiError) {
			v := obj{
				"id": f.id(), "project_id": r.PathValue("projectId"), "name": r.body["name"], "slug": r.body["name"], "size_mi": r.body["size_mi"],
				"status": "creating", "lifecycle_policy": "portable", "origin_service_id": nil, "description": r.body["description"], "attachment": nil,
				"allowed_actions": obj{"rename": true, "resize": true, "attach": true, "detach": true, "move": true, "delete": true},
				"created_at":      fakeTime, "updated_at": fakeTime,
			}
			f.volumes[text(v["id"])] = v
			return public(v), nil
		},
		"PATCH " + base:            action("", func(v, body obj) { maps.Copy(v, body) }),
		"DELETE " + base:           action("ready", func(v, _ obj) { v["status"] = "deleting" }),
		"POST " + base + "/attach": action("ready", attach),
		"POST " + base + "/move":   action("attached", attach),
		"POST " + base + "/detach": action("attached", func(v, _ obj) { v["status"] = "detaching" }),
		"POST " + base + "/resize": action("", func(v, body obj) {
			v["_after"], v["_size"], v["status"] = v["status"], body["size_mi"], "resizing"
		}),
	}
}

// public hides the bookkeeping of the fake.
func public(o obj) obj {
	out := maps.Clone(o)
	maps.DeleteFunc(out, func(k string, _ any) bool { return strings.HasPrefix(k, "_") })
	return out
}

func (f *fakeAPI) cronRoutes() map[string]func(fakeRequest) (any, *apiError) {
	const base = "/projects/{projectId}/cron-workers/{workerId}"
	on := func(apply func(w, body obj) *apiError) func(fakeRequest) (any, *apiError) {
		return func(r fakeRequest) (any, *apiError) {
			w := f.crons[r.PathValue("workerId")]
			if w == nil {
				return nil, fail(http.StatusNotFound, "CRON_WORKER_NOT_FOUND")
			}
			return w, apply(w, r.body)
		}
	}
	// The live API reports the defaults of a destination that were not sent.
	save := func(w, body obj) {
		maps.Copy(w, body)
		if d, _ := w["destination_ref"].(obj); d["type"] == "http" {
			d["headers"] = or(d["headers"], obj{})
		}
	}
	status := func(from, to string) func(fakeRequest) (any, *apiError) {
		return on(func(w, _ obj) *apiError {
			if w["status"] != from {
				return fail(http.StatusConflict, "CRON_WORKER_NOT_SUSPENDABLE")
			}
			w["status"] = to
			return nil
		})
	}
	return map[string]func(fakeRequest) (any, *apiError){
		"POST /projects/{projectId}/cron-workers": func(r fakeRequest) (any, *apiError) {
			w := obj{"id": f.id(), "project_id": r.PathValue("projectId"), "slug": "cron", "status": "active", "created_at": fakeTime, "updated_at": fakeTime}
			save(w, r.body)
			f.crons[text(w["id"])] = w
			return w, nil
		},
		"GET " + base:               on(func(obj, obj) *apiError { return nil }),
		"PATCH " + base:             on(func(w, body obj) *apiError { save(w, body); return nil }),
		"DELETE " + base:            on(func(w, _ obj) *apiError { delete(f.crons, text(w["id"])); return nil }),
		"POST " + base + "/suspend": status("active", "suspended"),
		"POST " + base + "/resume":  status("suspended", "active"),
	}
}
