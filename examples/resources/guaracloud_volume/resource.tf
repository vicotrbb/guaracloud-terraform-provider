data "guaracloud_project" "store" {
  slug = "store"
}

resource "guaracloud_volume" "uploads" {
  project_id = data.guaracloud_project.store.id
  name       = "uploads"
  size_mi    = 5120

  lifecycle {
    prevent_destroy = true
  }
}
