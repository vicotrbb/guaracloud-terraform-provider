// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/vicotrbb/terraform-provider-guaracloud/internal/client"
)

type terraformState = terraform.State

const db = "guaracloud_catalog_service.db"

func databaseConfig(body, more string) string {
	return projectConfig + fmt.Sprintf(`
resource "guaracloud_catalog_service" "db" {
  project_id   = guaracloud_project.test.id
  catalog_slug = "postgres"
  %s
}
%s`, body, more)
}

func TestCatalogService(t *testing.T) {
	f := newFakeAPI(t)
	run(t, f,
		resource.TestStep{Config: databaseConfig(`
  name        = "main-db"
  version     = "17-alpine"
  user_config = { databaseName = "store", maxConnections = 200, verbose = true }`, ""), Check: resource.ComposeAggregateTestCheckFunc(
			hasAttr(db, "version", "17-alpine"), // Although the platform reports managed-17.
			hasAttr(db, "storage_size_gi", "1"),
			hasAttr(db, "private_address", "main-db-3de0c7:5432"),
			func(*terraformState) error {
				config := only(f, f.services)["catalog_config"].(obj) //nolint:forcetypeassert // Set by the fake.
				if config["maxConnections"] != 200.0 || config["verbose"] != true {
					return fmt.Errorf("settings were sent with the wrong types: %v", config)
				}
				return nil
			},
		)},
		resource.TestStep{
			ResourceName: db, ImportState: true, ImportStateVerify: true, ImportStateIdFunc: importID(db, "project_id", "id"),
			ImportStateVerifyIgnore: []string{"version"},
		},
		resource.TestStep{Config: databaseConfig(`
  name            = "orders-db"
  storage_size_gi = 5
  user_config     = { databaseName = "store", maxConnections = 300 }`, ""),
			ConfigPlanChecks: action(db, plancheck.ResourceActionUpdate),
			Check:            resource.ComposeAggregateTestCheckFunc(hasAttr(db, "storage_size_gi", "5"), hasAttr(db, "version", "17-alpine")),
		},
		resource.TestStep{Config: databaseConfig(`
  name            = "orders-db"
  storage_size_gi = 2`, ""), ExpectError: regexp.MustCompile("Storage cannot shrink")},
		resource.TestStep{Config: databaseConfig(`
  name        = "orders-db"
  user_config = { maxConnections = "many" }`, ""), ExpectError: regexp.MustCompile("must be a number")},
		// The way out that the shrink error suggests.
		resource.TestStep{Taint: []string{db}, Config: databaseConfig(`
  name            = "orders-db"
  storage_size_gi = 2`, ""), Check: hasAttr(db, "storage_size_gi", "2")},
	)
}

func TestDatabaseSettingsAndAccess(t *testing.T) {
	const settings, access = "guaracloud_database_settings.db", "guaracloud_database_public_access.db"
	config := func(body, cidrs string) string {
		more := fmt.Sprintf(`
resource "guaracloud_database_settings" "db" {
  project_id = guaracloud_project.test.id
  service_id = guaracloud_catalog_service.db.id
  %s
}`, body)
		if cidrs != "" {
			more += fmt.Sprintf(`
resource "guaracloud_database_public_access" "db" {
  project_id    = guaracloud_project.test.id
  service_id    = guaracloud_catalog_service.db.id
  allowed_cidrs = %s
}`, cidrs)
		}
		return databaseConfig(`name = "main-db"`, more)
	}
	f := newFakeAPI(t)
	run(t, f,
		resource.TestStep{Config: config("", ""), ExpectError: regexp.MustCompile("At least one of these attributes")},
		resource.TestStep{Config: config("ha_enabled = true\nvector_enabled = true", `["203.0.113.7/32"]`), Check: resource.ComposeAggregateTestCheckFunc(
			hasAttr(settings, "ha_enabled", "true"),
			resource.TestCheckNoResourceAttr(settings, "create_db_enabled"), // Not managed.
			hasAttr(access, "host", "db.guaracloud.com"),
		)},
		resource.TestStep{ResourceName: access, ImportState: true, ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "service_id", ImportStateIdFunc: importID(access, "project_id", "service_id")},
		resource.TestStep{ResourceName: settings, ImportState: true, ImportStateIdFunc: importID(settings, "project_id", "service_id"), ImportStateCheck: func(s []*terraform.InstanceState) error {
			if len(s) != 1 || s[0].Attributes["pooler.default_pool_size"] != "20" {
				return fmt.Errorf("import must read every setting: %v", s)
			}
			return nil
		}},
		resource.TestStep{Config: config(`
  ha_enabled         = false
  create_db_enabled  = true
  maintenance_window = { day_of_week = 2, hour_utc = 5 }
  pooler             = { pool_mode = "session", default_pool_size = 10, max_client_conn = 100 }`, `["203.0.113.7/32", "198.51.100.0/24"]`), Check: resource.ComposeAggregateTestCheckFunc(
			hasAttr(settings, "pooler.pool_mode", "session"), hasAttr(access, "allowed_cidrs.#", "2"),
		)},
		resource.TestStep{Config: config("ha_enabled = false", `["203.0.113.7"]`), ExpectError: regexp.MustCompile("Invalid address range")},
		resource.TestStep{Config: config("ha_enabled = false", ""), Check: func(*terraformState) error {
			if only(f, f.access)["enabled"] != false {
				return fmt.Errorf("public access is still on")
			}
			return nil
		}},
	)
}

