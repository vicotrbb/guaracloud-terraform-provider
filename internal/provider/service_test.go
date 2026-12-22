// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

const apiService = "guaracloud_service.api"

func serviceConfig(body string) string {
	return projectConfig + fmt.Sprintf(`
resource "guaracloud_service" "api" {
  project_id = guaracloud_project.test.id
  %s
}`, body)
}

func TestServiceFromGithub(t *testing.T) {
	f := newFakeAPI(t)
	const github = `
  name   = "api"
  github = { repo_url = "https://github.com/acme/store.git" }`
	const servicePath = "/projects/{projectId}/services/{id}"
	full := `
  name       = "backend"
  port       = 8080
  public     = true
  auto_deploy   = false
  http_protocol = "http2"
  github = {
    repo_url        = "https://github.com/acme/store.git"
    root_directory  = "/api"
    installation_id = 41234567
    repo_id         = 712345678
    build_method    = "dockerfile"
    dockerfile_path = "docker/Dockerfile"
    start_command   = var.none
  }
  environment_variables       = { LOG_LEVEL = "info", TOKEN = "s3cret" }
  build_environment_variables = ["LOG_LEVEL"]
  size        = { cpu_millis = 500, memory_mb = 1024 }
  autoscaling = { min_replicas = 1, max_replicas = 3 }`

	// The value of a variable is not known yet when the configuration is validated.
	const none = "\nvariable \"none\" {\n  type    = string\n  default = null\n}\n"

	run(t, f,
		resource.TestStep{Config: serviceConfig(github), Check: resource.ComposeAggregateTestCheckFunc(
			hasAttr(apiService, "port", "3000"),
			hasAttr(apiService, "url", "api-3de0c7:3000"),
			hasAttr(apiService, "private_address", "api-3de0c7:3000"),
			hasAttr(apiService, "github.branch", "main"),
			// The API reports the image it built, which is not configuration.
			resource.TestCheckNoResourceAttr(apiService, "image.reference"),
			resource.TestCheckNoResourceAttr(apiService, "github.installation_id"),
			resource.TestCheckNoResourceAttr(apiService, "replicas"),
		)},
		resource.TestStep{Config: serviceConfig(full) + none, ConfigPlanChecks: action(apiService, plancheck.ResourceActionUpdate), Check: resource.ComposeAggregateTestCheckFunc(
			hasAttr(apiService, "url", "https://api-acme.guaracloud.com"),
			hasAttr(apiService, "private_address", "api-3de0c7:8080"),
			hasAttr(apiService, "autoscaling.target_cpu_percent", "70"),
			hasAttr(apiService, "environment_variables.TOKEN", "s3cret"),
		)},
		resource.TestStep{
			ResourceName: apiService, ImportState: true, ImportStateVerify: true, ImportStateIdFunc: importID(apiService, "project_id", "id"),
			ImportStateVerifyIgnore: []string{"github.repo_url"}, // The fake keeps the .git suffix, but the import has nothing to compare with.
		},
		// A change made outside Terraform is put back.
		resource.TestStep{
			PreConfig: func() { f.mu.Lock(); f.env[text(only(f, f.services)["id"])] = []any{}; f.mu.Unlock() },
			Config:    serviceConfig(full) + none, ConfigPlanChecks: action(apiService, plancheck.ResourceActionUpdate),
			Check: hasAttr(apiService, "environment_variables.%", "2"),
		},
		// Back to the defaults: everything that was set is undone, except the
		// variables, which are no longer managed.
		resource.TestStep{Config: serviceConfig(github), Check: resource.ComposeAggregateTestCheckFunc(
			hasAttr(apiService, "public", "false"),
			hasAttr(apiService, "github.build_method", "buildpack"),
			hasAttr(apiService, "github.root_directory", "/"),
			resource.TestCheckNoResourceAttr(apiService, "size.cpu_millis"),
			resource.TestCheckNoResourceAttr(apiService, "autoscaling.min_replicas"),
			resource.TestCheckNoResourceAttr(apiService, "environment_variables.%"),
			func(*terraformState) error {
				if n := len(f.env[text(only(f, f.services)["id"])]); n != 2 {
					return fmt.Errorf("%d variables left, want 2", n)
				}
				if n := f.count("POST /projects/{projectId}/services"); n != 1 {
					return fmt.Errorf("the service was created %d times", n)
				}
				return nil
			},
		)},
		resource.TestStep{Config: serviceConfig(github + "\nenvironment_variables = {}"), Check: func(*terraformState) error {
			if n := len(f.env[text(only(f, f.services)["id"])]); n != 0 {
				return fmt.Errorf("%d variables left, want none", n)
			}
			return nil
		}},
		// New source with the same build settings: needs a deployment of its own.
		resource.TestStep{Config: serviceConfig(`
  name   = "api"
  github = { repo_url = "https://github.com/acme/other" }`), Check: func(*terraformState) error {
			if n := f.count("POST /projects/{projectId}/services/{serviceId}/deployments"); n != 1 {
				return fmt.Errorf("%d deployments started for the new source, want 1", n)
			}
			return nil
		}},
		resource.TestStep{Config: serviceConfig(`
  name   = "api"
  github = {
    repo_url = "https://github.com/acme/other"
    branch   = "develop"
  }`), ExpectError: regexp.MustCompile("branch cannot be changed through the API")},
		// Another kind of source cannot be set in place.
		resource.TestStep{Config: serviceConfig(`
  name  = "api"
  image = { reference = "ghcr.io/acme/store:1" }`), ConfigPlanChecks: action(apiService, plancheck.ResourceActionDestroyBeforeCreate)},
	)
	if n := f.count("PATCH " + servicePath + "/build-method"); n != 2 {
		t.Errorf("build method changed %d times, want 2", n)
	}
}

