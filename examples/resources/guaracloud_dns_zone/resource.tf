data "guaracloud_project" "store" {
  slug = "store"
}

resource "guaracloud_dns_zone" "store" {
  project_id = data.guaracloud_project.store.id
  name       = "example.com.br"
}

# Set these at the registrar of the domain.
output "nameservers" {
  value = guaracloud_dns_zone.store.nameservers
}
