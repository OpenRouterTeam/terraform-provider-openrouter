terraform {
  required_providers {
    openrouter = {
      source  = "OpenRouterTeam/openrouter"
      version = "0.3.479"
    }
  }
}

provider "openrouter" {
  server_url = "..." # Optional
}