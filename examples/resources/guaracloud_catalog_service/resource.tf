data "guaracloud_project" "store" {
  slug = "store"
}

resource "guaracloud_catalog_service" "db" {
  project_id   = data.guaracloud_project.store.id
  name         = "store-db"
  catalog_slug = "postgres"
  version      = "17-alpine"

  storage_size_gi = 10
  user_config = {
    databaseName = "store"
  }

  lifecycle {
    prevent_destroy = true
  }
}
