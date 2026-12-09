# CCP Monitor alerting — an action group (CCP e-mail + signed webhook) and two
# alert rules, one written by hand and one copied from the template catalog.
#
# The CCP Monitor workspace is not managed here: pass its UUID, shown in the
# console (Monitor > Workspaces). The CLI accepts the workspace name instead
# (`cetic monitor alert rule list --workspace <name>`). Once the provider
# offers a `ccp_monitor_workspace` resource, reference its `id` instead.

terraform {
  required_providers {
    ccp = {
      source  = "cetic-group/ccp"
      version = "~> 7.0"
    }
  }
}

provider "ccp" {
  # api_key is read from CCP_API_KEY when omitted.
}

variable "workspace_id" {
  type        = string
  description = "UUID of the CCP Monitor workspace."
}

variable "oncall_email" {
  type        = string
  description = "Email address notified (any address, except a disabled member of the organization)."
}

variable "webhook_url" {
  type        = string
  sensitive   = true
  description = "HTTPS endpoint receiving the signed notifications (port 443 or 8443)."
}

resource "ccp_monitor_action_group" "oncall" {
  workspace_id = var.workspace_id
  name         = "On-call"
  description  = "Platform team on-call"

  receivers = [
    { type = "email", address = var.oncall_email },
    { type = "webhook", url = var.webhook_url },
  ]
}

resource "ccp_monitor_alert_rule" "vm_cpu" {
  workspace_id = var.workspace_id
  name         = "VM CPU above 90 %"
  signal       = "metrics"
  query        = "max by (ccp_resource_name) (ccp_resource_cpu_utilization{ccp_resource_type=\"vm\"})"
  operator     = ">"
  threshold    = 0.9
  for_seconds  = 300
  severity     = "warning"
  labels       = { team = "infra" }

  action_group_ids = [ccp_monitor_action_group.oncall.id]
}

data "ccp_monitor_alert_templates" "app" {
  workspace_id  = var.workspace_id
  resource_type = "application"
}

locals {
  app_5xx = one([for t in data.ccp_monitor_alert_templates.app.templates : t if t.id == "app_http_5xx"])
}

resource "ccp_monitor_alert_rule" "app_5xx" {
  workspace_id = var.workspace_id
  name         = "Application 5xx"
  template     = local.app_5xx.id
  signal       = local.app_5xx.signal
  query        = local.app_5xx.query
  operator     = local.app_5xx.operator
  threshold    = local.app_5xx.threshold
  for_seconds  = local.app_5xx.for_seconds
  severity     = "critical"

  action_group_ids = [ccp_monitor_action_group.oncall.id]
}

# The HMAC secret the webhook receiver checks signatures with. Returned once,
# at creation: store it in your secret manager.
output "webhook_signing_secret" {
  value     = ccp_monitor_action_group.oncall.signing_secret
  sensitive = true
}
