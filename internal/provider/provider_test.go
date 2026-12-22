// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"testing"
	"time"

	fwprovider "github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func factories(p fwprovider.Provider) map[string]func() (tfprotov6.ProviderServer, error) {
	return map[string]func() (tfprotov6.ProviderServer, error){"guaracloud": providerserver.NewProtocol6WithError(p)}
}

// run applies the steps with a real Terraform against the fake API, and checks
// that nothing is left behind.
func run(t *testing.T, f *fakeAPI, steps ...resource.TestStep) {
	t.Helper()
	t.Parallel()
	for i := range steps {
		if steps[i].Config != "" {
			steps[i].Config = fmt.Sprintf("provider \"guaracloud\" {\n  api_key = %q\n  api_url = %q\n}\n", fakeKey, f.url) + steps[i].Config
		}
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(&guaraProvider{version: "test", pollInterval: time.Millisecond}),
		Steps:                    steps,
		CheckDestroy: func(*terraform.State) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			if n := len(f.projects) + len(f.services) + len(f.volumes) + len(f.zones) + len(f.crons); n > 0 {
				return fmt.Errorf("%d objects left after destroy", n)
			}
			return nil
		},
	})
}

const projectConfig = `
resource "guaracloud_project" "test" {
  name = "Acme Store"
}
`

func hasAttr(name, key, value string) resource.TestCheckFunc {
	return resource.TestCheckResourceAttr(name, key, value)
}

// importID joins attributes of a resource into its import ID.
func importID(name string, attrs ...string) resource.ImportStateIdFunc {
	return func(s *terraform.State) (string, error) {
		id := ""
		for i, a := range attrs {
			if i > 0 {
				id += "/"
			}
			id += s.RootModule().Resources[name].Primary.Attributes[a]
		}
		return id, nil
	}
}

func action(name string, a plancheck.ResourceActionType) resource.ConfigPlanChecks {
	return resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(name, a)}}
}

func TestProviderSchema(t *testing.T) {
	server, err := providerserver.NewProtocol6WithError(&guaraProvider{})()
	if err != nil {
		t.Fatal(err)
	}
	resp, err := server.GetProviderSchema(context.Background(), &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range resp.Diagnostics {
		t.Errorf("%s: %s", d.Summary, d.Detail)
	}
}

func TestProviderNeedsKey(t *testing.T) {
	f := newFakeAPI(t)
	t.Setenv(envAPIURL, f.url)
	t.Setenv(envAPIKey, "")
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(&guaraProvider{}),
		Steps: []resource.TestStep{
			{Config: `data "guaracloud_account" "me" {}`, ExpectError: regexp.MustCompile("Missing Guara Cloud API key")},
			{Config: `
provider "guaracloud" { api_key = "wrong" }
data "guaracloud_account" "me" {}`, ExpectError: regexp.MustCompile("INVALID_API_KEY")},
			{Config: `
provider "guaracloud" {
  api_key = "k"
  api_url = "http://example.com"
}
data "guaracloud_account" "me" {}`, ExpectError: regexp.MustCompile("must be an https:// URL")},
		},
	})
}

func TestProject(t *testing.T) {
	f := newFakeAPI(t)
	const name = "guaracloud_project.test"
	run(t, f,
		resource.TestStep{Config: projectConfig, Check: resource.ComposeAggregateTestCheckFunc(
			hasAttr(name, "slug", "acme-store"), hasAttr(name, "deploy_region", "br-gru"), resource.TestCheckNoResourceAttr(name, "description"),
		)},
		resource.TestStep{ResourceName: name, ImportState: true, ImportStateVerify: true},
		resource.TestStep{Config: `
resource "guaracloud_project" "test" {
  name        = "Acme Shop"
  description = "All of it"
}`, ConfigPlanChecks: action(name, plancheck.ResourceActionUpdate), Check: hasAttr(name, "description", "All of it")},
		// The API stores a cleared description as an empty string.
		resource.TestStep{Config: projectConfig, Check: resource.TestCheckNoResourceAttr(name, "description")},
		// Deleted outside Terraform.
		resource.TestStep{
			PreConfig:        func() { f.mu.Lock(); clear(f.projects); f.mu.Unlock() },
			Config:           projectConfig,
			ConfigPlanChecks: action(name, plancheck.ResourceActionCreate),
		},
	)
}

