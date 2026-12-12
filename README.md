# CETIC Cloud Platform Terraform Provider

Terraform provider for CETIC Cloud — sovereign cloud by CETIC Group.

📖 **[Documentation on the Terraform Registry](https://registry.terraform.io/providers/cetic-group/ccp/latest/docs)** — the reference for every resource and data source, rendered from `docs/` at each release.

> **Declaring the provider.**
>
> The provider is published on the Terraform Registry as
> `cetic-group/ccp`. Resource type names use the
> fixed prefix `ccp_` (e.g. `ccp_vpc`, `ccp_vm_instance`).
>
> ```hcl
> terraform {
>   required_providers {
>     ccp = {
>       source  = "cetic-group/ccp"
>       version = "~> 7.0"
>     }
>   }
> }
>
> provider "ccp" {}
>
> resource "ccp_vpc" "main" {
>   name   = "production"
>   region = "RNN"
> }
> ```

> **Status — v4.0.0 (breaking: Registry address renamed)**
>
> v4.0.0 renames the provider on the Terraform Registry from
> `cetic-group/cetic-cloud-platform` to **`cetic-group/ccp`** and sets the
> provider TypeName (default local name) back to `ccp`, matching the `ccp_`
> resource prefix. **Migration:** update `source = "cetic-group/ccp"` in your
> `required_providers`, rename the local block to `ccp = { ... }`, run
> `terraform init -upgrade`. The old `cetic-group/cetic-cloud-platform`
> address is no longer published. Resource type names are unchanged
> (`ccp_*`), so no resource blocks need editing beyond dropping any now-
> redundant `provider = cetic-cloud-platform` lines.
>
> **41+ resources + 45 data sources** implemented. v0.24.0 adds 28 new
> singular-lookup data sources covering VPCs, VNets, VNet peerings, VM and
> container instances/scale sets/snapshots, custom templates, load balancers,
> public IPs, block volumes, object buckets, object storage keys, K8s node
> pools, the four DB engines (PostgreSQL / MySQL / Valkey / FerretDB),
> service accounts, SSH keys, API keys, VNet firewall rules
> and IP reservations, and registry users + ACLs. Highlights : containers
> (instance + scale set + snapshot), virtual machines (instance + scale
> set + snapshot), managed Kubernetes clusters + node pools, **managed
> databases — PostgreSQL / MySQL-compatible / Redis-compatible (Valkey) /
> MongoDB-compatible (FerretDB v2)**, CETIC Container Registry (CCR) +
> users + ACLs, **IAM Roles + role assignments + service accounts (v0.12.0)**
> with helper `ccp_iam_policy_document` data source for AWS-style HCL→JSON,
> **Secret Manager — `ccp_secret` resource + data source (v0.13.0)**
> with encrypted key/value storage, server-side rotation, and CCKS sync via
> the `CCPSecret` CRD, **Application Gateway L7 — `ccp_application_gateway`,
> `ccp_appgw_listener`, `ccp_appgw_target_group`, `ccp_appgw_target_group_member`,
> `ccp_appgw_route` + datasource (new in v0.14.0)** with TLS via Let's Encrypt,
> SNI multi-host, per-route rate limit / IP allow-deny / CORS / basic auth /
> WAF presets, public IPs, VPCs / VNets / firewall /
> private IP reservations / VPC peering, load balancers, block volumes,
> object storage buckets + S3 keys, SSH/API keys, organizations + members,
> custom templates (snapshot a running instance into a reusable template),
> support tickets, quota requests. Catalog data sources avoid hardcoding
> identifiers. Full roadmap in [`NOTES.md`](./NOTES.md).

---

## Quick start

### 1. Get an API key

In the CETIC Cloud console, go to **Security → API keys** and create one with
`write` scope. Tokens look like `ccp_live_xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx`
and are shown **only once** at creation.

### 2. Configure the environment

```bash
export CCP_API_KEY="ccp_live_..."
```

### 3. Declare the provider

```hcl
terraform {
  required_providers {
    ccp = {
      source  = "cetic-group/ccp"
      version = "~> 7.0"
    }
  }
}

provider "ccp" {}
```

> The snippet above matches the Terraform Registry's "Use Provider"
> suggestion. Because the local name `ccp` matches the `ccp_` resource
> prefix, you don't need `provider = ...` on each block. Resource type
> names use the fixed prefix `ccp_*` regardless of the local alias chosen
> in `required_providers`.

A full working example (SSH key, VPC, two VNets, region listing) lives in
[`examples/basic/main.tf`](./examples/basic/main.tf).

---

## Resources

| Category | Name | Notes |
|---|---|---|
| Identity | `ccp_ssh_key` | Scope `user` (default) / `org` / `tenant`. No update — all changes force replacement. |
| Identity | `ccp_api_key` | API token mgmt. |
| Identity | `ccp_organization` / `ccp_org_member` | Multi-tenant orgs + member roles. |
| Network | `ccp_vpc` | Async create/delete, polls until `active`. |
| Network | `ccp_vnet` | Nested under VPC. PATCH supports `name`, `snat`. |
| Network | `ccp_vnet_firewall_rule` | Per-VNet rules. |
| Network | `ccp_vnet_ip_reservation` / `ccp_vnet_peering` | IP reservations + peering intra/inter-VPC. |
| Network | `ccp_public_ip` | Public IPs. |
| Network | `ccp_load_balancer` | Highly available with floating VIP, automatic failover. |
| Network | `ccp_dns_zone` / `ccp_dns_record` | Private DNS — a zone answered only inside your own private network, and the records in it. Machines of the network receive its name server automatically, **at their creation**. |
| Network | `ccp_application_gateway` / `ccp_appgw_listener` / `ccp_appgw_target_group` / `ccp_appgw_target_group_member` / `ccp_appgw_route` | L7 reverse proxy with TLS, SNI, rate limit, IP allow/deny, CORS, basic auth, WAF presets. |
| Compute | `ccp_container_instance` / `ccp_container_scale_set` / `ccp_container_snapshot` | Linux containers — fast boot, low overhead. |
| Compute | `ccp_vm_instance` / `ccp_vm_scale_set` / `ccp_vm_snapshot` | Full virtual machines — kernel isolation. |
| Compute | `ccp_k8s_cluster` / `ccp_k8s_node_pool` | Managed Kubernetes clusters with auto-scaling node pools. |
| Compute | `ccp_custom_template` | Snapshot a running container/VM into a reusable template scoped to your organization. |
| Storage | `ccp_block_volume` | Resizable block storage. `size_gb` can grow; attach/detach via `attached_to_*`. |
| Storage | `ccp_object_bucket` / `ccp_object_storage_key` | S3-compatible object storage buckets + scoped access keys. |
| Database | `ccp_db_pg_instance` / `ccp_db_mysql_instance` / `ccp_db_valkey_instance` / `ccp_db_ferretdb_instance` | Managed PostgreSQL / MySQL-compatible / Redis-compatible (Valkey) / MongoDB-compatible (FerretDB v2). |
| Registry | `ccp_registry` / `ccp_registry_user` / `ccp_registry_acl` / `ccp_registry_cleanup_schedule` | Per-tenant CETIC Container Registry (Distribution + cesanta JWT). `admin_password` and user `password` returned once at create. Scheduled image cleanup (up to 4 per registry) through the recycle bin. |
| Secrets | `ccp_secret` | Encrypted key/value store, projected as native Kubernetes Secrets via the `CCPSecret` CRD. `data` is Sensitive — kept in state. |
| Scheduler | `ccp_schedule` | Weekly start/stop planner — powers a VM / container / scale set / K8s node pool / database instance off during declared windows to save on compute. Stops, never destroys. |
| Monitor | `ccp_monitor_workspace` / `ccp_monitor_diagnostic_setting` | CCP Monitor observability workspace (metrics, logs, traces of one region, optional daily cap on ingestion), and agentless collection of the platform metrics of a VM, scale set, container, database instance, VPN gateway, registry, load balancer, application gateway or bastion into it. |
| Monitor | `ccp_monitor_k8s_collector` | Managed Kubernetes cluster connected to a CCP Monitor workspace: metrics, logs and traces sent by a collector the platform installs in the cluster. |
| Monitor | `ccp_monitor_ingestion_key` | Key of a CCP Monitor workspace, to send (`ingest`) or read (`read`) metrics, logs and traces. `token` returned once, kept in state; rotated in place with `rotation_trigger`. |
| Monitor | `ccp_monitor_probe` | Address watched by a CCP Monitor workspace — web site or TCP port, tested from the Internet or, with `scope = "private"`, from the inside of a VPC. |
| Email | `ccp_email_domain` / `ccp_email_account` / `ccp_email_alias` | Hosted mail — domain, mailboxes and aliases. A domain is created **on hold** until its ownership record is published; `password` is write only. |
| Monitor | `ccp_monitor_action_group` / `ccp_monitor_alert_rule` | CCP Monitor alerting — PromQL / LogQL threshold rules notifying action groups (CCP e-mail to any address, signed webhook, Slack, Teams). Receiver URLs are write-only; `signing_secret` returned once at create. Needs an existing workspace (`workspace_id`). |
| Support | `ccp_support_ticket` / `ccp_quota_request` | Ticketing + quota self-service. |

## Data sources

| Name | Notes |
|---|---|
| `ccp_regions` | Active regions (RNN/PAR/ABJ). |
| `ccp_organizations` | Orgs accessible to the current API key's tenant. |
| `ccp_container_templates` | Container template catalog (resolve `key` for `ccp_container_instance.template`). |
| `ccp_vm_templates` | Virtual machine template catalog (resolve `key` for `ccp_vm_instance.template`). |
| `ccp_k8s_templates` | Kubernetes node OS template catalog. |
| `ccp_k8s_cluster` | Look up an existing CCKS cluster by `id` or `(name, region)`. Exposes the control-plane `plan`, HA proxy fields and the available patch / running upgrade. |
| `ccp_db_plans` | Database plan catalog, filterable by `engine`. |
| `ccp_db_engine_versions` | Active database engine versions, filterable by `engine`. |
| `ccp_db_pg_credentials` | Admin credentials of a PostgreSQL instance (sensitive). |
| `ccp_db_mysql_credentials` | Admin credentials of a MySQL-compatible instance (sensitive). |
| `ccp_db_ferretdb_credentials` | Admin credentials of a FerretDB v2 instance (sensitive). |
| `ccp_db_valkey_credentials` | Admin password of a Valkey (Redis-compatible) instance (sensitive). |
| `ccp_registry` | Look up a CETIC Container Registry by `id` or by `(name, region)`. |
| `ccp_secret` | Look up secret metadata by `id` or `name`. Never returns plaintext `data`. |
| `ccp_monitor_alert_templates` | Ready-made CCP Monitor alert rule templates, filterable by `resource_type`. |
| `ccp_schedule` | Look up a start/stop schedule by `id` or `name` — target, windows, computed power state and fee. |
| `ccp_application_gateway` | Look up an Application Gateway by `id` or `(name, region)` with embedded listeners / target groups / routes. |
| `ccp_dns_zone` / `ccp_dns_records` | Look up a private DNS zone by `id` or `name` — including the name server address to use **per subnet** — and list the records of a zone. |
| `ccp_email_domain` / `ccp_email_domains` | Look up a mail domain by `id` or `name` — including the DNS records to publish and the state observed in your zone — or list them all. |
| `ccp_email_accounts` / `ccp_email_aliases` | Mailboxes and aliases of the organisation, optionally restricted to one domain. Passwords never appear. |

## Multi-organization

Each CETIC Cloud API key is **bound to a single organization**
(`api_keys.org_id` in the API). The provider does **not** offer an
`organization` argument — to target a different org, use a different API
key via Terraform's provider aliases:

```hcl
provider "ccp" {
  # default — reads CCP_API_KEY (org "prod")
}

provider "ccp" {
  alias    = "staging"
  api_key  = var.ccp_staging_key   # org "staging"
}

resource "ccp_vpc" "prod" {
  provider = ccp
  name     = "prod"
  region   = "RNN"
}

resource "ccp_vpc" "staging" {
  provider = ccp.staging
  name     = "staging"
  region   = "RNN"
}
```

To discover which orgs your account can access (useful for picking the
right API key), use the data source:

```hcl
data "ccp_organizations" "all" {}

output "accessible_orgs" {
  value = [for o in data.ccp_organizations.all.organizations : {
    id         = o.id
    name       = o.name
    is_default = o.is_default
  }]
}
```

---

## Provider configuration

| Argument   | Env var       | Default                       | Description                    |
|------------|---------------|-------------------------------|--------------------------------|
| `api_key`  | `CCP_API_KEY`  | _(required)_                          | API key, format `ccp_live_*`.        |
| `endpoint` | `CCP_API_URL`  | `https://api.cloud.cetic-group.com`   | API base URL.                        |

```hcl
provider "ccp" {
  # api_key = "ccp_live_..."   # prefer the env var CCP_API_KEY
}
```

---

## Local development

The provider is built with Go 1.22+ and the Terraform Plugin Framework.

```bash
# Build the binary in the current directory
make build

# Build + install into the local Terraform plugin cache so a sibling
# terraform init can pick it up:
#   ~/.terraform.d/plugins/registry.terraform.io/cetic-group/ccp/0.3.0/<os>_<arch>/
make install

# Other helpers
make fmt    # gofmt -w .
make vet    # go vet ./...
make tidy   # go mod tidy
make clean  # remove the local binary + the installed plugin
```

After `make install`, in any example directory:

```bash
cd examples/basic
terraform init
terraform plan
```

Terraform will discover the locally installed build and skip the registry.

---

## License

MIT.
