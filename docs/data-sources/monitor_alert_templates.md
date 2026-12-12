---
page_title: "ccp_monitor_alert_templates Data Source - ccp"
subcategory: "Monitor"
description: |-
  Ready-made CCP Monitor alert rule templates (static catalog).
---

# ccp_monitor_alert_templates (Data Source)

Lists the ready-made alert rule templates of CCP Monitor (59 in
platform v4.48.0) — for example `vm_cpu_high`, `container_down`, `database_down`,
`vpn_site_disconnected`, `registry_storage_high`,
`load_balancer_member_down`, `application_gateway_5xx_high`,
`bastion_refusals_repeated`, `app_http_5xx` — to copy into a
[`ccp_monitor_alert_rule`](../resources/monitor_alert_rule.md). The templates
of a resource read the metrics of a resource connected with
[`ccp_monitor_diagnostic_setting`](../resources/monitor_diagnostic_setting.md).

## Example Usage

```hcl
data "ccp_monitor_alert_templates" "vm" {
  workspace_id  = var.monitor_workspace_id
  resource_type = "vm"
}

data "ccp_monitor_alert_templates" "bastion" {
  workspace_id  = var.monitor_workspace_id
  resource_type = "bastion"
}
```

## Argument Reference

- `workspace_id` - (Required) UUID of the CCP Monitor workspace the catalog
  is read through.
- `resource_type` - (Optional) Keep only the templates of this kind: `vm`,
  `container`, `vm_scale_set`, `container_scale_set`, `database` (DBaaS
  instances connected to the workspace), `vpn_gateway`, `registry`,
  `load_balancer`, `application_gateway`, `bastion`, `ccks_cluster`
  (Kubernetes clusters connected with `ccp_monitor_k8s_collector`), `probe`
  (addresses watched with `ccp_monitor_probe`) or `application` (OTLP
  applications).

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