func TestDataSources(t *testing.T) {
	run(t, newFakeAPI(t), resource.TestStep{Config: projectConfig + `
resource "guaracloud_catalog_service" "db" {
  project_id   = guaracloud_project.test.id
  name         = "main-db"
  catalog_slug = "postgres"
}
resource "guaracloud_dns_zone" "zone" {
  project_id = guaracloud_project.test.id
  name       = "example.com.br"
}
data "guaracloud_account" "me" {}
data "guaracloud_project" "by_slug" { slug = guaracloud_project.test.slug }
data "guaracloud_project" "by_id"   { id = guaracloud_project.test.id }
data "guaracloud_service" "by_name" {
  project_id = guaracloud_project.test.id
  name       = guaracloud_catalog_service.db.name
}
data "guaracloud_service" "by_id" {
  project_id = guaracloud_project.test.id
  id         = guaracloud_catalog_service.db.id
}
data "guaracloud_catalog_item" "postgres" { slug = "postgres" }
data "guaracloud_catalog_service_credentials" "db" {
  project_id = guaracloud_project.test.id
  service_id = guaracloud_catalog_service.db.id
}
data "guaracloud_dns_zone" "zone" { name = guaracloud_dns_zone.zone.name }
data "guaracloud_github_repository" "store" { full_name = "acme/store" }
`, Check: resource.ComposeAggregateTestCheckFunc(
		hasAttr("data.guaracloud_account.me", "api_key_scopes.0", "write"),
		hasAttr("data.guaracloud_project.by_slug", "name", "Acme Store"),
		hasAttr("data.guaracloud_project.by_id", "slug", "acme-store"),
		hasAttr("data.guaracloud_service.by_name", "build_method", "catalog"),
		hasAttr("data.guaracloud_service.by_id", "private_address", "main-db-3de0c7:5432"),
		hasAttr("data.guaracloud_catalog_item.postgres", "default_version", "17-alpine"),
		hasAttr("data.guaracloud_catalog_item.postgres", "user_config_types.maxConnections", "number"),
		hasAttr("data.guaracloud_catalog_item.postgres", "ports.tcp-postgres", "5432"),
		hasAttr("data.guaracloud_catalog_service_credentials.db", "fields.password", "s3cret"),
		hasAttr("data.guaracloud_dns_zone.zone", "nameservers.#", "2"),
		hasAttr("data.guaracloud_github_repository.store", "installation_id", "41234567"),
	)})
}

// TestAccLive creates and destroys a real project with a real service. It runs
// with TF_ACC=1 and GUARA_API_KEY set.
func TestAccLive(t *testing.T) {
	config := func(port int) string {
		return fmt.Sprintf(`
resource "guaracloud_project" "test" {
  name        = "tf-acc-%d"
  description = "Terraform provider acceptance test"
}
resource "guaracloud_service" "test" {
  project_id = guaracloud_project.test.id
  name       = "hello"
  image      = { reference = "nginxinc/nginx-unprivileged:1.29-alpine" }
  port       = %d
  environment_variables = { GREETING = "hello" }
}`, os.Getpid(), port)
	}
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(&guaraProvider{version: "test"}),
		Steps: []resource.TestStep{
			{Config: config(8080), Check: hasAttr("guaracloud_service.test", "port", "8080")},
			{ResourceName: "guaracloud_service.test", ImportState: true, ImportStateVerify: true, ImportStateIdFunc: importID("guaracloud_service.test", "project_id", "id")},
			{Config: config(8081), Check: hasAttr("guaracloud_service.test", "port", "8081")},
		},
	})
}
