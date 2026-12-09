---
page_title: "ccp_monitor_alert_templates Data Source - ccp"
subcategory: "Monitor"
description: |-
  Ready-made CCP Monitor alert rule templates (static catalog).
---

# ccp_monitor_alert_templates (Data Source)

Lists the ready-made alert rule templates of CCP Monitor — `vm_cpu_high`,
`vm_memory_high`, `vm_down`, `container_cpu_high`, `container_memory_high`,
`container_disk_high`, `container_down`, `vm_scale_set_cpu_high`,
`container_scale_set_cpu_high`, `database_down`, `database_members_not_ready`,
`app_http_5xx`, `app_error_logs` — to copy
into a [`ccp_monitor_alert_rule`](../resources/monitor_alert_rule.md).

## Example Usage

```hcl
data "ccp_monitor_alert_templates" "vm" {
  workspace_id  = var.monitor_workspace_id
  resource_type = "vm"
}
```

## Argument Reference

- `workspace_id` - (Required) UUID of the CCP Monitor workspace the catalog
  is read through.
- `resource_type` - (Optional) Keep only the templates of this kind: `vm`,
  `container`, `vm_scale_set`, `container_scale_set`, `database` (DBaaS
  instances connected to the workspace) or `application`.

## Attributes Reference

- `templates` - List of templates, each with:
  - `id` - Template id, for `ccp_monitor_alert_rule.template`.
  - `resource_type` - Kind of resource watched.
  - `signal` - `metrics` or `logs`.
  - `query` - PromQL or LogQL query.
  - `operator` - Comparison operator.
  - `threshold` - Suggested threshold.
  - `for_seconds` - Suggested duration, in seconds.
  - `severity` - Suggested severity.
