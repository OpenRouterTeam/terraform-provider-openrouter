terraform {
  required_providers {
    openrouter = {
      source  = "OpenRouterTeam/openrouter"
      version = "0.3.511"
    }
  }
}

provider "openrouter" {
  server_url = "..." # Optional
}