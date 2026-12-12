# CCP Monitor — a key to send metrics, logs and traces to a workspace,
# rotated every 90 days.

terraform {
  required_providers {
    ccp = {
      source  = "cetic-group/ccp"
      version = "~> 7.11"
    }
    time = {
      source  = "hashicorp/time"
      version = "~> 0.12"
    }
  }
}

provider "ccp" {} # reads CCP_API_KEY

variable "workspace_id" {
  type        = string
  description = "UUID of an active CCP Monitor workspace (ccp_monitor_workspace.id)."
}

# Changes of id at the first apply run after the 90 days.
resource "time_rotating" "key" {
  rotation_days = 90
}

resource "ccp_monitor_ingestion_key" "app" {
  workspace_id     = var.workspace_id
  name             = "app"
  signals          = ["metrics", "logs", "traces"]
  rotation_trigger = time_rotating.key.id
}

# Sent by the application as `Authorization: Bearer <token>`.
output "token" {
  value     = ccp_monitor_ingestion_key.app.token
  sensitive = true
}
