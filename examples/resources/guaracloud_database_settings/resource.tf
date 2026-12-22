data "guaracloud_project" "store" {
  slug = "store"
}

resource "guaracloud_catalog_service" "db" {
  project_id   = data.guaracloud_project.store.id
  name         = "store-db"
  catalog_slug = "postgres"
}

resource "guaracloud_database_settings" "db" {
  project_id = data.guaracloud_project.store.id
  service_id = guaracloud_catalog_service.db.id

  ha_enabled     = true
  vector_enabled = true

  # Sundays at 04:00 UTC.
  maintenance_window = {
    day_of_week = 0
    hour_utc    = 4
  }
}
