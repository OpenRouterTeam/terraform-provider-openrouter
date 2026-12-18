terraform {
  required_providers {
    openrouter = {
      source = "OpenRouterTeam/openrouter"
    }
  }
}

variable "source_model" {
  type        = string
  description = "Exact model variant permaslug to match."
}

variable "target_endpoint_id" {
  type        = string
  description = "UUID of an eligible endpoint serving the source model."
}

resource "openrouter_workspace" "example" {
  name = "Shadow Workspace"
  slug = "shadow-workspace"
}

resource "openrouter_api_key" "shadow" {
  workspace_id = openrouter_workspace.example.id
  name         = "Shadow traffic"

  lifecycle {
    create_before_destroy = true
  }
}

resource "openrouter_workspace_shadow_key" "example" {
  workspace_id = openrouter_api_key.shadow.workspace_id
  key_hash     = openrouter_api_key.shadow.hash
}

resource "openrouter_shadow_rule" "example" {
  workspace_id       = openrouter_workspace_shadow_key.example.workspace_id
  source_model       = var.source_model
  target_endpoint_id = var.target_endpoint_id
  sample_percent     = 10
  enabled            = false
}
