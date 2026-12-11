---
page_title: "ccp_monitor_probe Resource - ccp"
subcategory: "Monitor"
description: |-
  An address whose availability is watched by a CCP Monitor workspace.
---

# ccp_monitor_probe (Resource)

Watches the availability of an address — a web site or a TCP port — from a
`ccp_monitor_workspace`, every minute or every 5 minutes:

- a **public** address (default) is tested from the Internet;
- a **private** address (`scope = "private"`) is tested from the inside of one
  of your VPCs, without being exposed. The platform creates a **tester** in
  the VPC for its first private address, within a few minutes, and removes it
  with the last one. Private addresses are billed per VPC: see the CCP Monitor
  pricing.

A workspace watches at most 20 addresses, public and private, and a VPC at
most 60 private ones.

## Example Usage

```hcl
resource "ccp_monitor_workspace" "main" {
  name   = "observability"
  region = "RNN"
}

# Public web site
resource "ccp_monitor_probe" "site" {
  workspace_id = ccp_monitor_workspace.main.id
  name         = "site"
  target       = "https://www.example.com"
}

# Private database port, tested from its VPC
resource "ccp_monitor_probe" "database" {
  workspace_id     = ccp_monitor_workspace.main.id
  name             = "database"
  kind             = "tcp"
  target           = "10.0.1.12:5432"
  interval_seconds = 300

  scope  = "private"
  vpc_id = ccp_vpc.prod.id

  # The VNet of the address must exist first.
  depends_on = [ccp_vnet.data]
}
```

A private web site can also be designated by a name of the VPC's private DNS
(`http://intranet.corp.lan`), which must then be active: add the
`ccp_dns_zone` to `depends_on`.

## Argument Reference

- `workspace_id` - (Required, Forces new resource) UUID of the
  `ccp_monitor_workspace`, which must be `active`.
- `name` - (Required) Name, unique within the workspace (1 to 100
  characters).
- `target` - (Required) Address: `https://…` or `http://…` when `kind` is
  `http`, `host:port` when it is `tcp`. Changing it clears the last result.
  IPv6 addresses are not supported.
- `kind` - (Optional, Forces new resource) `http` (default) or `tcp`.
- `interval_seconds` - (Optional) Seconds between two tests: `60` (default) or
  `300`.
- `enabled` - (Optional) `false` pauses the tests. Defaults to `true`. A
  paused private address is still billed.
- `scope` - (Optional, Forces new resource) `public` (default) or `private`.
- `vpc_id` - (Optional, Forces new resource) UUID of the `ccp_vpc` the address
  is tested from, in the region of the workspace. Required when `scope` is
  `private`, forbidden otherwise. The API key needs the right to read the VPC.

The platform refuses, with its message at apply time: a VPC that does not
exist or is in another region, a VPC without a VNet, an IP address outside the
VPC's VNets, a name while the VPC has no active private DNS, and addresses
beyond the limits above. A tester covers 20 VNets of a VPC. Also:

- as it is billed, a private address is refused (402) without a payment
  method once the trial is over, or when it would exceed your remaining trial
  credit;
- it is refused (409) while the resources of the account are stopped;
- an organization adds, or changes the `target` of, at most 60 addresses per
  hour, all workspaces together (429).

As names are unique, do not use `create_before_destroy` without changing
`name`.

## Attributes Reference

In addition to all arguments above, the following attributes are exported:

- `id` - UUID of the watched address.
- `normalized_target` - Address as stored by the platform (lowercase host,
  default port removed…).
- `tester_status` - Private address: status of the VPC's tester (`creating`,
  `active`, `stopped`, `error` or `deleting`), otherwise null.
- `tester_ips` - Private address: IP addresses of the VPC's tester. **Allow
  them in your firewall**, or the address stays down. Empty for a public
  address.
- `created_at` - RFC 3339 creation time.

Terraform does not wait for the tester: right after the first apply
`tester_status` is `creating` and `tester_ips` is empty. They are filled at a
later refresh (`terraform apply -refresh-only`).

As a consequence, `for_each = toset(ccp_monitor_probe.database.tester_ips)`
cannot work in the apply that creates or replaces this address: the list is
not known yet, and the plan fails with `Invalid for_each argument`. Create the
address first, wait for `tester_ips`, then add the firewall rules.

Destroying a VPC right after its last private address waits for the platform
to remove the tester, which takes a few minutes (20 at most before the error).

The result of the tests is not exported: read it in the console, or alert on
it with a `ccp_monitor_alert_rule`.

## Import

Watched addresses can be imported using `<workspace_id>/<id>`:

```
terraform import ccp_monitor_probe.site <workspace_id>/<id>
```

After an import, `target` holds the address as stored by the platform
(`https://www.example.com/`). A configuration written differently
(`https://www.example.com`) plans one in-place update, without effect on the
tests; nothing is planned afterwards.
