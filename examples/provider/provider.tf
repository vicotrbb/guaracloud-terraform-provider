terraform {
  required_providers {
    guaracloud = {
      source  = "vicotrbb/guaracloud"
      version = "~> 0.1"
    }
  }
}

# Reads the API key from the GUARA_API_KEY environment variable.
provider "guaracloud" {}

resource "guaracloud_project" "store" {
  name = "Store"
}

resource "guaracloud_catalog_service" "db" {
  project_id   = guaracloud_project.store.id
  name         = "store-db"
  catalog_slug = "postgres"
  version      = "17-alpine"
}

data "guaracloud_catalog_service_credentials" "db" {
  project_id = guaracloud_project.store.id
  service_id = guaracloud_catalog_service.db.id
}

resource "guaracloud_service" "api" {
  project_id = guaracloud_project.store.id
  name       = "store-api"
  port       = 8080
  public     = true

  image = {
    reference = "ghcr.io/acme/store:39"
  }

  environment_variables = {
    DATABASE_URL = data.guaracloud_catalog_service_credentials.db.connection_string
  }
}

output "url" {
  value = guaracloud_service.api.url
}
