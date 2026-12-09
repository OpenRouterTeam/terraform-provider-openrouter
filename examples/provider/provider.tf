terraform {
  required_providers {
    openrouter = {
      source  = "OpenRouterTeam/openrouter"
      version = "0.3.417"
    }
  }
}

provider "openrouter" {
  server_url = "..." # Optional
}