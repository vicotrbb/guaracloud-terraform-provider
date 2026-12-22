data "guaracloud_catalog_item" "postgres" {
  slug = "postgres"
}

output "postgres_versions" {
  value = data.guaracloud_catalog_item.postgres.versions
}
