---
page_title: "ccp_monitor_ingestion_key Resource - ccp"
subcategory: "Monitor"
description: |-
  A key of a CCP Monitor workspace, to send data to it or to read it.
---

# ccp_monitor_ingestion_key (Resource)

A key of a `ccp_monitor_workspace`, limited to the signals you choose:

- an **ingestion** key (`kind = "ingest"`, default) sends metrics, logs and
  traces to the workspace;
- a **read** key (`kind = "read"`) reads them, from your own Grafana for
  example.

~> **The token is stored in the Terraform state, in plain text.** Anyone who
can read the state can use the key. Keep the state in a private, encrypted
backend, and mark as `sensitive` the outputs that hold the token.

A workspace holds at most 20 active keys of each kind. Destroying this
resource revokes the key: it stops working within 30 seconds, and stays listed
as revoked in the console for at most 30 days.

## Example Usage

```hcl
resource "ccp_monitor_workspace" "main" {
  name   = "observability"
  region = "RNN"
}

resource "ccp_monitor_ingestion_key" "app" {
  workspace_id = ccp_monitor_workspace.main.id
  name         = "app"
  signals      = ["metrics", "logs", "traces"]
}

output "app_token" {
  value     = ccp_monitor_ingestion_key.app.token
  sensitive = true
}
```

### Read key

```hcl
resource "ccp_monitor_ingestion_key" "grafana" {
  workspace_id = ccp_monitor_workspace.main.id
  name         = "grafana"
  kind         = "read"
  signals      = ["metrics", "logs"]
}
```

## Argument Reference

- `workspace_id` - (Required, Forces new resource) UUID of the
  `ccp_monitor_workspace`, which must be `active`.
- `name` - (Required, Forces new resource) Name (1 to 100 characters). Several
  keys may have the same name.
- `signals` - (Required, Forces new resource) Signals the key gives access to:
  at least one of `metrics`, `logs` and `traces`.
- `kind` - (Optional, Forces new resource) `ingest` (default) or `read`.
- `rotation_trigger` - (Optional) Any value: setting it or changing it
  [rotates](#rotation) the key in place. Removing it does nothing.

Besides the rights on the keys themselves (`monitor:ListIngestionKeys`,
`monitor:CreateIngestionKey`, `monitor:RotateIngestionKey`,
`monitor:RevokeIngestionKey`), creating or rotating a `read` key requires the
right to read each of its signals (`monitor:GetMetrics`, `monitor:GetLogs`,
`monitor:GetTraces`).

## Attributes Reference

In addition to all arguments above, the following attributes are exported:

- `id` - UUID of the key. Unchanged by a rotation.
- `token` - (Sensitive) The key itself, to send as
  `Authorization: Bearer <token>`. Null after an import, or after a rotation
  made outside Terraform.
- `prefix` - First 16 characters of the token, as shown in the console.
- `created_at` - RFC 3339 creation time.
- `rotated_at` - RFC 3339 time of the last rotation, otherwise null.

## Rotation

Two ways to issue a new token:

**In place**, with `rotation_trigger`. The key keeps its `id` and its name, and
if the platform refuses the rotation, the former token keeps working. Otherwise
it stops working within 30 seconds: data sent with it is then refused until your
applications have the new one.

Removing `rotation_trigger` does not rotate. Setting it again later, even to its
former value, does: Terraform no longer remembers that value.

```hcl
resource "time_rotating" "key" {
  rotation_days = 90
}

resource "ccp_monitor_ingestion_key" "app" {
  workspace_id     = ccp_monitor_workspace.main.id
  name             = "app"
  signals          = ["metrics", "logs", "traces"]
  rotation_trigger = time_rotating.key.id
}
```

**Without interruption**, by replacing the key with `create_before_destroy`:
the new key is created, Terraform updates the resources that use it, then the
former one is revoked. This needs a free slot among the 20 active keys.

```hcl
# Change the input to renew the key.
resource "terraform_data" "key_version" {
  input = "1"
}

resource "ccp_monitor_ingestion_key" "app" {
  workspace_id = ccp_monitor_workspace.main.id
  name         = "app"
  signals      = ["metrics", "logs", "traces"]

  lifecycle {
    create_before_destroy = true
    replace_triggered_by  = [terraform_data.key_version]
  }
}
```

Once the former key is revoked, an application that has not reloaded its token
is refused: make sure that the resources that use it are updated by the same
apply.

## Changes made outside Terraform

- A key revoked or deleted outside Terraform is created again at the next
  apply.
- A key rotated outside Terraform keeps working, with a token Terraform cannot
  read: `token` becomes null, with a warning. Change `rotation_trigger` to
  issue another one.

## Import

Keys can be imported using `<workspace_id>/<id>`:

```
terraform import ccp_monitor_ingestion_key.app <workspace_id>/<id>
```

`token` is null after an import: the platform never returns it again. If the
configuration sets `rotation_trigger`, the next apply **rotates the key**;
leave it out to keep the current token.

The keys managed by CCP (connected resources, log agent, Kubernetes
collectors, console explorer, managed Grafana) cannot be imported, nor can
revoked ones.
