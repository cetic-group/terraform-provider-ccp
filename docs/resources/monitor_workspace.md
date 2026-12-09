---
page_title: "ccp_monitor_workspace Resource - ccp"
subcategory: "Monitor"
description: |-
  CCP Monitor workspace: stores the metrics, logs and traces of one region.
---

# ccp_monitor_workspace (Resource)

A CCP Monitor workspace stores the metrics, logs and traces of one region.
CCP resources are connected to it with `ccp_monitor_diagnostic_setting`: the
platform then collects their platform metrics without any agent.

Creation waits until the workspace is `active` (a few minutes). Deletion is
asynchronous: the platform stops ingestion at once, then purges the data over
several hours. Terraform does not wait for the purge, and the name stays
taken until it ends.

## Example Usage

```hcl
resource "ccp_monitor_workspace" "main" {
  name                   = "observability"
  region                 = "RNN"
  description            = "Production metrics"
  metrics_retention_days = 90

  # At most 20 € of ingestion per day, e-mail alert at 80 %.
  daily_cap_cents     = 2000
  daily_cap_alert_pct = 80
}
```

## Argument Reference

- `name` - (Required) Name, unique within the organisation: 1 to 100
  characters. Leading and trailing spaces are removed by the platform.
- `region` - (Required, Forces new resource) Region of the workspace, e.g.
  `RNN`. Only the case may change without replacement. The creation fails if
  CCP Monitor is not yet available in the region.
- `description` - (Optional) Free description, 1000 characters at most.
  Removing it clears it.
- `metrics_retention_days` - (Optional) Retention of the metrics, in days
  (1 to 400). Unset: 30 days at creation, then the current value.
- `logs_retention_days` - (Optional) Retention of the logs, in days (1 to 400).
  Same default.
- `traces_retention_days` - (Optional) Retention of the traces, in days
  (1 to 400). Same default.
- `daily_cap_cents` - (Optional) Daily cap on the ingestion spend, in euro
  cents (100 to 10000000, i.e. 1 € to 100 000 €). Once reached, ingestion is
  refused until midnight UTC. Unset: no cap; removing it from the
  configuration removes the cap.
- `daily_cap_alert_pct` - (Optional) Threshold of the e-mail alert, in percent
  of `daily_cap_cents` (1 to 100). Defaults to `80`, like the platform. Only
  meaningful with a cap. It cannot be removed with Terraform: the workspace
  always has a threshold, and deleting the argument from the configuration
  sets it back to `80` (not to "no alert").
- `timeouts` - (Optional) Waiting times of the provider:
  - `create` - Go duration (e.g. `15m`). Provisioning until `active`. Default
    `10m`.

A retention is changed in place on an `active` workspace only. Lowering it
purges the older data at the next pass.

## Attributes Reference

In addition to all arguments above, the following attributes are exported:

- `id` - UUID of the workspace.
- `status` - `creating`, `provisioning`, `active` or `error`. A workspace in
  error is reported by `terraform apply` with the platform's reason.
- `error_message` - Reason of the `error` status, otherwise null.
- `daily_cap_reached` - `true` while ingestion is refused because the daily cap
  is reached (until midnight UTC).
- `daily_cap_reached_on` - Date (`YYYY-MM-DD`, UTC) the daily cap was last
  reached, otherwise null.
- `created_at` - RFC 3339 creation timestamp.
- `updated_at` - RFC 3339 timestamp of the most recent update.

A workspace being deleted (from the console, for instance) is removed from the
state at the next refresh.

## Import

Workspaces can be imported using their id:

```
terraform import ccp_monitor_workspace.main <workspace_id>
```
