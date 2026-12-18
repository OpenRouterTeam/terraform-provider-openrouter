resource "openrouter_api_key" "shadow" {
  workspace_id = "550e8400-e29b-41d4-a716-446655440000"
  name         = "Shadow traffic"

  lifecycle {
    create_before_destroy = true
  }
}

resource "openrouter_workspace_shadow_key" "example" {
  workspace_id = openrouter_api_key.shadow.workspace_id
  key_hash     = openrouter_api_key.shadow.hash
}
