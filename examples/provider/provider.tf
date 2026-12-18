terraform {
  required_providers {
    openrouter = {
      source  = "OpenRouterTeam/openrouter"
      version = "0.3.476"
    }
  }
}

provider "openrouter" {
  server_url = "..." # Optional
}