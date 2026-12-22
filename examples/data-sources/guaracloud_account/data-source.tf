data "guaracloud_account" "current" {}

output "plan" {
  value = data.guaracloud_account.current.tier
}