// deployments checks how many deployments the provider asked for.
func deployments(f *fakeAPI, want int) resource.TestCheckFunc {
	return func(*terraformState) error {
		if n := f.count("POST /projects/{projectId}/services/{serviceId}/deployments"); n != want {
			return fmt.Errorf("%d deployments requested, want %d", n, want)
		}
		return nil
	}
}

func TestServiceFromImage(t *testing.T) {
	f := newFakeAPI(t)
	image := func(tag, extra string) string {
		return serviceConfig(fmt.Sprintf(`
  name  = "api"
  image = {
    reference = "ghcr.io/acme/store:%s"
    registry_credentials = { registry_url = "https://ghcr.io", username = "acme", password = "s3cret" }
  }
  %s`, tag, extra))
	}
	run(t, f,
		resource.TestStep{Config: image("1", "replicas = 2"), Check: hasAttr(apiService, "replicas", "2")},
		resource.TestStep{
			ResourceName: apiService, ImportState: true, ImportStateVerify: true, ImportStateIdFunc: importID(apiService, "project_id", "id"),
			ImportStateVerifyIgnore: []string{"image.registry_credentials"},
		},
		// Addresses stay known, so that resources that use them are not planned again.
		resource.TestStep{Config: image("2", "replicas = 2"), ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
			plancheck.ExpectResourceAction(apiService, plancheck.ResourceActionUpdate),
			plancheck.ExpectKnownValue(apiService, tfjsonpath.New("url"), knownvalue.StringExact("api-3de0c7:3000")),
		}}},
		// The service keeps running the old version, but the apply must fail.
		resource.TestStep{Config: image("broken", "replicas = 2"), ExpectError: regexp.MustCompile("deploy_crash_loop")},
		// The API already reports the new image, but it is not deployed.
		resource.TestStep{
			PreConfig: func() { f.mu.Lock(); f.repaired = true; f.mu.Unlock() },
			Config:    image("broken", "replicas = 2"), ConfigPlanChecks: action(apiService, plancheck.ResourceActionUpdate),
			Check: deployments(f, 1),
		},
		// A failed service is deployed again once, with all the changes.
		resource.TestStep{
			PreConfig: func() { f.mu.Lock(); only(f, f.services)["status"] = "failed"; f.mu.Unlock() },
			Config:    image("broken", "replicas = 2\nport = 9000\nenvironment_variables = { A = \"x\" }"),
			Check:     resource.ComposeAggregateTestCheckFunc(deployments(f, 2), hasAttr(apiService, "port", "9000")),
		},
		resource.TestStep{Config: image("3", "replicas = 2"), ConfigPlanChecks: action(apiService, plancheck.ResourceActionUpdate), Check: deployments(f, 2)},
		// The credentials were removed outside Terraform.
		resource.TestStep{
			PreConfig: func() {
				f.mu.Lock()
				only(f, f.services)["has_registry_credentials"] = false
				f.mu.Unlock()
			},
			Config: image("3", ""), ConfigPlanChecks: action(apiService, plancheck.ResourceActionUpdate),
			Check: func(*terraformState) error {
				if only(f, f.services)["has_registry_credentials"] != true {
					return fmt.Errorf("credentials were not restored")
				}
				return nil
			},
		},
		resource.TestStep{Config: serviceConfig(`
  name         = "api"
  service_type = "worker"
  image        = { reference = "ghcr.io/acme/store:3" }`), ConfigPlanChecks: action(apiService, plancheck.ResourceActionUpdate), Check: hasAttr(apiService, "service_type", "worker")},
	)
}

