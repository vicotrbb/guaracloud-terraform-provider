data "guaracloud_project" "store" {
  slug = "store"
}

resource "guaracloud_catalog_service" "db" {
  project_id   = data.guaracloud_project.store.id
  name         = "store-db"
  catalog_slug = "postgres"
}

resource "guaracloud_database_public_access" "db" {
  project_id    = data.guaracloud_project.store.id
  service_id    = guaracloud_catalog_service.db.id
  allowed_cidrs = ["203.0.113.7/32"]
}
