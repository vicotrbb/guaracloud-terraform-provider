data "guaracloud_dns_zone" "store" {
  name = "example.com.br"
}

resource "guaracloud_dns_record" "blog" {
  project_id = data.guaracloud_dns_zone.store.project_id
  zone_id    = data.guaracloud_dns_zone.store.id
  type       = "CNAME"
  name       = "blog"
  value      = "acme.example.net"
  ttl        = 300
}

resource "guaracloud_dns_record" "mail" {
  project_id = data.guaracloud_dns_zone.store.project_id
  zone_id    = data.guaracloud_dns_zone.store.id
  type       = "MX"
  name       = "@"
  value      = "mx.example.net"
  priority   = 10
}