func TestServiceWorkerTurnsPublicOff(t *testing.T) {
	config := func(kind, extra string) string {
		return serviceConfig(fmt.Sprintf(`
  name         = "api"
  service_type = "%s"
  image        = { reference = "ghcr.io/acme/store:1" }
  %s`, kind, extra))
	}
	run(t, newFakeAPI(t),
		resource.TestStep{Config: config("web", `
  public        = true
  http_protocol = "grpc"`)},
		resource.TestStep{Config: config("worker", ""), Check: hasAttr(apiService, "public", "false")},
	)
}

func TestServiceFirstDeploymentFails(t *testing.T) {
	f := newFakeAPI(t)
	config := func(tag string) string {
		return serviceConfig(`
  name  = "api"
  image = { reference = "ghcr.io/acme/store:` + tag + `" }`)
	}
	run(t, f,
		resource.TestStep{Config: config("broken"), ExpectError: regexp.MustCompile("did not deploy")},
		// The failed service is still tracked, and replaced.
		resource.TestStep{Config: config("1"), Check: func(*terraformState) error { only(f, f.services); return nil }},
	)
}

func TestServiceValidation(t *testing.T) {
	const image = `image = { reference = "nginx:1" }`
	var steps []resource.TestStep
	for _, c := range []struct{ body, want string }{
		{`name = "api"`, "Missing Attribute Configuration|Exactly one of"},
		{`name = "api"` + "\n" + image + "\n" + `github = { repo_url = "https://github.com/a/b" }`, "Invalid Attribute Combination"},
		{`name = "api"` + "\n" + image + "\nenvironment_variables = { A = \"x\", B = null }", "(?i)null"},
		{`name = "a/b"` + "\n" + image, "must not contain"},
		{`name = "api"` + "\n" + image + "\nreplicas = 2\nautoscaling = { min_replicas = 1, max_replicas = 2 }", "Invalid Attribute Combination"},
		{`name = "api"` + "\n" + image + "\nautoscaling = { min_replicas = 3, max_replicas = 2 }", "must not be greater"},
		{`name = "api"` + "\n" + image + "\npublic = true\nservice_type = \"worker\"", "cannot be public"},
		{`name = "api"` + "\n" + image + "\nhttp_protocol = \"grpc\"\nservice_type = \"worker\"", "only for web services"},
		{`name = "api"` + "\n" + image + "\nenvironment_variables = { \"a-b\" = \"x\" }", "must start with a letter"},
		{`name = "api"` + "\n" + image + "\nbuild_environment_variables = [\"A\"]", "Invalid Attribute Combination"},
		{`name = "api"` + "\n" + `github = { repo_url = "https://github.com/a/b", dockerfile_path = "x" }`, "dockerfile_path needs"},
		{`name = "api"` + "\n" + `github = { repo_url = "https://github.com/a/b", build_method = "dockerfile", start_command = "x" }`, "need build_method"},
	} {
		steps = append(steps, resource.TestStep{Config: serviceConfig(c.body), PlanOnly: true, ExpectError: regexp.MustCompile(c.want)})
	}
	run(t, newFakeAPI(t), steps...)
}
