data "guaracloud_project" "store" {
  slug = "store"
}

data "guaracloud_service" "api" {
  project_id = data.guaracloud_project.store.id
  name       = "store-api"
}

# With the DNS on Guara DNS, no records are needed.
resource "guaracloud_dns_zone" "store" {
  project_id = data.guaracloud_project.store.id
  name       = "example.com.br"
}

resource "guaracloud_custom_domain" "api" {
  project_id   = data.guaracloud_project.store.id
  service_id   = data.guaracloud_service.api.id
  domain       = "api.${guaracloud_dns_zone.store.name}"
  dns_provider = "guara_dns"
}

# With the DNS elsewhere, create the records in dns_records.
resource "guaracloud_custom_domain" "external" {
  project_id   = data.guaracloud_project.store.id
  service_id   = data.guaracloud_service.api.id
  domain       = "api.example.com"
  dns_provider = "external"
}

output "dns_records" {
  value = guaracloud_custom_domain.external.dns_records
}
