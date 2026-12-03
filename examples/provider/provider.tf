terraform {
  required_providers {
    openrouter = {
      source  = "OpenRouterTeam/openrouter"
      version = "0.3.358"
    }
  }
}

provider "openrouter" {
  server_url = "..." # Optional
}