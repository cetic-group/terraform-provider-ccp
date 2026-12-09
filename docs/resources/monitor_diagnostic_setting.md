---
page_title: "ccp_monitor_diagnostic_setting Resource - ccp"
subcategory: "Monitor"
description: |-
  Routes the platform metrics of a CCP resource to a CCP Monitor workspace.
---

# ccp_monitor_diagnostic_setting (Resource)

Connects a CCP resource — a VM, a VM scale set, a container, a container
scale set or a managed database instance — to a `ccp_monitor_workspace`. The
platform then collects the resource's platform metrics (resource usage, such
as CPU, memory and storage) **without any agent** and writes them into the
workspace, where they are queried like any other metric. Ingestion is billed
like any other ingestion into the workspace, within its daily cap.

The resource must be running, in the region of the workspace, and connected to
at most one workspace at a time. The workspace must be `active`.

Collection starts at the platform's next pass, within a minute: the resource
is created in the `activating` status and Terraform does not wait for the
first collection. `status` becomes `active` at the next refresh once metrics
have been written.

Disconnecting (destroy) stops the collection at the next pass; the data
already written stays in the workspace for its retention.

## Example Usage

```hcl
resource "ccp_monitor_workspace" "main" {
  name   = "observability"
  region = "RNN"
}

# A VM declared elsewhere in the configuration.
resource "ccp_monitor_diagnostic_setting" "app_vm" {
  workspace_id  = ccp_monitor_workspace.main.id
  resource_type = "vm"
  resource_id   = ccp_vm_instance.app.id
}

# A managed PostgreSQL database. Any database engine works the same way
# (ccp_db_mysql_instance, ccp_db_valkey_instance, ccp_db_ferretdb_instance).
resource "ccp_monitor_diagnostic_setting" "app_db" {
  workspace_id  = ccp_monitor_workspace.main.id
  resource_type = "database"
  resource_id   = ccp_db_pg_instance.app_db.id
}
```

## Argument Reference

- `workspace_id` - (Required, Forces new resource) UUID of the
  `ccp_monitor_workspace`, which must be `active`.
- `resource_type` - (Required, Forces new resource) One of `vm`,
  `vm_scale_set`, `container`, `container_scale_set`, `database`.
- `resource_id` - (Required, Forces new resource) UUID of the resource. For
  `database`, the `id` of a database instance of any engine: PostgreSQL,
  MariaDB, Valkey or FerretDB.

The platform refuses, with its message at apply time: a resource that does
not exist or that you cannot read, a resource in another region, a resource
that is not running, a resource already connected to a workspace, a workspace
that is not `active`, and a workspace that already has 200 connected
resources.

## Attributes Reference

In addition to all arguments above, the following attributes are exported:

- `id` - UUID of the connection.
- `status` - `activating` (until the first collection), `active` or `error`.
- `error_code` - Stable code of the collection failure: `read_failed`,
  `write_failed`, `daily_cap` (the workspace's daily cap is reached),
  `rate_limited` (the ingestion rate limit of the workspace is reached),
  `key_unavailable` or `not_found` (the resource no longer exists); otherwise
  null.
- `error_message` - Reason of the `error` status, otherwise null.
- `last_collected_at` - RFC 3339 time of the last collection, null before the
  first one.
- `created_at` - RFC 3339 time of the connection.

A connection removed outside Terraform, or whose workspace was deleted, is
removed from the state at the next refresh.

## Import

Connections can be imported using `<workspace_id>/<id>`:

```
terraform import ccp_monitor_diagnostic_setting.app_db <workspace_id>/<id>
```
