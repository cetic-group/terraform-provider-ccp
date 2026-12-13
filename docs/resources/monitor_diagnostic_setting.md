---
page_title: "ccp_monitor_diagnostic_setting Resource - ccp"
subcategory: "Monitor"
description: |-
  Routes the platform metrics of a CCP resource to a CCP Monitor workspace.
---

# ccp_monitor_diagnostic_setting (Resource)

Connects a CCP resource — a VM, a VM scale set, a container, a container
scale set, a managed database instance, a VPN gateway, a registry, a load
balancer, an application gateway or a bastion — to a `ccp_monitor_workspace`.
The platform then collects the resource's platform metrics **without any
agent** and writes them into the workspace, where they are queried like any
other metric. Ingestion is billed like any other ingestion into the
workspace, within its daily cap.

What is collected depends on the kind of resource:

| `resource_type` | Metrics | Logs, without an agent |
|---|---|---|
| `vm`, `container`, `vm_scale_set`, `container_scale_set` | state, CPU, memory, disk, network (per instance for a scale set) | no |
| `database` | state, role, CPU, memory, restarts, per node | no |
| `vpn_gateway` | per peer: connected or not, last exchange, bytes received and sent | peer events (connection, disconnection, added, removed, key rotated) |
| `registry` | storage used and quota, push and pull per repository, authentication failures, errors, cleanups | the registry's log (push, pull, deletions, access failures, cleanups) |
| `load_balancer`, `application_gateway` | connections, bytes, errors, member health; requests, 1xx to 5xx codes, backend response time, policy denials | no |
| `bastion` | sessions in progress, opened, longest session, denied attempts per reason | the bastion's audit log |

Agent-based logs of machines are not managed by this resource; the platform
only offers them for `vm`, `vm_scale_set`, `container` and
`container_scale_set`.

The resource must be in the region of the workspace and connected to at most
one workspace at a time. The workspace must be `active`. A VM or a container
may be stopped; a resource being created or in error cannot be connected yet,
and a VPN gateway, a registry, an application gateway or a bastion must be
`active` (a load balancer `active` or `updating`).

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

# Network and platform services connect the same way.
resource "ccp_monitor_diagnostic_setting" "bastion" {
  workspace_id  = ccp_monitor_workspace.main.id
  resource_type = "bastion"
  resource_id   = ccp_bastion.admin.id
}

resource "ccp_monitor_diagnostic_setting" "registry" {
  workspace_id  = ccp_monitor_workspace.main.id
  resource_type = "registry"
  resource_id   = ccp_registry.images.id
}
```

## Argument Reference

- `workspace_id` - (Required, Forces new resource) UUID of the
  `ccp_monitor_workspace`, which must be `active`.
- `resource_type` - (Required, Forces new resource) One of `vm`,
  `vm_scale_set`, `container`, `container_scale_set`, `database`,
  `vpn_gateway`, `registry`, `load_balancer`, `application_gateway`,
  `bastion`. Any other value is refused at plan time.
- `resource_id` - (Required, Forces new resource) UUID of the resource. For
  `database`, the `id` of a database instance of any engine: PostgreSQL,
  MariaDB, Valkey or FerretDB. For the other types, the `id` of the
  `ccp_vm_instance`, `ccp_vm_scale_set`, `ccp_container_instance`,
  `ccp_container_scale_set`, `ccp_vpn_gateway`, `ccp_registry`,
  `ccp_load_balancer`, `ccp_application_gateway` or `ccp_bastion`.

The platform refuses, with its message at apply time: a resource that does
not exist or that you cannot read (for the services, the same right as their
detail pages: `vpn:ListPeers`, `registry:ListActivity`,
`lb:GetLoadBalancer`, `appgw:GetGateway`, `bastion:ListSessions`), a resource in another region, a resource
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
  `key_unavailable`, `not_found` (no metrics found for the resource, which
  may be in error or being created) or `audit_rejected` (bastion: audit log
  events refused by the workspace, the following ones are still exported);
  otherwise null.
- `error_message` - Reason of the `error` status, otherwise null.
- `last_collected_at` - RFC 3339 time of the last collection, null before the
  first one.
- `created_at` - RFC 3339 time of the connection.

A connection removed outside Terraform, whose resource was deleted (the
platform then disconnects it), or whose workspace was deleted, is removed
from the state at the next refresh. While its resource is being deleted, the
connection still exists and stays in the state: the refresh reads the
resource itself, since the platform no longer lists it among the candidates.
For a `database`, each engine is tried until one answers (a refusal, 403, on
one engine moves on to the next). A connection removed outside Terraform
while its resource is being deleted stays in the state until the resource is
gone. A `bastion` connection is deleted by the platform as soon as the
bastion is being deleted, and leaves the state at the next refresh.

## Import

Connections can be imported using `<workspace_id>/<id>`:

```
terraform import ccp_monitor_diagnostic_setting.app_db <workspace_id>/<id>
```