func TestVolume(t *testing.T) {
	const volume, attachment = "guaracloud_volume.data", "guaracloud_volume_attachment.data"
	config := func(size int, service, path string) string {
		return projectConfig + fmt.Sprintf(`
resource "guaracloud_service" "a" {
  project_id = guaracloud_project.test.id
  name       = "service-a"
  image      = { reference = "nginx:1" }
}
resource "guaracloud_service" "b" {
  project_id = guaracloud_project.test.id
  name       = "service-b"
  image      = { reference = "nginx:1" }
}
resource "guaracloud_volume" "data" {
  project_id = guaracloud_project.test.id
  name       = "uploads"
  size_mi    = %d
}
resource "guaracloud_volume_attachment" "data" {
  project_id = guaracloud_project.test.id
  volume_id  = guaracloud_volume.data.id
  service_id = guaracloud_service.%s.id
  mount_path = "%s"
}`, size, service, path)
	}
	run(t, newFakeAPI(t),
		resource.TestStep{Config: config(2048, "b", "uploads/"), ExpectError: regexp.MustCompile("absolute path")},
		resource.TestStep{Config: config(1024, "a", "/data")},
		resource.TestStep{ResourceName: volume, ImportState: true, ImportStateVerify: true, ImportStateIdFunc: importID(volume, "project_id", "id")},
		resource.TestStep{ResourceName: attachment, ImportState: true, ImportStateVerify: true, ImportStateVerifyIdentifierAttribute: "volume_id", ImportStateIdFunc: importID(attachment, "project_id", "volume_id")},
		resource.TestStep{
			Config: config(2048, "b", "/uploads"), ConfigPlanChecks: action(attachment, plancheck.ResourceActionUpdate),
			Check: resource.ComposeAggregateTestCheckFunc(hasAttr(volume, "size_mi", "2048"), resource.TestCheckResourceAttrPair(attachment, "service_id", "guaracloud_service.b", "id")),
		},
		resource.TestStep{Config: config(1024, "b", "/uploads"), ExpectError: regexp.MustCompile("Storage cannot shrink")},
		// Replacing the service keeps the volume, and attaches it to the new one.
		resource.TestStep{
			Taint: []string{"guaracloud_service.b"}, Config: config(2048, "b", "/uploads"), ConfigPlanChecks: action(attachment, plancheck.ResourceActionUpdate),
			Check: resource.TestCheckResourceAttrPair(attachment, "service_id", "guaracloud_service.b", "id"),
		},
	)
}

// A volume that is replaced anyway may be smaller than the old one.
func TestVolumeReplacedBySmaller(t *testing.T) {
	config := func(project string, size int) string {
		return projectConfig + fmt.Sprintf(`
resource "guaracloud_project" "other" {
  name = "Other"
}
resource "guaracloud_volume" "data" {
  project_id = guaracloud_project.%s.id
  name       = "uploads"
  size_mi    = %d
}`, project, size)
	}
	run(t, newFakeAPI(t),
		resource.TestStep{Config: config("test", 1024)},
		resource.TestStep{Config: config("other", 512), ConfigPlanChecks: action("guaracloud_volume.data", plancheck.ResourceActionDestroyBeforeCreate)},
	)
}

