data "guaracloud_project" "store" {
  slug = "store"
}

data "guaracloud_service" "db" {
  project_id = data.guaracloud_project.store.id
  name       = "store-db"
}

data "guaracloud_catalog_service_credentials" "db" {
  project_id = data.guaracloud_project.store.id
  service_id = data.guaracloud_service.db.id
}

output "database_url" {
  value     = data.guaracloud_catalog_service_credentials.db.connection_string
  sensitive = true
}
