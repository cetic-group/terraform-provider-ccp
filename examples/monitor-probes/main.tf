# CCP Monitor — watch the availability of a public web site and of a private
# TCP port, tested from the inside of its VPC.

terraform {
  required_providers {
    ccp = {
      source  = "cetic-group/ccp"
      version = "~> 7.9"
    }
  }
}

provider "ccp" {} # reads CCP_API_KEY

variable "workspace_id" {
  type        = string
  description = "UUID of an active CCP Monitor workspace (ccp_monitor_workspace.id)."
}

variable "vpc_id" {
  type        = string
  description = "UUID of the VPC of the private address, in the region of the workspace."
}

variable "private_target" {
  type        = string
  default     = "10.0.1.12:5432"
  description = "host:port inside a VNet of the VPC."
}

resource "ccp_monitor_probe" "site" {
  workspace_id = var.workspace_id
  name         = "site"
  target       = "https://www.example.com"
}

resource "ccp_monitor_probe" "database" {
  workspace_id     = var.workspace_id
  name             = "database"
  kind             = "tcp"
  target           = var.private_target
  interval_seconds = 300

  scope  = "private"
  vpc_id = var.vpc_id
}

# Empty after the first apply: the tester is created within a few minutes.
# Run `terraform apply -refresh-only`, then allow these addresses in your firewall.
output "tester_ips" {
  value = ccp_monitor_probe.database.tester_ips
}
