data "guaracloud_project" "store" {
  slug = "store"
}

data "guaracloud_service" "api" {
  project_id = data.guaracloud_project.store.id
  name       = "store-api"
}

resource "guaracloud_cron_worker" "cleanup" {
  project_id = data.guaracloud_project.store.id
  name       = "Nightly cleanup"
  schedule   = "0 3 * * *"
  timezone   = "America/Sao_Paulo"

  payload_template = jsonencode({
    job = "cleanup"
    at  = "{{run_at}}"
  })

  http = {
    endpoint_id = data.guaracloud_service.api.private_endpoint_id
    path        = "/jobs/cleanup"
  }
}
