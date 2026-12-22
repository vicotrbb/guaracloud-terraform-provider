data "guaracloud_project" "store" {
  slug = "store"
}

data "guaracloud_service" "api" {
  project_id = data.guaracloud_project.store.id
  name       = "store-api"
}

resource "guaracloud_volume" "uploads" {
  project_id = data.guaracloud_project.store.id
  name       = "uploads"
  size_mi    = 5120
}

resource "guaracloud_volume_attachment" "uploads" {
  project_id = data.guaracloud_project.store.id
  volume_id  = guaracloud_volume.uploads.id
  service_id = data.guaracloud_service.api.id
  mount_path = "/data/uploads"
}
