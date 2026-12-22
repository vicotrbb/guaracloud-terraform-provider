# Terraform Provider for Guara Cloud

Manage [Guara Cloud](https://guaracloud.com) projects, services, databases, domains, DNS, volumes and cron workers as code, with [Terraform](https://www.terraform.io) 1.0 or later or [OpenTofu](https://opentofu.org).

## Usage

Create an API key with the `write` scope in the [dashboard](https://app.guaracloud.com) and export it:

```shell
export GUARA_API_KEY="..."
```

```terraform
terraform {
  required_providers {
    guaracloud = {
      source  = "vicotrbb/guaracloud"
      version = "~> 0.1"
    }
  }
}

provider "guaracloud" {}

resource "guaracloud_project" "store" {
  name = "Store"
}

resource "guaracloud_service" "web" {
  project_id = guaracloud_project.store.id
  name       = "store-web"
  port       = 8080
  public     = true
  image      = { reference = "nginxinc/nginx-unprivileged:1.29-alpine" }
}

output "url" {
  value = guaracloud_service.web.url
}
```

See [docs](docs/index.md) for every resource and data source, and [examples](examples) for more configurations.

## Good to know

- **Secrets are in the state.** Environment variables, registry passwords and database credentials are stored in the Terraform state. Keep it in an encrypted backend with restricted access.
- **Accounts are read-only.** The Guara Cloud API cannot create accounts, team members or API keys, or change the plan. The `guaracloud_account` data source reads the current account.
- **The branch of a service is set on creation.** The API has no operation to change it, so change it in the dashboard first and then in the configuration.

## Development

You need the Go version in [go.mod](go.mod), Terraform and [golangci-lint](https://golangci-lint.run). See [CONTRIBUTING.md](CONTRIBUTING.md).

## License

[MPL-2.0](LICENSE)
