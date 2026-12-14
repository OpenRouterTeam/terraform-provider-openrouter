# Route all requests through Anthropic's public endpoints.
resource "openrouter_workspace_routing_config" "anthropic_only" {
  workspace_id = "550e8400-e29b-41d4-a716-446655440000"

  default = [
    {
      provider = "anthropic"
      type     = "public"
    }
  ]
}

# Prefer Anthropic's public endpoints, then split fallback traffic across BYOK providers.
resource "openrouter_workspace_routing_config" "split_routing" {
  workspace_id = "550e8400-e29b-41d4-a716-446655440001"

  default = [
    {
      provider = "anthropic"
      type     = "public"
    },
    {
      split = [
        {
          provider = "anthropic"
          type     = "byok"
          share    = 70
        },
        {
          provider = "amazon-bedrock"
          type     = "byok"
          share    = 30
        }
      ]
    }
  ]

  models = {
    "anthropic/claude-4.5-sonnet-20250929" = {
      entries = [
        {
          split = [
            {
              provider = "anthropic"
              type     = "byok"
              share    = 70
            },
            {
              provider = "amazon-bedrock"
              type     = "byok"
              share    = 30
            }
          ]
        }
      ]
    }
  }

  request_overrides = {
    default_action = "ignore"
    fields = {
      "provider.order" = "reject"
    }
  }
}
