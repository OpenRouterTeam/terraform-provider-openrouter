terraform {
  required_providers {
    openrouter = {
      source  = "OpenRouterTeam/openrouter"
      version = "0.3.494"
    }
  }
}

provider "openrouter" {
  server_url = "..." # Optional
}