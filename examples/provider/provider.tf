terraform {
  required_providers {
    openrouter = {
      source  = "OpenRouterTeam/openrouter"
      version = "0.3.430"
    }
  }
}

provider "openrouter" {
  server_url = "..." # Optional
}