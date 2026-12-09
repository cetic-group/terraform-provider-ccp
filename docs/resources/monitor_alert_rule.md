---
page_title: "ccp_monitor_alert_rule Resource - ccp"
subcategory: "Monitor"
description: |-
  CCP Monitor alert rule — a threshold on a PromQL (metrics) or LogQL (logs) query, notifying action groups.
---

# ccp_monitor_alert_rule (Resource)

Manages a CCP Monitor **alert rule**: the expression
`(<query>) <operator> <threshold>` is evaluated by the ruler of the workspace
— Mimir for `metrics` (PromQL), Loki for `logs` (LogQL) — and, when it holds
for `for_seconds`, the action groups listed in `action_group_ids` are
notified (and again when it resolves).

Limits: 100 rules per workspace, 5 action groups per rule.

~> **Depends on a CCP Monitor workspace.** `workspace_id` is the UUID of an
existing workspace (console or CLI). The provider does not manage workspaces
yet. On a region whose monitoring stack does not support alerting yet, the
creation is refused (`503 monitor_alerting_unavailable`).

~> **The query is checked by the ruler, asynchronously.** After each create
or update the provider waits (up to 3 minutes) for `sync_status` to leave
`pending`. When the ruler refuses the rule (`sync_status = error`, e.g. a
syntax error), the apply fails with `sync_error`; the rule is kept on the
platform and in state — fix `query` and apply again (a rule refused at
creation is tainted, so that apply replaces it). Still `pending` after 3
minutes: a warning, the platform keeps reconciling.

## Example Usage

```hcl
resource "ccp_monitor_alert_rule" "vm_cpu" {
  workspace_id = var.monitor_workspace_id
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
```

### From a template

```hcl
data "ccp_monitor_alert_templates" "vm" {
  workspace_id  = var.monitor_workspace_id
  resource_type = "vm"
}

locals {
  vm_down = one([for t in data.ccp_monitor_alert_templates.vm.templates : t if t.id == "vm_down"])
}

resource "ccp_monitor_alert_rule" "vm_down" {
  workspace_id = var.monitor_workspace_id
  name         = "VM down"
  template     = local.vm_down.id
  signal       = local.vm_down.signal
  query        = local.vm_down.query
  operator     = local.vm_down.operator
  threshold    = local.vm_down.threshold
  for_seconds  = local.vm_down.for_seconds
  severity     = local.vm_down.severity

  action_group_ids = [ccp_monitor_action_group.oncall.id]
}
```

## Argument Reference

### Required

- `workspace_id` - (Required, ForceNew) UUID of the CCP Monitor workspace.
  Changing forces replacement.
- `name` - (Required) Name, unique within the workspace (1 to 100
  characters).
- `signal` - (Required, ForceNew) `metrics` (PromQL, Mimir) or `logs`
  (LogQL, Loki). Changing forces replacement.
- `query` - (Required) PromQL or LogQL query, at most 4096 characters. A
  heredoc (`<<-EOT … EOT`) is fine: the platform strips leading and trailing
  whitespace, and the provider treats values that only differ by it as equal
  (same for `name`). Right after `terraform import`, the state holds the
  stripped text: Terraform plans one in-place update of `query` (and `name`).
  Applying it sends a PATCH with the same text: the rule is unchanged, but the
  workspace `alerting_revision` is incremented and an identical
  synchronisation of the rules runs. Nothing is planned after it.
- `operator` - (Required) `>`, `>=`, `<`, `<=`, `==` or `!=`.
- `threshold` - (Required) Finite number the query is compared to.

### Optional

- `description` - (Optional) Free text, at most 1000 characters. Removing it
  from the configuration keeps the current value: set `""` to clear it.
- `for_seconds` - (Optional) How long the condition must hold before firing,
  `0..86400`. Defaults to `300`.
- `evaluation_interval_seconds` - (Optional) Evaluation interval,
  `60..3600`. Defaults to `60`.
- `severity` - (Optional) `critical`, `warning` or `info`. Defaults to
  `warning`.
- `labels` - (Optional) Map of at most 10 extra labels. Key
  `[a-zA-Z_][a-zA-Z0-9_]{0,63}`, never `ccp_*`, `__*`, `alertname` or
  `severity`; value at most 256 characters. Removing them from the
  configuration clears them.
- `enabled` - (Optional) `false` removes the rule from the ruler but keeps
  it. Defaults to `true`.
- `action_group_ids` - (Optional) Set of at most 5 action group ids of the
  **same workspace**. Removing them from the configuration clears them.
- `template` - (Optional) Template the rule comes from (e.g. `vm_cpu_high`,
  see [`ccp_monitor_alert_templates`](../data-sources/monitor_alert_templates.md)).
  Informative only. Removing it from the configuration keeps the current
  value.

## Attributes Reference

- `id` - UUID of the rule.
- `expression` - Rendered expression: `(<query>) <operator> <threshold>`.
- `sync_status` - Ruler synchronisation: `pending`, `synced` or `error`.
- `sync_error` - Ruler error when `sync_status = error`, or null.
- `synced_at` - Last synchronisation timestamp (RFC 3339), or null.
- `created_at` - Creation timestamp (RFC 3339).
- `updated_at` - Last update timestamp (RFC 3339).

## Import

Alert rules are imported with `<workspace_id>/<rule_id>`:

```
terraform import ccp_monitor_alert_rule.vm_cpu <workspace_id>/<rule_id>
```
