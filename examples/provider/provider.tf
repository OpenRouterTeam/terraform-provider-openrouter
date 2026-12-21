terraform {
  required_providers {
    openrouter = {
      source  = "OpenRouterTeam/openrouter"
      version = "0.3.505"
    }
  }
}

provider "openrouter" {
  server_url = "..." # Optional
}