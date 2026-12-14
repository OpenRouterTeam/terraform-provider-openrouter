data "openrouter_workspace_routing_configs" "all" {}

output "provider_routing_configs" {
  value = data.openrouter_workspace_routing_configs.all.data
}
