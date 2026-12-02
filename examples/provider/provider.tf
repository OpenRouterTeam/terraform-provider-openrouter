terraform {
  required_providers {
    openrouter = {
      source  = "OpenRouterTeam/openrouter"
      version = "0.3.340"
    }
  }
}

provider "openrouter" {
  server_url = "..." # Optional
}