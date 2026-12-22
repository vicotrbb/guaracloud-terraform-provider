data "guaracloud_project" "store" {
  slug = "store"
}

# From a GitHub repository.
data "guaracloud_github_repository" "store" {
  full_name = "acme/store"
}

resource "guaracloud_service" "api" {
  project_id = data.guaracloud_project.store.id
  name       = "store-api"
  port       = 8080
  public     = true

  github = {
    repo_url        = data.guaracloud_github_repository.store.url
    branch          = data.guaracloud_github_repository.store.default_branch
    installation_id = data.guaracloud_github_repository.store.installation_id
    repo_id         = data.guaracloud_github_repository.store.id
    build_method    = "dockerfile"
  }

  environment_variables = {
    LOG_LEVEL = "info"
  }

  autoscaling = {
    min_replicas = 1
    max_replicas = 3
  }
}

# From an image in a private registry.
variable "registry_token" {
  type      = string
  sensitive = true
}

resource "guaracloud_service" "worker" {
  project_id   = data.guaracloud_project.store.id
  name         = "store-worker"
  service_type = "worker"
  replicas     = 2

  image = {
    reference = "ghcr.io/acme/store-worker:39"
    registry_credentials = {
      registry_url = "https://ghcr.io"
      username     = "acme"
      password     = var.registry_token
    }
  }
}
