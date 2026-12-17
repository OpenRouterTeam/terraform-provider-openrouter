resource "openrouter_shadow_rule" "example" {
  workspace_id       = openrouter_workspace_shadow_key.example.workspace_id
  source_model       = "openai/gpt-4o-2024-11-20"
  target_endpoint_id = "7f1e2d3c-4b5a-4c6d-8e7f-901234567890"
  sample_percent     = 10
  enabled            = false
}