func TestDNS(t *testing.T) {
	record := func(name, body string) string {
		return fmt.Sprintf(`
resource "guaracloud_dns_record" "%s" {
  project_id = guaracloud_project.test.id
  zone_id    = guaracloud_dns_zone.zone.id
  %s
}`, name, body)
	}
	zone := projectConfig + `
resource "guaracloud_dns_zone" "zone" {
  project_id = guaracloud_project.test.id
  name       = "example.com.br"
}`
	all := func(address string) string {
		return zone +
			record("a", `
  type  = "A"
  name  = "www"
  value = "`+address+`"`) +
			record("aaaa", `
  type  = "AAAA"
  name  = "www"
  value = "2001:DB8:0::1"
  ttl   = 300`) +
			record("mx", `
  type     = "MX"
  name     = "@"
  value    = "mx.example.net"
  priority = 0`) +
			record("srv", `
  type     = "SRV"
  name     = "_sip._tcp"
  value    = "sip.example.net"
  priority = 10
  weight   = 5
  port     = 5060`) +
			record("caa", `
  type  = "CAA"
  name  = "@"
  value = "letsencrypt.org"
  flags = 0
  tag   = "issue"`) +
			record("txt", `
  type  = "TXT"
  name  = "@"
  value = "v=spf1 -all"`) +
			record("cname", `
  type  = "CNAME"
  name  = "blog"
  value = "acme.example.net"`) +
			record("ns", `
  type  = "NS"
  name  = "dev"
  value = "ns1.example.net"`)
	}
	const a, srv = "guaracloud_dns_record.a", "guaracloud_dns_record.srv"
	run(t, newFakeAPI(t),
		resource.TestStep{Config: all("203.0.113.10"), Check: resource.ComposeAggregateTestCheckFunc(
			hasAttr(a, "ttl", "3600"), hasAttr("guaracloud_dns_zone.zone", "status", "pending"),
		)},
		resource.TestStep{ResourceName: "guaracloud_dns_zone.zone", ImportState: true, ImportStateVerify: true},
		resource.TestStep{ResourceName: srv, ImportState: true, ImportStateVerify: true, ImportStateIdFunc: importID(srv, "project_id", "zone_id", "id")},
		resource.TestStep{Config: all("203.0.113.20"), ConfigPlanChecks: action(a, plancheck.ResourceActionUpdate), Check: hasAttr(a, "value", "203.0.113.20")},
		resource.TestStep{Config: zone + record("mx", `
  type  = "MX"
  name  = "@"
  value = "mx.example.net"`), ExpectError: regexp.MustCompile("MX records need priority")},
		resource.TestStep{Config: zone + record("a", `
  type     = "A"
  name     = "www"
  value    = "203.0.113.10"
  priority = 1`), ExpectError: regexp.MustCompile("A records do not take priority")},
		resource.TestStep{Config: zone + record("full", `
  type  = "A"
  name  = "www.example.com.br"
  value = "203.0.113.10"`), ExpectError: regexp.MustCompile(`Use\s+"www"\s+in`)},
	)
}

func TestCustomDomain(t *testing.T) {
	config := func(domain string) string {
		return serviceConfig(`
  name   = "api"
  public = true
  image  = { reference = "nginx:1" }`) + fmt.Sprintf(`
resource "guaracloud_custom_domain" "app" {
  project_id = guaracloud_project.test.id
  service_id = guaracloud_service.api.id
  domain     = "%s"
}`, domain)
	}
	const app = "guaracloud_custom_domain.app"
	run(t, newFakeAPI(t),
		resource.TestStep{Config: config("App.example.com"), ExpectError: regexp.MustCompile("must be lowercase")},
		resource.TestStep{Config: config("app.example.com"), Check: hasAttr(app, "dns_records.0.value", "ingress.guaracloud.com")},
		resource.TestStep{ResourceName: app, ImportState: true, ImportStateVerify: true, ImportStateIdFunc: importID(app, "project_id", "service_id", "id")},
		// The API answers with the ASCII form of the name.
		resource.TestStep{Config: config("café.com.br"), ConfigPlanChecks: action(app, plancheck.ResourceActionDestroyBeforeCreate), Check: hasAttr(app, "domain", "café.com.br")},
	)
}

