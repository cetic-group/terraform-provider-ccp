# CCP Monitor — route the platform metrics of a VM, of a managed PostgreSQL
# database and of a bastion to an observability workspace, without any agent.
#
#   - a ccp_monitor_workspace in the region of the resources,
#   - one ccp_monitor_diagnostic_setting per connected resource.
#
# The VM, the database and the bastion must already be running in the same
# region.

terraform {
  required_providers {
    ccp = {
      source  = "cetic-group/ccp"
      version = "~> 7.9"
    }
  }
}

provider "ccp" {} # reads CCP_API_KEY

# ─── Inputs ──────────────────────────────────────────────────────────────────

variable "region" {
  type        = string
  default     = "RNN"
  description = "Region of the workspace — the one of the VM and the database."
}

variable "vm_id" {
  type        = string
  description = "UUID of the VM to monitor (ccp_vm_instance.id)."
}

variable "pg_instance_id" {
  type        = string
  description = "UUID of the PostgreSQL instance to monitor (ccp_db_pg_instance.id)."
}

variable "bastion_id" {
  type        = string
  description = "UUID of the bastion whose sessions and audit log are monitored (ccp_bastion.id)."
}

variable "cluster_id" {
  description = "UUID of a managed Kubernetes cluster."
  type        = string
}

# ─── Workspace ───────────────────────────────────────────────────────────────
# Creation waits until the workspace is active (a few minutes).

resource "ccp_monitor_workspace" "main" {
  name                   = "observability"
  region                 = var.region
  metrics_retention_days = 90

  # At most 20 € of ingestion per day, e-mail alert at 80 %.
  daily_cap_cents = 2000
}

# ─── Connected resources ─────────────────────────────────────────────────────
# Collection starts within a minute: status is `activating` after apply, then
# `active` once the first metrics are written.

resource "ccp_monitor_diagnostic_setting" "vm" {
  workspace_id  = ccp_monitor_workspace.main.id
  resource_type = "vm"
  resource_id   = var.vm_id
}

resource "ccp_monitor_diagnostic_setting" "postgres" {
  workspace_id  = ccp_monitor_workspace.main.id
  resource_type = "database"
  resource_id   = var.pg_instance_id
}

# Network and platform services (vpn_gateway, registry, load_balancer,
# application_gateway, bastion) connect the same way. A bastion also exports
# its audit log into the workspace logs.
resource "ccp_monitor_diagnostic_setting" "bastion" {
  workspace_id  = ccp_monitor_workspace.main.id
  resource_type = "bastion"
  resource_id   = var.bastion_id
}

# Kubernetes cluster: the platform installs a collector in it.
resource "ccp_monitor_k8s_collector" "main" {
  workspace_id = ccp_monitor_workspace.main.id
  cluster_id   = var.cluster_id
  signals      = ["metrics", "logs", "traces"]
}

# ─── Outputs ─────────────────────────────────────────────────────────────────

output "workspace_id" {
  value = ccp_monitor_workspace.main.id
}

output "collection_status" {
  description = "Collection status of each connected resource."
  value = {
    vm       = ccp_monitor_diagnostic_setting.vm.status
    postgres = ccp_monitor_diagnostic_setting.postgres.status
    bastion  = ccp_monitor_diagnostic_setting.bastion.status
  }
}
