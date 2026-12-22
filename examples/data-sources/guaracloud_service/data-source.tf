data "guaracloud_project" "store" {
  slug = "store"
}

data "guaracloud_service" "api" {
  project_id = data.guaracloud_project.store.id
  name       = "store-api"
}