// TestImportThenApply imports objects made outside Terraform, whose names and
// versions the API reports in another form, and then applies their
// configuration. Nothing may be replaced, and no variable or version changed.
func TestImportThenApply(t *testing.T) {
	f := newFakeAPI(t)
	c, err := client.New(f.url, fakeKey, "test")
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	project := "00000000-0000-4000-8000-0000000000aa"
	api, err := c.CreateService(ctx, project, client.Fields{
		"name": "api", "build_method": "image", "image_reference": "nginx:1", "port": 80, "env_vars": map[string]string{"TOKEN": "x"},
	})
	if err != nil {
		t.Fatal(err)
	}
	domain, err := c.AddDomain(ctx, project, api.ID, client.Fields{"domain": "café.com.br", "dns_provider": "external"})
	if err != nil {
		t.Fatal(err)
	}
	database, err := c.CreateCatalogService(ctx, project, client.Fields{"name": "main-db", "catalog_slug": "postgres", "version": "17-alpine"})
	if err != nil {
		t.Fatal(err)
	}
	config := fmt.Sprintf(`
resource "guaracloud_service" "api" {
  project_id = %[1]q
  name       = "api"
  port       = 80
  image      = { reference = "nginx:1" }
}
resource "guaracloud_custom_domain" "app" {
  project_id   = %[1]q
  service_id   = guaracloud_service.api.id
  domain       = "café.com.br"
  dns_provider = "external"
}
resource "guaracloud_catalog_service" "db" {
  project_id   = %[1]q
  name         = "main-db"
  catalog_slug = "postgres"
  version      = "17-alpine"
}`, project)
	persist := func(name, id string) resource.TestStep {
		return resource.TestStep{Config: config, ResourceName: name, ImportState: true, ImportStatePersist: true, ImportStateId: project + "/" + id}
	}
	const app = "guaracloud_custom_domain.app"
	run(t, f,
		persist(apiService, api.ID),
		persist(app, api.ID+"/"+domain.ID),
		persist(db, database.ID),
		resource.TestStep{
			Config: config,
			ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
				plancheck.ExpectResourceAction(apiService, plancheck.ResourceActionUpdate),
				plancheck.ExpectResourceAction(app, plancheck.ResourceActionUpdate),
				plancheck.ExpectResourceAction(db, plancheck.ResourceActionUpdate),
			}},
			Check: resource.ComposeAggregateTestCheckFunc(hasAttr(app, "domain", "café.com.br"), hasAttr(db, "version", "17-alpine"), func(*terraformState) error {
				if n := len(f.env[api.ID]); n != 1 {
					return fmt.Errorf("%d variables left, want 1", n)
				}
				for _, op := range []string{"PUT /projects/{projectId}/services/{id}/env", "PATCH /projects/{projectId}/catalog-services/{serviceId}"} {
					if f.count(op) != 0 {
						return fmt.Errorf("unexpected %s", op)
					}
				}
				return nil
			}),
		},
	)
}

func TestSameDomain(t *testing.T) {
	for b, want := range map[string]bool{"xn--caf-dma.com.br": true, "café.com.br": true, "cafe.com.br": false} {
		if sameDomain("café.com.br", b) != want {
			t.Errorf("%s: want %v", b, want)
		}
	}
	if !sameDomain("*.example.com", "*.example.com") {
		t.Error("wildcards must work")
	}
}

func TestCronWorker(t *testing.T) {
	config := func(body string) string {
		return databaseConfig(`name = "main-db"`, `
resource "guaracloud_service" "api" {
  project_id = guaracloud_project.test.id
  name       = "api"
  image      = { reference = "nginx:1" }
}
resource "guaracloud_cron_worker" "job" {
  project_id = guaracloud_project.test.id
  name       = "Nightly cleanup"
  schedule   = "0 3 * * *"
  `+body+`
}`)
	}
	const job = "guaracloud_cron_worker.job"
	http := func(more string) string {
		return config(`http = { endpoint_id = guaracloud_service.api.private_endpoint_id }` + "\n" + more)
	}
	run(t, newFakeAPI(t),
		resource.TestStep{Config: config(`payload_template = "[]"` + "\n" + `postgres = { service_id = "x", channel = "jobs" }`), ExpectError: regexp.MustCompile("must be a JSON object")},
		resource.TestStep{Config: config(""), ExpectError: regexp.MustCompile("(?i)exactly one of")},
		resource.TestStep{Config: http(""), Check: resource.ComposeAggregateTestCheckFunc(
			hasAttr(job, "timezone", "UTC"), hasAttr(job, "http.path", "/"), hasAttr(job, "payload_template", "{}"), hasAttr(job, "suspended", "false"),
		)},
		resource.TestStep{Config: http(`
  suspended        = true
  timezone         = "America/Sao_Paulo"
  payload_template = jsonencode({ job = "cleanup", at = "{{run_at}}", attempts = 2 })`),
			ConfigPlanChecks: action(job, plancheck.ResourceActionUpdate), Check: hasAttr(job, "suspended", "true")},
		resource.TestStep{ResourceName: job, ImportState: true, ImportStateVerify: true, ImportStateIdFunc: importID(job, "project_id", "id")},
		resource.TestStep{Config: http(""), Check: hasAttr(job, "suspended", "false")},
		resource.TestStep{Config: config(`
  suspended = true
  postgres  = {
    service_id = guaracloud_catalog_service.db.id
    channel    = "jobs"
  }`), ConfigPlanChecks: action(job, plancheck.ResourceActionDestroyBeforeCreate), Check: hasAttr(job, "suspended", "true")},
	)
}
