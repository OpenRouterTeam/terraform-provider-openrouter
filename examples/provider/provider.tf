terraform {
  required_providers {
    openrouter = {
      source  = "OpenRouterTeam/openrouter"
      version = "0.3.360"
    }
  }
}

provider "openrouter" {
  server_url = "..." # Optional
}