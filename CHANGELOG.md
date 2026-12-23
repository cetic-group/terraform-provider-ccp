# Changelog

All notable changes to the CETIC Cloud Platform Terraform provider are
documented in this file. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
the project follows [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## v7.12.0 (2026-12-23)

### Added

- `ccp_appgw_listener`: new read-only `cache_enabled` attribute, the HTTP
  cache state of the domain as the API reports it (`true`, `false`, or `null`
  for a historical domain with no explicit choice). Terraform does not write
  it yet: configure the domain cache in the console.

- `ccp_appgw_target_group`: new `hc_enabled` argument (default `true`). Set
  `false` to leave the members of a pool unmonitored. The provider checks that
  the API confirms the new value, and an API that omits the field keeps the
  historical enabled health check. When the API does not confirm the value
  at creation, the apply fails and the group is kept in the state as tainted,
  so the next apply replaces it. A `bucket` target group has no health
  check: the argument is rejected there and the provider records `false`.

### Documentation

- `ccp_appgw_listener`: changing `appgw_id`, `hostname`, `acme_challenge`,
  `acme_dns_provider` or `acme_dns_credentials` still replaces the listener.
  The docs now say so up front, describe the staged validation change of the
  API that this provider does not use yet, with its conditions, and explain what to check on an
  imported listener before changing its ACME settings. A plan test keeps
  these replacements in place until the provider supports the staged change.

## v7.11.1 (2026-12-14)

### Fixed

- `ccp_monitor_diagnostic_setting`: a connection whose resource is being
  deleted left the state at the next refresh, while it still existed: the
  platform no longer lists that resource among the candidates. The refresh
  now reads the resource itself and keeps the connection until the resource
  is gone. For a `database`, it tries each engine until one answers; a
  resource that is gone, or that the caller may not read, still leaves the
  state, and any other error is reported. A `bastion` connection still leaves
  the state at once: the platform deletes it as soon as the bastion is being
  deleted.

## v7.11.0 (2026-12-13)

### Added

- New resource `ccp_monitor_ingestion_key`: a key of a CCP Monitor workspace
  (cetic-cloud-platform#2223), to send data (`kind = "ingest"`) or to read it
  (`kind = "read"`), for the chosen `signals`. `token` is sensitive and kept
  in the state. Changing `rotation_trigger` rotates the key in place; every
  other change replaces it. Import with `<workspace_id>/<id>`.
- `examples/monitor-ingestion-key`: a key to send data, rotated every 90 days.
- `ccp_monitor_diagnostic_setting`: `resource_type` accepts the network and
  platform services that CCP Monitor collects since platform v4.48.0
  (cetic-cloud-platform#2307 to #2310): `vpn_gateway`, `registry`,
  `load_balancer`, `application_gateway` and `bastion`, without any agent.
  `error_code` documents `audit_rejected` (bastion audit log refused by the
  workspace). Any other type is still refused at plan time.
- `ccp_monitor_alert_templates`: the `resource_type` filter accepts the
  templates of the new sources (`vpn_gateway`, `registry`, `load_balancer`,
  `application_gateway`, `bastion`; 59 templates in platform v4.48.0).
- `examples/monitor`: a bastion connected to the workspace.

### Fixed

- `ccp_monitor_alert_templates`: the `resource_type` filter refused
  `ccks_cluster` and `probe`, two kinds of the platform's catalog.
- `ccp_monitor_diagnostic_setting`: `error_code = "not_found"` was documented
  as "the resource no longer exists"; it means that no metrics were found for
  the resource (in error or being created). A deleted resource is
  disconnected by the platform and leaves the state at the next refresh.

## v7.10.1 (2026-12-11)

### Fixed

- `ccp_monitor_probe`: changing an address (a mere rename) no longer makes
  `tester_ips` and `tester_status` unknown in the plan, which broke a
  `for_each` on them and recreated the firewall rules built on them.
  `normalized_target` is unknown only when `target` changes, and an address
  changed outside Terraform since the last refresh is no longer hidden by the
  update of another field.
- `ccp_monitor_probe`: a platform that does not return `scope` (rollback) no
  longer plans the replacement of a private address.
- `ccp_vpc`: destroying a VPC right after its last private address now waits
  up to 20 minutes for the platform to remove the tester, instead of 2.

## v7.10.0 (2026-12-11)

### Added

- New resource `ccp_monitor_k8s_collector`: connects a managed Kubernetes
  cluster to a CCP Monitor workspace (cetic-cloud-platform#2229). The platform
  installs a collector in the cluster that sends the chosen `signals`
  (`metrics`, `logs`, `traces`); `workspace_id` and `signals` change in place.
  A cluster already connected is refused instead of being moved silently:
  import it with the UUID of the cluster.

## v7.9.1 (2026-12-11)

The `v7.9.0` tag was never published; its content is released here.

### Added

- New resource `ccp_monitor_probe`: an address watched by a CCP Monitor
  workspace (cetic-cloud-platform#2224), web site (`kind = "http"`) or TCP
  port, every 60 or 300 seconds. `scope = "private"` with `vpc_id`
  (cetic-cloud-platform#2291) tests it from the inside of a VPC;
  `tester_status` and `tester_ips` then describe the VPC's tester, whose
  addresses must be allowed in your firewall. `kind`, `scope` and `vpc_id`
  force replacement. Import with `<workspace_id>/<id>`. Private addresses need
  the platform API of #2291.
- `examples/monitor-probes`: a public and a private address.
- `ccp_monitor_action_group`, `ccp_monitor_alert_rule` and the
  `ccp_monitor_alert_templates` data source: CCP Monitor alerting
  (cetic-cloud-platform#2227). Rules are PromQL or LogQL thresholds evaluated
  by the workspace's ruler; after each write the provider waits for the ruler
  and fails when it refuses the query. Action groups notify CCP e-mail
  (any address, except a disabled member of the organization), signed webhooks, Slack and Teams; receiver URLs are
  write-only and `signing_secret` is returned once, at creation. Both take the
  `workspace_id` of an existing CCP Monitor workspace. Needs the platform API
  of #2227.
- New resource `ccp_monitor_workspace`: a CCP Monitor workspace
  (cetic-cloud-platform#2226): `name`, `region` (forces replacement),
  `description`, the three retentions (1 to 400 days, platform default 30),
  `daily_cap_cents` and `daily_cap_alert_pct` (default 80). Creation waits
  for `active` (`timeouts.create`, default `10m`) and reports the platform's
  reason on `error`. Removing `daily_cap_cents` or `description` clears it
  (explicit `null` in the PATCH); only changed fields are sent. Deletion is
  not waited for (the platform purges over several hours); a workspace being
  deleted leaves the state. Import by id.
- New resource `ccp_monitor_diagnostic_setting`: connects a VM, VM scale set,
  container, container scale set or database instance (any engine) to a
  workspace; the platform collects its platform metrics without any agent.
  Every argument forces replacement; the first collection (within a minute)
  is not waited for. Import with `<workspace_id>/<id>`.
- `examples/monitor`: a VM and a PostgreSQL database connected to a workspace.

## v7.8.0 (2026-12-08)

A minor version: custom DNS and in-place `os_image` on `ccp_k8s_cluster`
(cetic-cloud-platform#2181, #2155), and the broken or divergent resources of
cetic-cloud-platform#2004. Read **Changed** and **Removed** before upgrading:
some attributes the API silently ignored now force replacement, and
`os_image = "rocky9"` is refused in a configuration.

### Added

- `ccp_k8s_cluster`: `custom_dns`: domains resolved by your own DNS servers
  in the cluster's CoreDNS (at most 5, 1 or 2 servers in a subnet of the VPC,
  cetic-cloud-platform#2181). Authoritative like `oidc`: removing it removes
  the custom DNS. Sent with the creation request (an invalid line fails before
  anything is provisioned), then only when the list changes once normalised
  like the platform does, after waiting for an active cluster. No restart.
  **Upgrading**: on a cluster whose custom DNS was set outside Terraform
  (console, CLI), a configuration without `custom_dns` plans its removal:
  add the list to the configuration before applying. Needs the platform API
  of #2181.
- `ccp_k8s_cluster` resource and data source: computed `private_dns`: state
  of the private DNS (VPC zones and custom DNS, per zone and per domain,
  `pending_reason`, error). The data source also exposes `custom_dns`.

### Changed

- `ccp_k8s_cluster`: `os_image` is the **default OS of new node pools** and
  is changed **in place** (PATCH) instead of replacing the cluster
  (cetic-cloud-platform#2155): the platform first pins the pools that
  inherited it on their current OS, so no node changes. The provider waits
  for an active cluster first. Needs the platform API of #2155.

### Removed

- `ccp_k8s_cluster`: `os_image = "rocky9"` (Rocky Linux 9 withdrawn,
  cetic-cloud-platform#2155) is refused in a configuration. A state that
  still holds it is read without error; leave `os_image` unset to keep it.

### Documentation

- `ccp_k8s_cluster`: the SSO section covers the kubeconfig `mode=sso-private`
  (private endpoint of the VNet, no public IP needed) and the PKCE `S256` both
  SSO modes impose (cetic-cloud-platform#2167).

### Fixed (cetic-cloud-platform#2004)

- `ccp_vpc`: changing `name` or `tags` no longer **recreates the VPC** (and
  destroys its content): they are updated in place by `PATCH /v1/vpcs/{id}`.
- `ccp_org_member` and `ccp_quota_request` read the resource from the list
  (the API has no `GET` by id: every refresh failed); `ccp_org_member` reads
  the creation response (`memberships`).
- `ccp_support_ticket`: creation reads `{ticket: …}` (the id was empty),
  categories are those of the API (`technical`, `billing`, `abuse`,
  `feature_request`, `other`), destroy closes the ticket, and a subject with
  surrounding whitespace (heredoc) no longer replaces the ticket on refresh.
- `ccp_service_account`: `expires_at` is stable after apply (the API counts
  days) and changing it replaces the account.
- `ccp_registry`: `name` forces replacement (the API cannot change it);
  `image_tag` is applied at creation only.
- `ccp_container_scale_set`: `name` forces replacement; `tags` are updated by
  `PUT /v1/tags` (the PATCH ignored both), without a PATCH when only the tags
  change (it restarted a scaling cycle); an in-place update keeps
  `root_password` and the planned `status` (inconsistent result after apply).
- `ccp_vpc_peering`: `tags` are read-only (the API cannot tag a peering).
- `ccp_vnet_firewall_rule`: `comment` and `enabled` force replacement (the
  API has no PATCH for a rule; updates failed); `position` is applied at
  creation only, and a replacement that would change the rule order is
  announced by a plan warning.
- `ccp_commit`: `two_years` and `three_years` accepted; `auto_renew` cannot be
  changed after creation (no API update).
- `ccp_registry_user`: destroy deletes by UUID (the username got a 422).
- `ccp_registry_acl`: action `all` instead of `*` (refused by the API).
- Documentation aligned with the API: firewall values, registry, statuses,
  VPN peer model, built-in roles, node pool `min_size`.

### Changed

- Attributes that now force replacement (they were silently ignored by the
  API): `ccp_registry.name`, `ccp_container_scale_set.name`,
  `ccp_service_account.expires_at` (beyond a one-day tolerance, 25 h; use
  `time_static`/`time_offset` rather than `timestamp()`, which replaces the
  account at every apply),
  `ccp_vnet_firewall_rule.comment|enabled`. `ccp_vpc_peering.tags` can no
  longer be set.
- Applied at creation only, a later difference is a plan warning (never a
  replacement): `ccp_registry.image_tag`, `ccp_vnet_firewall_rule.position`.
- `ccp_container_scale_set.tags` must be normalized (lowercase, no
  surrounding spaces, Unicode included, no duplicates); `ccp_commit.auto_renew`
  changes are refused at plan time, unless `commit_type` changes too (a new
  commitment is created); `ccp_support_ticket` warns when the support plan
  caps the priority; `ccp_org_member` keeps the configured e-mail case, and a
  case-only difference (after `terraform import`) is an in-place update, not a
  new invitation.

## v7.7.0 (2026-11-25)

### Added

- `ccp_k8s_cluster`: `os_image = "rocky10"` (Rocky Linux 10,
  cetic-cloud-platform#2145). `rocky9` stays accepted for existing clusters;
  the platform no longer builds Rocky Linux 9 templates. Needs the platform
  API of #2145.

## v7.6.0 (2026-11-24)

A minor version for the CCKS plans and upgrades of cetic-cloud-platform#2143.
The new attributes need the platform API of #2143; configurations written for
earlier versions plan no change (checked against a state written by v7.5.1).

### Added

- `ccp_k8s_cluster`: `plan` (`starter`, `standard` or `pro`) the plan of
  the control plane. `standard` ↔ `pro` is changed in place, `starter` ↔ a
  paid plan forces a replacement (the platform refuses it in place). Without
  `plan`, it follows `tier` (`dev` → `starter`, `prod` → `standard`, or the
  current `pro`) or keeps the current plan.
- `ccp_k8s_cluster`: computed `etcd_volume_gb`, `node_ip_block_size` and
  `current_k8s_version` (the version the control plane actually runs).
- `ccp_k8s_cluster`: `maintenance`: automatic updates (`auto_patch`,
  `auto_mineure`, `auto_majeure`), maintenance window (`fenetre`) and freeze
  periods (`dates_gel`). Optional and computed: without it the platform
  settings are read back and left alone; with it only the written fields are
  managed, and sent only when they change.
- `ccp_k8s_cluster`: `oidc`: SSO OIDC of the apiserver (`issuer_url`,
  `client_id`, claims, prefixes, `extra_scopes`, `ca_pem`). Removing it
  removes the SSO. A change restarts the apiserver, so it is only sent when
  the configuration actually changes once normalised like the platform does.
- `ccp_k8s_node_pool`: computed `current_k8s_version`.
- `ccp_k8s_cluster` and `ccp_k8s_node_pool`: optional `timeouts` (`create`,
  `update`, `delete` for the cluster, `update` for the pool), with the
  waits used so far as defaults.
- `current_k8s_version` (cluster and pool) is the platform's
  `k8s_version_effective` when it reports it (cetic-cloud-platform#2146): the
  version that really runs, updated at the end of an upgrade. Before that,
  the version last requested (the target during and after an upgrade).
- `ccp_k8s_cluster` data source: `plan`, `etcd_volume_gb`,
  `node_ip_block_size`, `os_image`, `patch_disponible`, `upgrade_en_cours`,
  `oidc_issuer_url`.

### Changed

- `ccp_k8s_cluster`: raising `k8s_version` upgrades the **control plane
  only** (platform change of #2143) and the provider now waits for the end of
  the upgrade operation (a failed one is an error). Node pools no longer
  follow: they are upgraded through `initial_pool.k8s_version` and
  `ccp_k8s_node_pool.k8s_version`, which now call the platform's pool upgrade
  (one node at a time) instead of the PATCH, and wait for its end. An upgrade
  already running is waited for; one paused until the next maintenance
  window is reported. The provider waits for a running upgrade FIRST and
  compares afterwards: nothing is sent when an automatic patch already
  reached the target.
- A failed upgrade (control plane or pool) is an error of the apply with the
  platform's message, and is never recorded as done: the platform keeps the
  target, the next plan still proposes it and the next apply relaunches it
  with the same version (cetic-cloud-platform#2146), reported as a warning.
  With #2146 a failed upgrade is not rolled back: the cluster or pool stays
  `active` with `error_message` and `k8s_version_effective` below
  `k8s_version`; the provider takes "effective below requested, no upgrade
  running" as the failure (an unrelated `error_message` is not one). The
  `error` status of older platforms is handled the same way. A
  platform that does not relaunch yet answers with an error saying so.
- Several pools upgraded in one apply wait for each other: a 409 caused by
  another upgrade running is waited for (within `timeouts.update`), only a
  409 that lasts without another upgrade fails after 3 tries.
- SSO and plan changes wait for an active cluster (an automatic maintenance
  may be running) instead of failing with 409.
- A plan change (`standard` ↔ `pro`) is watched after the PATCH (at least 2
  minutes, longer while the new plan is not reported yet, up to
  `timeouts.update`): when the platform cancels it (node IP block that can no longer be
  extended), the apply fails with its reason instead of proposing the change
  again at every plan.
- At creation, an SSO or maintenance configuration refused by the platform
  is a warning, not an error: the cluster is kept (not tainted, not
  recreated) and the next apply retries it in place.
- `k8s_version` (cluster, initial pool, node pool) is validated: `X.Y.Z`
  with an optional `v`; `v1.35` was a silent perpetual diff.
- A `plan` known only after apply plans no replacement (never a destruction
  on a guess) and warns that the apply will fail if it crosses `starter` ↔
  paid (Terraform then reports an inconsistent final plan, before any
  change); the provider refuses such a change at apply as a safety net.
- `k8s_version` (cluster, initial pool, node pool) is the desired version and
  is never downgraded: while the platform runs it or a higher version
  (automatic patch, console upgrade, pool pinned after a control-plane
  upgrade) the configured value stays and no diff is shown. A lower
  configured value is recorded with a warning.
- `ccp_k8s_node_pool.disk_gb` and `initial_pool.disk_gb`: the platform
  default is now 20 GB (or the plan's minimum disk), read back without a diff.

### Deprecated

- `ccp_k8s_cluster.tier` (resource and data source): use `plan`. It stays
  accepted, always consistent with `plan`; setting both with different
  topologies is an error.

### Fixed

- `ccp_k8s_cluster`: an in-place update no longer plans a replacement of a
  cluster whose `os_image` is not set (the computed value was unknown and
  forced the replacement).
- `ccp_k8s_cluster`: an in-place update no longer renames the cluster to an
  empty `display_name` when `display_name` is not set.
- `ccp_k8s_cluster`: a version upgrade no longer plans a replacement: the
  platform rewrites `os_template_key`, the provider keeps the configured one.
- `ccp_k8s_node_pool`: changing `replicas` (or any other attribute) no longer
  replaces a pool created without `disk_gb`.
- `ccp_k8s_cluster`: a state refreshed by an earlier provider after a version
  upgrade holds the key rewritten by the platform (`kube-v1-34-9`); it no
  longer plans a replacement: two keys of the `kube-vX-Y-Z` form are
  changed in place without any call.
- `ccp_k8s_cluster`: an import rebuilds `initial_pool` from the oldest pool;
  the first plan no longer replaces an imported cluster.
- `ccp_k8s_cluster`: `current_k8s_version`, `etcd_volume_gb` and
  `node_ip_block_size` moved by the platform between the plan and the apply
  no longer fail the apply (« inconsistent result »); the next refresh reads
  them.
- `ccp_k8s_node_pool`: waiting for a pool being deleted fails at once.
- A cluster in `error` with an upgrade still listed as running fails at once
  instead of waiting for the timeout; a pool upgrade on a cluster in `error`
  (other than the relaunch of that pool's own failure) or on a pool in
  `error` fails with a clear message instead of three 409.
- While a cluster or a pool is not `active`, the versions it reports are
  provisional: the known `k8s_version` is kept until it is.

## v7.5.1 (2026-11-15)

A patch version, with no change needed on the platform side. It fixes
« Provider produced inconsistent result after apply » on in-place updates
introduced long before v7.5.0 and made frequent by the `versioning` block
(#117).

### Fixed

- `ccp_object_bucket`, `ccp_block_volume`, `ccp_vm_instance`,
  `ccp_container_instance`: an in-place update no longer fails with
  « Provider produced inconsistent result after apply » (#117). The plan kept
  the state value of attributes the platform changes during the apply; they
  are now « known after apply » when they can change, and keep their value
  otherwise:
  - `updated_at`, moved by every write, on the four resources;
  - `size_bytes` of a bucket (usage statistics that move on their own);
  - `status` and `attached_to_name` of a volume when it is attached or
    detached;
  - `public_ip_address` of a VM or a container when `public_ip_id` changes;
  - `status` of a VM or a container when `disk_gb` grows (the platform may
    report a transitional status).

  A plan without any change still shows no difference.

## v7.5.0 (2026-11-15)

A minor version. The change below needs only the platform API of
cetic-cloud-platform v4.29.0, in production since 2026-11-14 (#1923).

### Added

- `ccp_object_bucket`: optional `versioning` block: `status` (`Enabled` or
  `Suspended`) and `noncurrent_version_expiration_days` (1–3650, kept as is
  when unset, 30 for a bucket never versioned) (cetic-cloud-platform#1923).
  Like `cors_rule`, it is opt-in: without the block a setting made from the
  console or the CLI is left untouched. Versioning is never disabled:
  removing the block stops managing it, with a plan warning. The plan also
  refuses creating a bucket `Suspended` and warns when the retention is
  shortened. A refusal at creation is a warning, never a replaced bucket.
  When the block is added to an existing or imported bucket, the plan reads
  its versioning and warns if it was set outside the platform (the first apply
  sets a retention, 30 days by default, and deletes older previous versions)
  or if the configured retention is shorter than the one in place. The
  retention is only sent when it is written in the configuration; when it is
  not and a versioning write is planned, the plan shows it as known after
  apply, so a retention changed in the console meanwhile is kept and recorded
  instead of failing the apply.
  Requires the platform versioning API (`GET/PUT /v1/buckets/{id}/versioning`).

## v7.4.0 (2026-11-15)

A minor version. Every change below needs only the platform API of
cetic-cloud-platform v4.30.0, in production since 2026-11-15
(#1849, #1977, #1984).

### Deprecated

- `ccp_vpc` (resource and data source): `egress_ip_type` is always `null` and
  will be removed in the next major version. The platform no longer reports
  the kind of the dedicated egress IP, which it assigns and manages
  (cetic-cloud-platform#1975, #1977). It is planned `null` too: the first
  plan after the upgrade shows an in-place update of a VPC whose state still
  holds a kind, with no API call.

### Fixed

- `ccp_vpc`: an in-place update with nothing to send to the API now keeps the
  planned values instead of re-reading the VPC. With `apply -refresh=false`,
  a status that moved since the last refresh (`egress_ip_status`, `status`)
  no longer fails with "Provider produced inconsistent result"; the next
  refresh picks it up.

### Changed

- `ccp_public_ip` data source: `type` is `null` for the dedicated egress IP of
  a VPC.

### Added

- New resource `ccp_registry_cleanup_schedule`: scheduled cleanup of the images
  of a `ccp_registry` (cetic-cloud-platform#1984): repository and tag
  patterns, a criterion (`all`, `older_than_days`, `keep_last_n` with `value`),
  an optional UTC `cron` (omitted: on demand only) and `enabled`. Up to 4 per
  registry; matching images go to the recycle bin, purged after the grace
  period. Names, patterns, cron and criterion are checked at plan time exactly
  as the platform does. Every change is made in place except `registry_id`;
  import with `<registry_id>/<schedule_id>`. Simulations and immediate runs
  are not managed by Terraform. Requires platform v4.30.0.
- `examples/registry`: a nightly cleanup schedule.
- `ccp_appgw_target_group`: bucket targets. The new `kind` argument (`upstream`,
  the default, or `bucket`), `bucket_id` and `bucket_prefix` make an Application
  Gateway serve a public bucket, or one folder of it, under your own domain
  (read-only, no listing). `kind` forces a new resource; `bucket_id` and
  `bucket_prefix` change in place. The read-only `origin_status` and
  `origin_error` report whether the bucket can be served.
- At plan time, a `bucket` target group requires `bucket_id` and rejects the
  server-pool arguments (`algorithm`, `hc_*`, `sticky_*`); `bucket_id` and
  `bucket_prefix` are rejected with `kind = "upstream"`. The folder is checked
  like the platform does and must be written in canonical form.
- `data.ccp_application_gateway`: each entry of `target_groups` also exposes
  `kind`, `bucket_id`, `bucket_prefix`, `origin_status` and `origin_error`.
- Example `examples/appgw-bucket-target` (bucket, target group, listener, route).

### Upgrade notes

Existing target groups are `upstream` target groups: no plan change and no
replacement, including with `-refresh=false`. Writing `kind = "upstream"` on one
shows a harmless in-place update (`kind` goes from null to `upstream`) that sends
nothing to the platform. Removing `kind = "bucket"` from a
bucket target group replaces it.

## v7.3.2 (2026-11-05)

### Upgrade notes

> **⚠️ This patch version contains configuration changes.** Although it is
> numbered 7.3.2, a configuration that worked with 7.3.1 may need edits before
> `terraform plan` succeeds. Read these notes before upgrading.

1. **`ccp_application_gateway`: `cache_size_mb` and `cache_max_object_kb` can
   no longer be assigned.** They are now read-only and set by the gateway
   `plan`; Terraform rejects a configuration that assigns them. **Do:** delete
   the `cache_size_mb = ...` and `cache_max_object_kb = ...` lines from your
   `ccp_application_gateway` blocks. References such as
   `ccp_application_gateway.web.cache_size_mb` stay valid. `cache_enabled`
   stays writable.
2. **`ccp_pricing`: amounts change type and may be `null`.**
   `items[*].hourly_price_cents` is now a number that may carry fractional
   cents (e.g. `0.4096`) instead of an integer; `monthly_price_eur` and
   `yearly_price_eur` are `null` instead of `0` when the platform gives no
   estimate. **Do:** do not assume an integer or compare amounts for exact
   equality, and wrap periodic amounts in `try()` or `coalesce()` before any
   arithmetic (`null * 12` fails).
3. **`replica_count` (new, `ccp_application_gateway` and `ccp_load_balancer`)
   accepts only `1` or `2`**, default `2` (high availability, the historical
   behaviour). Changing it replaces the resource. **Do:** nothing for existing
   gateways: a state written by 7.3.1 reads as `2`, so the upgrade does not
   replace them, even with `-refresh=false`. Set `replica_count = 1` only on
   new gateways that do not need redundancy.
4. **Then** run `terraform init -upgrade` and review `terraform plan`: no
   Application Gateway or Load Balancer should be replaced, and no state
   migration or import is needed.

Providers 7.3.1 and earlier send their own cache dimensions and can report
inconsistent results with the plan-managed API, already in production.

Also carries the changes prepared for 7.4.0, which was never released.

Requires the platform API of cetic-cloud-platform#1748 (plan-managed cache,
single-instance gateways), bucket CORS and the dedicated VPC egress IP
(cetic-cloud-platform#1734). Application Gateway access policies also need a
platform advertising access policy version 1 (cetic-cloud-platform#1828):
without it, configuring a policy fails at apply time and gateways without
policies keep working.

### Breaking

- `ccp_application_gateway.cache_size_mb` and `cache_max_object_kb` become
  computed-only outputs. Remove their HCL assignments when upgrading to 7.3.2.
  The plan selected on the gateway now determines both values; `cache_enabled`
  and route policies remain writable. Requests no longer send dimensions or
  client-side defaults. Existing state keys and types are preserved, and a
  plan change does not replace the gateway. Provider 7.3.1 and earlier send
  their own default dimensions and can report inconsistent results with the
  plan-managed API: upgrade. See the resource migration guide.
- `data.ccp_pricing`: `items[*].hourly_price_cents` changes from an integer to
  a number and may carry fractional cents (e.g. `0.4096`); do not assume an
  integer or compare it for exact equality. `monthly_price_eur` and
  `yearly_price_eur` are now `null` when the platform gives no estimate
  (per-unit pricing) instead of `0`: guard them (`try()`, `coalesce()`) before
  any arithmetic.

### Added

- `replica_count` on `ccp_application_gateway` and `ccp_load_balancer`, and
  their data sources: `1` without redundancy or `2` for high availability
  (default). Changing the count forces replacement; capacity plans remain
  independent. A state written by an earlier provider (no `replica_count`)
  counts as `2`, so the upgrade does not replace existing gateways, even when
  planning with `-refresh=false`.
- Creation detects older platforms that ignore the requested mode and keeps
  the created ID in state. Reading historical two-instance resources remains
  compatible. Prices are selected from the live catalog.
- `data.ccp_pricing` exposes and filters `replica_count` and supports
  `appgw_cache` tariffs. Base prices and cache surcharges already cover the
  selected single-instance or high-availability mode; no multiplier is applied.
- The HTTP cache remains opt-in and mutable. The platform catalog defines its
  optional surcharge independently from the gateway base rate.
- **`ccp_vpc`: dedicated egress IP (option).** New `dedicated_egress_ip`
  argument (default `false`), updated in place through `PATCH /v1/vpcs/{id}`
  (`ccp_vpc` has an in-place update for the first time; `name`, `region`,
  `cidr` and `tags` still force replacement). `false`: the VPC uses the shared
  internet egress of the platform, where outbound TCP port 25 is blocked.
  `true`: the platform assigns the VPC its own public egress IP within the
  apply and keeps it as long as the option stays on; it is billed as a public
  IP and does not count against `max_public_ips`. **Turning the option off, or
  removing the attribute, gives the IP back to the pool immediately**, with no
  grace period: it may go to another customer, and turning the option on again
  gives a different IP. Read-only `egress_ip`, `egress_ip_type` and
  `egress_ip_status` describe the IP (`null` without it); they keep their state
  value in plans unless `dedicated_egress_ip` changes. The `ccp_vpc` data
  source exposes `dedicated_egress_ip` and the three attributes. HTTP 409 (no
  free public IP, VPC not active) and 422 (option not offered, VPC older than
  the current network architecture) come with an explanation; nothing is
  changed. An older platform API that ignores the option is reported as such
  instead of a Terraform inconsistency error. `cidr` and `tags` keep their
  state value before `RequiresReplace` is evaluated, so turning the option on
  never replaces a VPC whose `cidr` or `tags` are omitted from the
  configuration (cetic-cloud-platform#1734).
- **Application Gateway access policies.** Typed `l4_policy`, `l7_policy`
  and `client_ip_policy` on `ccp_application_gateway`; `l7_policy` on
  `ccp_appgw_listener` and `ccp_appgw_route`, updated in place. Keyed
  policy and rule maps, independent protected paths, IP, method and header
  criteria, mandatory headers.
- Read-only `security_revision` and `access_policy_state` on the gateway;
  policies exposed by the `ccp_application_gateway` data source.
- Ownership: omitting a policy preserves the remote one (including after
  import); an explicit `{}` clears it; removing the attribute relinquishes
  management without clearing it.
- Capability check, per-gateway write serialization, revision conflict
  handling and confirmation that every instance applied the policy, including
  after a child resource is removed. A newer generation is accepted only if
  managed fields still match. Plan-time validation of bounded values; policy
  request errors are redacted.

- **`ccp_object_bucket`: CORS rules.** Repeatable `cors_rule` block
  (`allowed_origins`, `allowed_methods`, `allowed_headers`, `expose_headers`,
  `max_age_seconds`, `description`). Without any block CORS is left untouched;
  removing every block deletes the rules. Writes carry the revision
  recorded in the state (`cors_revision`, read-only), so a change made by
  someone else after the plan is refused instead of overwritten.
  Values are validated at plan time against the platform's formats and limits
  (canonical origins, header names, 0–86400 s, 100 rules). A refusal while the
  bucket is created is a warning, not an error, so the bucket is never replaced.
  Requires a platform API that exposes bucket CORS.

### Changed

- **`ccp_db_pg_instance`: a refusal of the extension settings at creation now
  fails the apply** (it was a warning). It also fails when the settings were
  accepted but not in effect when the wait ended. The instance is created and
  kept in the state with the settings the platform reports, but Terraform
  marks a resource whose creation failed as tainted: the next apply would
  replace it. **Upgrade note**: after such a failure, run
  `terraform untaint ccp_db_pg_instance.<name>` to keep the instance; the next
  plan then applies the extension settings again in place, or waits for them.
  In a region where extensions are not offered, also request their activation
  or remove the settings, otherwise the next apply fails again.
  `ccp_object_bucket` keeps a warning when its CORS rules are refused at
  creation: a bucket works without them and the practitioner fixes the
  rules in the configuration. Here the refusal comes from the instance and
  the database application relies on the extensions, so a successful apply
  would hide a missing prerequisite.
  Extensions enabled from creation require a platform API that enables them
  on new instances in a region where they are offered; with an older one, the
  creation fails as described above. The message no longer refers to support:
  for an instance created earlier, request the activation of extensions.

### Fixed

- `data.ccp_pricing` accepts fractional-cent rates instead of rejecting the
  complete pricing response. Explicit zero prices are kept.
- **`ccp_db_pg_instance`: the state no longer shows extensions the instance
  does not have.** A refusal at creation used to keep the planned extensions
  in the state, so the apply succeeded although the platform had not applied
  them. The state now holds the settings the platform reports (see Changed).
- **`ccp_db_pg_instance`: settings still pending are waited for.** When an
  apply ended before the extension settings were in effect
  (`extensions_status = "pending"`), the next plan showed no change and they
  were never waited for. The next plan now shows `extensions_status` as known
  after apply, and the apply waits until they are in effect.
- **`ccp_db_pg_instance`: extension settings omitted at creation are
  checked.** An omitted `preload_libraries` was not checked when the instance
  was created: `cron_database` without it failed the apply with "inconsistent
  result" and left the instance tainted, and `pg_cron` in `allowed_extensions`
  without preloading it failed only at apply time. An omitted setting is now
  checked as empty at creation, as the platform applies it; `cron_database`
  is also checked against the platform's naming rule.
- **`ccp_appgw_route`: `cache_bypass_cookies` no longer shows "known after
  apply" on every plan.** The attribute is optional and computed but kept no
  state when unconfigured, so any plan touching another field marked it
  unknown, and the following update sent an empty list to the platform,
  erasing the stored cookie list. It now keeps its state value unless set in
  the configuration (#104). Behaviour to know: removing the attribute from the
  configuration now keeps the current list; write `cache_bypass_cookies = []`
  to empty it.

## v7.3.0 (2026-10-25)

Requires the platform API released on 2026-10-25 (HTTP cache of application
gateways, PostgreSQL extensions).

### Added

- **`ccp_application_gateway`: HTTP cache.** `cache_enabled`, `cache_size_mb`
  (requested shared budget) and `cache_max_object_kb`; read-only
  `cache_size_limit_mb` (plan limit) and `cache_effective_size_mb` (budget
  after the plan limit). The requested and effective budgets are distinct, so
  changing the gateway plan causes no drift.
- **`ccp_appgw_route`: HTTP cache per route.** `cache_mode` (`off`, `respect`,
  `force`), `cache_default_ttl_s`, `cache_max_ttl_s`, `cache_bypass_cookies`
  (set of session cookies to exclude; an empty set bypasses any `Cookie`
  header) and `cache_debug_headers` (`X-Cache: HIT` / `MISS`).
- **`data.ccp_application_gateway`**: exposes the cache settings.
- **`ccp_db_pg_instance`: PostgreSQL extensions.** `allowed_extensions`,
  `preload_libraries` and `cron_database` are updated in place;
  `extensions_available` and `extensions_status` are read-only. The settings
  are checked at plan time against the catalog of the instance's major
  version (missing dependency, library to preload, extension that needs no
  authorization, `cron_database` without `pg_cron`). `terraform apply` waits
  until the instance runs with the new settings. Removing an extension still
  installed in a database fails with the platform's message. Extensions must
  first be enabled on the instance by support: settings given at creation do
  not fail it, a warning is raised and the next apply retries.
- **`data.ccp_db_pg_extensions`**: extension catalog of a major version
  (`extensions`, `preload_libraries`, `direct_extensions`).
- **`data.ccp_db_pg_instance`**: exposes the extension settings.

### Fixed

- **`ccp_db_pg_instance.engine_version`** no longer becomes unknown when
  another attribute changes. It forces replacement, so an in-place change of
  the instance would have planned its destruction.
- **`ccp_db_pg_instance`**: `replicas`, `tags`, `endpoint_port`,
  `cpu_millicores` and `memory_mb` keep their value in a plan instead of
  showing "known after apply".

### Changed

- Release workflow: `goreleaser/goreleaser-action` 6.4.0 → 7.3.0 (pinned by
  SHA). No change to the published artifacts.

## v7.2.0 (2026-10-20)

### Added

- **`ccp_schedule`**: validity period with `starts_on` and `ends_on` (inclusive
  `YYYY-MM-DD` dates, read in `timezone`) and the read-only `ended_at`. Before
  the start and after the end the target stays on; when the period is over the
  target is powered back on and the schedule ends. Removing a bound from the
  configuration clears it. Once a schedule has ended, `enabled` is not reported
  as drift, and moving `ends_on` later runs it again.
- **`data.ccp_schedule`**: exposes `starts_on`, `ends_on` and `ended_at`.

If the platform does not record the period, `terraform apply` fails instead of
leaving a schedule without its bound: a schedule just created is removed.

## v7.1.1 (2026-10-18)

### Changed

- **`ccp_public_ip.type`**: the description of `firewall` no longer excludes
  databases and Kubernetes clusters. The platform now accepts every resource
  for this type. Documentation only: the schema does not change, and existing
  resources show no diff.

## v7.1.0 (2026-10-18)

### Added

- **`vip_address` on `ccp_application_gateway` and `ccp_load_balancer`**:
  the private address can now be pinned instead of being picked by the
  platform (`Optional` + `Computed`, forces a new resource, validated as a
  canonical IPv4 address at plan time). Reserve it first with
  `ccp_vnet_ip_reservation`, then pass it. When omitted, behaviour is
  unchanged: the platform picks a free address and the attribute keeps it
  in state, so existing configurations show no diff.

## v7.0.2 (2026-10-16)

### Changed

- **Provider configuration**: the `endpoint` argument and its environment
  variable `CCP_API_URL` are now listed in the configuration reference
  (default `https://api.cloud.cetic-group.com`). Documentation only: the
  provider already read them.

## v7.0.1 (2026-10-15)

### Changed

- **`ccp_public_ip.type`**: the description of `firewall` now matches the
  platform. This type is for the CCP private cloud only and is never offered
  on the public cloud. The address comes from the private network of the
  firewall interface wired to the bridge, and the VPC NAT gateway translates
  it to the resource. It serves every resource except databases and
  Kubernetes clusters. The documentation example now uses `type = "edge"`.
  Documentation only: the schema does not change, and existing resources show
  no diff.

## v7.0.0 (2026-10-13)

### Removed: BREAKING

- **`ccp_ipaas_pool`** (resource and data source), not usable with tenant
  credentials. Remove it from your configuration and from the state
  (`terraform state rm`) before upgrading.
- **`ccp_k8s_cluster.proxy_secondary_vmid`** and
  **`ccp_k8s_cluster.proxy_secondary_node`** (resource and data source).
  `proxy_vip_vnet`: the private address the kubeconfig points at in HA
  mode: is kept.
- **`ccp_block_volume.rbd_pool`** and **`ccp_block_volume.rbd_image`**
  (resource and data source).
- **`ccp_vpc.vlan_id`** and **`ccp_vpc.sdn_type`** (resource and data source).
- **`ccp_k8s_templates.templates[*].vmid`**.

### Changed

- Documentation wording simplified.

### Migration

Delete any reference to the removed attributes (outputs, locals,
interpolations), then run `terraform init -upgrade`. The removed attributes
are dropped from the state on the next plan; no resource is replaced.

## v6.7.0 (2026-10-10)

### Added: `type` on `ccp_public_ip` (cetic-cloud-platform#1612)

`ccp_public_ip.type` (Optional + Computed) chooses how the public IP reaches
the resource: `edge`, `firewall` or `nat`. The offered types depend on the
platform; a type that is not offered is rejected at creation. Without `type`,
the first offered type that still has free IPs in the region is taken and
read back into the state. The `ccp_public_ip` data source also exposes
`type`.

Changing a **configured** `type` forces replacement, but only when the state
already knows one. On upgrade, already allocated IPs have no `type` in their
state: a `RequiresReplace` would have destroyed and reallocated all of them,
and `RequiresReplaceIfConfigured` the one on which `type` is added; the
address would have been lost in both cases. Pinned by
`TestTypeChangeReplacesOnlyWhenConfigured`.

Requires API #1612. Against an older API, a **creation** with `type` is
rejected BEFORE any allocation (the API would ignore the field and allocate,
and bill, an IP of another type); without `type`, nothing changes.

### Added: load balancer and application gateway: #1579 alignment (#87)

- **Error page**: `custom_error_page_html` (Optional) on
  `ccp_load_balancer` and `ccp_application_gateway`, served instead of the
  standard page on 502/503/504. Validated at plan time (non-empty, no NUL,
  7 KiB UTF-8 max). Removing the attribute from the HCL sends
  `custom_error_page_html: null` EXPLICITLY: an absent key would be read as
  "unchanged" by the API and the diff would never converge. Leading and
  trailing whitespace trimmed by the server (final newline of a heredoc or of
  `file()`) does not create a diff.
- **Customer certificate**: `acme_challenge = "custom"` + `tls_certificate_pem`
  / `tls_private_key_pem` (Sensitive, write-only) on the listeners of
  `ccp_load_balancer` (https) and on `ccp_appgw_listener`. Read only:
  `tls_cert_not_after`, `tls_cert_names`, `tls_cert_issuer`. Changing the
  certificate or the key performs an **in-place rotation** (`.../acme/retry`
  on the LB side, `.../renew-cert` on the AppGW side): neither the listener
  nor the load balancer is recreated. Consistency checked at plan time.
- **Dynamic scale set targets**: `container_scale_set_id` /
  `vm_scale_set_id` on the `backend` blocks of `ccp_load_balancer` and on
  `ccp_appgw_target_group_member`. A single target is sent, never expanded
  into instances: instances added later receive traffic without a new
  apply. Exactly one target required at plan time (4 for an LB backend, 5
  for an AppGW member; the API does not accept `target_ip` on an LB backend).
- **Network** (Computed): `vpc_id`, `vpc_name`, `vnet_name`, `vnet_cidr` on
  `ccp_load_balancer` (resource and data source); `vpc_name`, `vnet_name`,
  `vnet_cidr` on `ccp_application_gateway` (resource and data source),
  where `vpc_id` already existed.

### Fixed: `ccp_load_balancer`: `dynamic` blocks still unknown

The validation of the certificate and of the targets decoded the
configuration into Go lists, which cannot carry an unknown block: a
`dynamic "backend"` over a variable (`terraform validate`) or over resources
created in the same apply failed with "Received unknown value". Decoding now
tolerates these values (validation and plan). `ModifyPlan` had the same
defect on update; it is fixed too.

### Upgrade notes

- `custom_error_page_html` is `Optional`: the configuration is authoritative.
  A page set from the console on a load balancer or an application gateway
  whose HCL does not carry the attribute will be **removed** at the next
  apply. Add it to the HCL to keep it.
- After a `terraform import`, the first apply of a `custom` listener rotates
  the certificate again: the PEM is never returned by the API, so it is not
  in the imported state.

## v6.6.4 (2026-09-06)

### Fixed: the database provisioning timeout follows the cluster size (#85)

The four `ccp_db_*_instance` resources waited 10 minutes, whatever the
number of replicas. An HA PostgreSQL cluster with 3 replicas exceeds that
duration: measured at 14 min 40 s between `dbaas_provision_start` and
`dbaas_service_ready`, platform redispatch included. Terraform therefore
returned nearly five minutes before completion, on a provisioning that was
running normally.

The instance ended up `tainted` (correctly kept in the state since v6.6.2)
and the next `apply` destroyed it to start a provisioning doomed to the same
fate. An HA cluster was thus impossible to apply, in a loop.

The timeout is now 15 minutes for a single instance, plus 10 minutes per
additional replica: 35 minutes for a 3-replica cluster. The value stays
generous compared to the 14 min 40 s observed, to absorb a redispatch.

No schema change.

## v6.6.3 (2026-09-06)

### Fixed: the early state write no longer loses the practitioner's intent

Regression introduced by v6.6.2. The state write placed before the
provisioning wait projected the creation response into `plan` itself,
overwriting what the practitioner had asked for with what the backend
reported at that moment. The code further down reads `plan` again to decide
on the follow-up calls: that intent had to survive.

`ccp_vnet` paid the price. Isolation is not accepted by `POST /vnets` (it
needs a dedicated call to `/firewall/isolation`) and the decision to make it
reads `plan.Isolated`. The projection reset it to `false`, the switch never
happened, and the apply ended with:

    Error: Provider produced inconsistent result after apply
    .isolated: was cty.True, but now cty.False

The projection now works on a copy. `plan` stays intact, and the intent
with it.

The other resources were audited: `ccp_k8s_cluster` and
`ccp_load_balancer` already wrote into a separate variable;
`ccp_container_instance` and `ccp_vm_instance` read `plan.PublicIPID` only
through a projection that touches it only when it is `unknown`, then read it
again from the API. No other one was affected.

A non-regression test checks that the write preceding the wait never targets
`plan`, verified both ways by reintroducing the defect.

## v6.6.2 (2026-09-06)

### Fixed: a failed creation no longer leaves the resource outside the state (#82)

When an asynchronous provisioning failed AFTER the API had created the
object, the provider returned the error without ever writing the ID into the
state. Terraform kept no trace of it: the resource stayed on the platform,
was neither destroyed nor planned again, and the next `apply` created a
second one. Each attempt abandoned one more resource, and billed it.

The state is now written as soon as the remote object exists, before the
wait. Terraform then keeps the resource, marks it `tainted`, and replaces it
at the next apply, destroying the broken one first. This is the Terraform
contract for partial creations: as soon as the remote resource exists, its
identifier must be persisted, even if the rest of the state is incomplete.

The creation response is projected into the model, not the raw plan: a
state containing `unknown` values would be rejected by Terraform. On the
nominal path nothing changes, the second write overwrites the first with the
final state.

Fifteen resources are fixed: `ccp_application_gateway`,
`ccp_block_volume`, `ccp_container_instance`, `ccp_db_ferretdb_instance`,
`ccp_db_mysql_instance`, `ccp_db_pg_instance`, `ccp_db_valkey_instance`,
`ccp_k8s_cluster`, `ccp_load_balancer`, `ccp_object_bucket`, `ccp_registry`,
`ccp_vm_instance`, `ccp_vnet`, `ccp_vpc`, `ccp_vpn_gateway`. `ccp_dns_zone` and
`ccp_email_domain` already honoured this contract.

No schema change: the upgrade requires no configuration change.

## v6.6.1 (2026-09-06)

### Fixed: `ccp_object_bucket` no longer queries an endpoint it knows is refused (#72)

`Read` called `GET /v1/buckets/{id}/credentials` at every plan, refresh and
apply. With an API key of scope `write` the call is refused by design:
`bucket:GetCredentials` hands out the tenant's S3 master key and is in the
`Deny` of `ReadOnlyAll`, which no additional role assignment escapes.

Every run therefore produced a request doomed to fail and a warning the
practitioner could not clear, on two attributes which, in this
configuration, are never populated and therefore never referenced.

`Read` now skips the call when `access_key` and `secret_key` are already
null in state: the signature of a permanent refusal, established at
creation. The other cases are unchanged: credentials in state are still
refreshed, so a key that LOSES the permission is still reported, and a key
that gains it repopulates them at the next create, import or replacement.
The message emitted at creation is kept: that is where it is useful.

No schema change, no state migration.

## v6.6.0 (2026-09-05)

### Added: `ccp_bucket_key`, and object storage keys work again (#78)

`ccp_object_storage_key` could no longer create anything: since IAM S3 v2
(2026-05-09) the platform stopped issuing tenant-wide keys, and
`POST /v1/object-storage/keys` returns **410 Gone**. The resource was unusable
for creation, whatever the configuration.

`ccp_bucket_key` targets `POST /v1/buckets/{bucket_id}/keys` and takes the same
arguments (`label`, `access_level`, `expires_in_days`) plus the `bucket_id`
it is scoped to. It also exports `s3_bucket_name`, which differs from the
displayed name and is the one external tools expect (Terraform S3 backend,
`aws` CLI, `boto3`).

```hcl
resource "ccp_bucket_key" "backup_writer" {
  bucket_id       = ccp_object_bucket.backup.id
  label           = "backup-writer"
  access_level    = "readwrite"
  expires_in_days = 365
}
```

Three API behaviours shaped the design, and each is worth knowing:

- **The reveal endpoint is single-use.** `GET .../keys/{id}/credentials` marks
  the key as revealed and every later call returns 410. The provider never
  calls it (not on refresh, not on import) and keeps what creation returned.
  An imported key therefore leaves `secret_key` **null**, permanently.
- **A revoked key still answers 200.** Deletion is two-phase: the first DELETE
  sets `revoked_at`, the second removes the record. A read treats a revoked key
  as gone, so a revocation made outside Terraform no longer passes unnoticed.
- **`access_level` changes in place**: the API exposes a PATCH for that field
  alone, so tightening or widening a key does not rotate its secret. `label` and
  `expires_in_days` force replacement: the API has no route to change them.

### Changed: the legacy resource says what to do instead

`ccp_object_storage_key` now refuses creation **at plan time**, naming its
replacement and showing the equivalent configuration, rather than letting a raw
410 surface in the middle of an apply. It still reads, updates and destroys keys
created before 2026-05-09, so their lifecycle stays manageable.

## v6.5.0 (2026-09-05)

### Added: a scale set's members are readable, so it can sit behind a gateway (#75)

`data.ccp_container_scale_set` now exposes `containers`, and
`data.ccp_vm_scale_set` exposes `vms`. Each entry carries `id`, `name`,
`status` and `ip_address`: exactly what an Application Gateway target group
member or a load balancer backend needs.

Nothing changed server-side: `GET /v1/container-scale-sets/{id}` already
returned `containers` and `GET /v1/vm-scale-sets/{id}` already returned `vms`.
The provider was calling those endpoints and discarding the information, which
left **no declarative path at all** between a scale set and a gateway:
`ccp_appgw_target_group_member` only accepts `container_id`, `vm_instance_id`
or `target_ip`.

```hcl
data "ccp_container_scale_set" "prod" {
  id = ccp_container_scale_set.prod.id
}

resource "ccp_appgw_target_group_member" "prod" {
  for_each        = { for m in data.ccp_container_scale_set.prod.containers : m.id => m }
  appgw_id        = ccp_application_gateway.prod.id
  target_group_id = ccp_appgw_target_group.prod.id
  container_id    = each.value.id
  port            = 8080
}
```

⚠️ **This set drifts as soon as the size changes.** A member added or removed
by the autoscaler is not in state, and the next plan offers to adjust the
backends. It fits a fixed-size set; a set that actually scales needs a
`scale_set_id` target reconciled by the platform, which requires an API change
and is therefore not in this release.

⚠️ Looking a scale set up by `(name, region)` goes through the list endpoint,
whose payload has no members. The provider re-reads the detail in that case, so
the attribute does not depend on the *form* of the lookup. A member with no
address keeps `ip_address = null`, never the empty string: a backend pointed at
`""` would be accepted and unreachable.

### Fixed: the docs described attributes the provider does not ship

`ccp_container_scale_set` was documented with `replicas`, `min_replicas`,
`max_replicas` and `current_replicas`, while the provider ships
`desired_instances`, `min_instances`, `max_instances`, and nothing for the
fourth. The page's example failed as written, on `Unsupported argument`.

`ccp_vnet_firewall_rule` described `src_cidr` / `dst_cidr` and
`direction = "IN"` where the schema expects `source_cidr` / `dest_cidr` and
`in` / `out`. There is no validator on `direction`, so an `"IN"` copied from the
page reached the API and was refused.

A new test compares, for **every** resource and data source, the documented
attributes against the schema actually shipped: obtained by instantiating the
components, not by reading the source. It found seven more pages in drift;
they are listed as explicit debt rather than guessed at, since the right wording
requires knowing what each page meant to say.

## v6.4.0 (2026-09-05)

### Fixed: catalogue plans are reachable again (#71)

`ccp_container_instance`, `ccp_vm_instance` and `ccp_load_balancer` froze the
plan list in the provider schema:

```
Attribute plan value must be one of: ["nano" "micro" "small" "medium" "large" "xlarge"]
```

The error was raised **at schema validation, before any API call**, so no plan
added to the platform catalogue was reachable without a provider release: the
`c-*` (CPU, 1 GB per vCPU) and `m-*` (memory) families included, as well as
`tiny`, `small-plus`, `medium-plus` and `xxxlarge` in the balanced family.

For a container, `c-nano` (2 vCPU / 2 GB / 20 GB) had to be replaced by `small`
(same compute, twice the disk): **+67 % on every container's bill**, with
nothing in return.

The validator is gone from those three resources; the API decides, and its 422
enumerates the valid keys for the tenant.

⚠️ **Checked on every resource that takes a plan, and the answer differs.**
`ccp_vpn_gateway` and `ccp_bastion` **keep** their validator: the API itself
freezes `("small","medium","large")` and refuses anything else with a 422:
removing it there would only move an identical refusal from plan time to apply
time, losing the early feedback. `ccp_k8s_node_pool`, `ccp_k8s_cluster`,
`ccp_application_gateway` and the `ccp_db_*` family already carried none. The
`tier` attributes of `ccp_k8s_cluster` and `ccp_dns_zone` (`dev`/`prod`) are a
genuine two-value enum, not a catalogue, and keep theirs.

### Fixed: `ccp_object_bucket` no longer returns an unknown value after apply (#72)

With a `write`-scoped API key the resource failed **every** apply:

```
Error: Provider returned invalid result object after apply
  […] still indicated an unknown value for […].access_key.
  All values must be known after apply, so this is always a bug in the provider
```

`GET /v1/buckets/{id}/credentials` hands out the tenant's S3 **master key**, so
the platform denies it to `write` keys by design: an explicit Deny beats any
Allow, and attaching another role changes nothing. Facing that 403 the provider
left `access_key` and `secret_key` **unknown**, which the protocol forbids.

They are now **null**, which is the truth: this key cannot read them. The bucket
is created and fully usable; only two optional attributes are empty. The
warning also tells a permanent refusal (403) apart from a transient one
(404/409): "re-run once provisioning settles" was sending users chasing a
latency that does not exist.

`docs/resources/object_bucket.md` did not document those two attributes at all;
it now does, and points to `ccp_object_storage_key` for bucket-scoped
credentials rather than handing the master key to a configuration.

## v6.3.1 (2026-09-04)

### Changed: an isolated subnet no longer refuses a startup script (#67)

`snatvalidator` raised a **hard plan-time error** as soon as a
`ccp_vm_instance`, `ccp_container_instance`, `ccp_vm_scale_set` or
`ccp_container_scale_set` carried a non-empty `user_data` in a subnet with
`snat = false`. It now raises a **warning**, and three things motivated the
change:

- An isolated subnet is a supported configuration, not a mistake. The check
  never looked at the script: a `user_data` that writes a file, creates a user
  or starts software already present in the image needs no internet at all, and
  was refused anyway, with no escape hatch.
- The check **failed open**: it returns silently on any lookup error, so the
  hard verdict was raised only when the probe worked and skipped when it did
  not. A gate bypassed by breaking its own probe protects nothing; a warning
  that is occasionally absent is at least honest about what it is.
- The real failure, when it happens, occurs at first boot and is visible in the
  guest's own logs. The warning brings that forward without deciding for the
  operator.

The notice names the subnet, relays what the script would lose, says the failure
will not appear in Terraform, and points at `snat = true` as the way out.
Documented on `ccp_vnet.snat`, where the behaviour had never been written down.

## v6.3.0 (2026-09-04)

### Added: private DNS (`ccp_dns_zone`, `ccp_dns_record`, #65)

A DNS zone answered **only inside the customer's own private network**: never
published to the internet, and the records in it. The machines of the network
receive its name server automatically, at their creation.

- `ccp_dns_zone`: `name` and `vpc_id` (Required, ForceNew), `tier`
  (`dev`/`prod`, default `dev`, ForceNew), `default_ttl` and `dnssec_enabled`
  (ForceNew). Computed: `status`, `region`, `record_sets_count`,
  `error_message`, `resolver_addresses`, `resolver_endpoints`, `resolver_tier`,
  `resolver_status`, `ns_hostname`, `applies_to_new_guests_only` and
  `ownership_challenge`. Create polls until the zone is answered; delete polls
  until it is really gone, because the name server of the network goes with the
  last zone.
- `ccp_dns_record`: `zone_id`, `name` and `type` (Required, ForceNew, no `NS`),
  `records` (Required **Set**), `ttl` (default 3600, changed in place).
  Computed: `fqdn`, `is_system_managed`. Imported by
  `<zone_id>/<name>/<type>`.
- Data sources `ccp_dns_zone` (by `id` xor `name`) and `ccp_dns_records`.

Three points that are not guessable from the schema, and are documented on the
resources:

- **The service level belongs to the network.** All zones of a `vpc_id` share
  one name server, so they share its `tier`; asking for another one is rejected
  and the message names the level in place. The provider relays it verbatim.
- **`records` is a set that REPLACES.** The API returns values in its own order,
  so a list would show a change at every plan; and every write sends the whole
  set, which is exactly Terraform's model.
- **A public domain name is held until its ownership is proved.** The record to
  publish is exposed in `ownership_challenge`; `wait_for_verification = true` on
  a later apply checks the proof and waits. An internal suffix has nothing to
  prove and goes straight through.

### Added: hosted email (`ccp_email_domain`, `ccp_email_account`, `ccp_email_alias`, #63)

- `ccp_email_domain`: `name` (Required, ForceNew) and `wait_for_verification`.
  Computed: `status`, `verified_at`, `dkim_generated_at`, `externally_managed`,
  `accounts_count`, `aliases_count`, `verification`, `dns_records` and
  `client_config`. A domain is created **on hold**: `verification` carries the
  record that blocks activation, and `dns_records` the `MX`, SPF, DKIM and DMARC
  lines expected in the public zone, each with the state observed there.
- `ccp_email_account`: `address` (Required, ForceNew) and `password` (Required,
  Sensitive, **write only**: changing it resets the mailbox password). Optional
  `quota_gb`, `enabled`, `enable_imap`, `enable_pop`, `comment`,
  `displayed_name`, `forward_enabled`, `forward_destination`, `forward_keep`.
  All of them are `Optional + Computed`: the platform's update route reads an
  omitted field as "leave it alone" and cannot un-set one, so removing an
  attribute keeps what is in place rather than recording a `null` the platform
  never applied. A quota in particular is changed, never released.
  Computed: `quota_bytes` (the billing basis), `usage_bytes`,
  `usage_updated_at`, `is_system_managed`, `send_as_any_address`,
  `send_as_pending`, `client_config`.
- `ccp_email_alias`: `address` (Required, ForceNew) and `destinations`
  (Required list), `wildcard`, `comment`. Declaring `*@domain` with
  `wildcard = false` is rejected at plan time: the two would be read
  differently by the platform and by the mail server.
- Data sources `ccp_email_domain`, `ccp_email_domains`, `ccp_email_accounts`
  and `ccp_email_aliases`. No password appears in any of them.

### Changed: isolated networks are documented, not refused (#64)

Since the platform preloads node images and serves name resolution from inside
the network, a `ccp_k8s_cluster` runs in an **isolated** subnet. The provider
carries no plan-time guard against it, and a regression test now keeps it that
way.

- `ccp_vnet.snat` (resource and data source) is documented as the one setting
  that distinguishes an isolated network: `true` reaches the internet and can
  carry a public address, `false` is isolated and **no public address can be
  attached** to anything in it.
- `docs/resources/k8s_cluster.md` gains an isolated-network example and states
  what it rules out (`apiserver_public_ip_id`, `ingress_public_ip_id`,
  `ingress_controller_scope = "external"`).

### Changed: version pins in examples and docs

All HCL examples, `README.md` and `docs/index.md` moved from `~> 5.0` to
`~> 6.3`. They had been left behind by the `v6.x` releases, so a copy-pasted
snippet pinned users to a line that does not contain these resources.

### Added: resource scheduler (`ccp_schedule`)

New `ccp_schedule` resource (and `ccp_schedule` data source) to define recurring
start/stop windows for a resource (VM, container, VM/container scale set, CCKS
node pool, or managed database instance). The target is powered off during the
weekly OFF windows and powered back on outside them: data and persistent storage
are preserved (the resource is stopped, not destroyed).

- Polymorphic target via `resource_type` + `resource_id` (both ForceNew).
- `windows`: required list of weekly OFF intervals
  `{ start_day, start_hour, end_day, end_hour }` (day `0`=Monday..`6`, whole
  hours `0..24`, wrap-around across Sunday→Monday supported).
- `timezone` (default `Europe/Paris`) and `enabled` (default `true`).
- Read-only `current_state` (`on`/`off`), `last_transition_at`,
  `estimated_monthly_fee_cents`.
- The API enforces anti-flapping rules (min 1 h per window, at most 2 cycles per
  day); the business `422` message is surfaced verbatim in the plan/apply
  diagnostics.

Additive, non-breaking. Released in v6.3.0.

## v5.5.0

### Added: disk sizing (`disk_gb` / `storage_gb`, #577)

Explicit disk sizing on create, plus grow-only in-place resize where the API
exposes a dedicated `resize-disk` endpoint:

- `ccp_container_instance.disk_gb` and `ccp_vm_instance.disk_gb` are now
  **Optional + Computed** (previously read-only, derived from `plan`).
  Omit to keep the plan's default disk size. **Mutable in place**: growing
  the value calls `POST /v1/containers/{id}/resize-disk` (or the VM
  equivalent) without recreating the resource. Shrinking is rejected by the
  provider with a diagnostic (the API and the underlying block storage do
  not support safe shrinking).
- `ccp_registry.storage_gb` (new attribute, Optional + Computed): the
  provisioned storage quota, distinct from the existing read-only
  `storage_used_gb` (actual blob usage). Mutable in place via
  `POST /v1/registries/{id}/resize-disk`, same grow-only semantics.
- `ccp_container_scale_set.disk_gb`, `ccp_vm_scale_set.disk_gb`,
  `ccp_k8s_node_pool.disk_gb`, and `ccp_k8s_cluster.initial_pool.disk_gb`
  (all new, Optional [+ Computed where the API echoes a value]): no
  dedicated resize endpoint exists for scale sets or node pools, so changing
  these forces replacement (ForceNew), consistent with how `plan`/`template`
  are already handled on those resources.

Fully additive and backward-compatible: omitting the new attributes
preserves the exact prior behavior (plan-derived default disk size).

```hcl
resource "ccp_vm_instance" "app" {
  name          = "app-server"
  region        = "RNN"
  plan          = "medium"
  template      = "ubuntu-24.04"
  vnet_id       = ccp_vnet.web.id
  root_password = var.vm_root_password
  disk_gb       = 120 # grows in place; shrinking is rejected
}
```

## v5.2.0

### Added: per-pool Kubernetes version (`k8s_version` on node pools)

Worker node pools can now pin their own Kubernetes version, independent of the
cluster control-plane version (`ccp_k8s_cluster.k8s_version`). Two surfaces:

- `ccp_k8s_node_pool` gains a `k8s_version` attribute: **Optional + Computed**
  (omit it to inherit the control-plane version; the effective version is read
  back into state, staying null when the pool inherits). It is **mutable**:
  changing it triggers a rolling upgrade of the pool's nodes (**NOT** ForceNew).
- `ccp_k8s_cluster.initial_pool` gains an optional `k8s_version` so the initial
  pool can pin a worker version at create (and adjust it in place).

The worker version must be `<=` the cluster control-plane version (the API
returns `422` otherwise). Additive, non-breaking: existing pools keep
inheriting the control-plane version.

```hcl
resource "ccp_k8s_node_pool" "legacy_workers" {
  cluster_id  = ccp_k8s_cluster.prod.id
  name        = "legacy-workers"
  plan        = "medium"
  replicas    = 2
  k8s_version = "v1.33.4" # must be <= the control-plane k8s_version
}
```

Client structs (`K8sNodePool`, `K8sNodePoolCreateRequest`,
`K8sNodePoolUpdateRequest`, `K8sInitialPool`) gain `K8sVersion *string`
(`k8s_version,omitempty`). Examples stay pinned `~> 5.0` (5.2.0 ∈ ~> 5.0).

## v5.1.0

### Added: `ccp_k8s_cluster.os_image` (node OS family)

The `ccp_k8s_cluster` resource gains an `os_image` attribute selecting the
operating-system family for the cluster nodes. Allowed values: `flatcar`
(default), `ubuntu`, `rocky9`. The attribute is **Optional + Computed +
ForceNew**: omit it to let the platform default to `flatcar` (the value is
read back into state), and changing it recreates the cluster (the node OS
cannot be swapped in place).

```hcl
resource "ccp_k8s_cluster" "ubuntu" {
  name            = "ubuntu-cluster"
  region          = "RNN"
  vpc_id          = ccp_vpc.main.id
  vnet_id         = ccp_vnet.workers.id
  k8s_version     = "v1.34.8"
  os_template_key = "kube-v1-34-8"
  os_image        = "ubuntu"
}
```

The `ccp_k8s_templates` data source now also exports an `os` field (the OS
family slug: `flatcar`, `ubuntu`, `rocky9`) on each template item.

Backend contract (`POST /v1/k8s/clusters` `os_image`, cluster GET/list
`os_image`, `GET /v1/k8s/templates` item `os`) is already live. Additive and
non-breaking: existing configurations keep running on `flatcar`. GitHub
issue #460.

## v5.0.0

### Removed (BREAKING): `ccp_windows_instance`

The `ccp_windows_instance` resource is **removed**. It targeted the legacy
`/v1/windows-instances` API (the dockur-based Windows stack), which no longer
exists on the platform: Windows VMs are now native QEMU VMs managed through
`ccp_vm_instance` (and `ccp_vm_scale_set`).

**Migration:** replace any `ccp_windows_instance` block with a `ccp_vm_instance`
using a Windows template (`win-*`) and the new `windows_license_consent`
attribute:

```hcl
resource "ccp_vm_instance" "win" {
  name                    = "win-app"
  region                  = "RNN"
  plan                    = "medium" # Windows requires medium or larger
  template                = "win-2022"
  vnet_id                 = ccp_vnet.web.id
  root_password           = var.win_admin_password # Administrator password
  windows_license_consent = true
}
```

### Added: Windows support on `ccp_vm_instance` / `ccp_vm_scale_set`

- `windows_license_consent` (Optional, Bool, Forces new resource): acknowledge
  that CETIC Cloud provides no Windows license. **Required `true`** when the
  template is a Windows system image (`win-*`) or a custom template captured
  from a Windows VM: the API returns HTTP 422 otherwise. Windows instances
  also require a `medium`+ plan and a strong administrator password (≥ 12 chars,
  ≥ 3 of: lowercase, uppercase, digit, symbol).
- `os_family` (Computed, String): `linux` or `windows`, derived from the
  template. Exposed on `ccp_vm_instance`, `ccp_vm_scale_set` and the
  `ccp_custom_template` data source.

### Changed

- `ccp_vm_scale_set` docs corrected to the real schema field names
  (`desired_instances` / `min_instances` / `max_instances`) and the
  hot VNet-change behaviour (no member recreation on VNet add/remove).

## v4.10.1

### Fixed: `ccp_vpn_gateway`: Create did not wait for the `active` state

The `Create` of `ccp_vpn_gateway` now polls until the gateway reaches
`active` before returning (then re-fetches the record). Until now it
returned while still `provisioning`, which caused two problems:

1. the dependent `ccp_vpn_peer` resources started too early and were
   rejected with `409: La gateway VPN n'est pas encore prête`;
2. the computed attributes `endpoint_host` / `endpoint_port` / `public_key` /
   `public_ip_address` (populated only at the end of provisioning) stayed
   null in the state after the first apply.

The polling decision is isolated in a pure function `classifyGatewayProvision`,
covered by a unit test. Provisioning timeout: 10 min.

## v4.10.0

### Added: `ccp_windows_instance` resource

Adds the `ccp_windows_instance` resource (Windows instances via dockur,
mandatory licence consent). Since the Windows API exposes no PATCH
endpoint, every user attribute is `ForceNew`. The `license_consent`
attribute must be `true` (CETIC Cloud provides no Windows licence);
otherwise `ModifyPlan` rejects the plan at planning time.

### Fixed: `ccp_vpc`: `terraform destroy` failed on a transient 409 "contains VNets"

The `Delete` of `ccp_vpc` now retries the `DELETE /v1/vpcs/{id}` call as
long as it receives a `409 Conflict` "Le VPC contient des VNets". During a
`terraform destroy`, each child VNet leaves the VPC list (404) as soon as it
moves to `deleting`, but the backend teardown (NAT GW NIC detach + IPAM + SDN
zone) that lifts the "has vnets" precondition on the VPC side finishes a
little later: the VPC `DELETE` then failed hard and forced a manual rerun of
the destroy. The DELETE is now retried for up to 120 s; a 409 that outlives
this budget (child really stuck) is surfaced verbatim, so it stays
actionable.

## [4.2.1]: unreleased

### Added: `X-CCP-Client: terraform` header on every API request

Every HTTP request sent by the provider now carries the
`X-CCP-Client: terraform` header. The platform uses it to classify the
origin of actions in its activity log **deterministically** (until now the
backend had to guess from the `terraform-provider-ccp/*` User-Agent, which
is still sent as well).

## [4.2.0]: 2026-06-02

### Added: `ccp_public_ip` data source can now look up an IP by `label`

The `ccp_public_ip` data source can now look up an IP by `label` (in addition
to `id` / `ip_address`). Provide exactly one of the three. Ambiguous labels
(matching more than one public IP) raise an explicit error directing you to use
`id` or `ip_address` instead.

## [4.1.4]: 2026-06-02

### Fixed: AppGW: Read used non-existent GET endpoints (HTTP 405)

The API only exposes **list** endpoints for AppGW sub-resources: there is no
single-entity GET. Three client functions called non-existent endpoints, breaking
`terraform plan`/`refresh` as soon as the resources existed in state:

- `GetAppGWTargetGroup` called `GET /target-groups/{id}` → **405**. Now lists and
  filters client-side (same pattern as listeners).
- `ListAppGWTargetGroupMembers` called `GET /target-groups/{id}/members` (does not
  exist). Members are embedded in the target-group list response, now resolved
  from there.
- `GetAppGWRoute` called `GET /routes/{id}` → **405**. Now lists and filters.

### Known gap (not fixed here)

- `PATCH /target-groups/{tg_id}/members/{member_id}` does not exist API-side:
  updating a member `weight`/`enabled` in place will fail with 405. Workaround:
  taint the member to force a replace. Tracked for a follow-up (either API endpoint
  or RequiresReplace on those attributes).

## [4.1.3]: 2026-06-02

### Fixed: `ccp_appgw_target_group_member`: "Provider produced inconsistent result after apply" (.target_group_id)

- Same class of bug as v4.1.2 (vpc_id), on the member resource: the API response
  (`AppgwTargetGroupMemberResponse`) does **not** include `target_group_id`, and the
  provider overwrote the configured value with an empty string after create/read.
- `applyToModel` now preserves the configured/known `target_group_id` when the API
  omits it. Regression test added.
- With this fix, the full AppGW chain (gateway → listeners → target groups → members
  → routes) applies cleanly end-to-end.

## [4.1.2]: 2026-06-02

### Fixed: `ccp_application_gateway`: "Provider produced inconsistent result after apply" (.vpc_id)

- The platform API response (`AppGwResponse`) does **not** include `vpc_id`. The provider
  unconditionally mapped that (absent) field onto the Terraform state, overwriting the
  configured value with an empty string: every `terraform apply` creating a gateway
  failed with *Provider produced inconsistent result after apply: .vpc_id was X, but now ""*
  (the gateway itself WAS created server-side).
- `applyToModel` now preserves the configured/known `vpc_id` when the API omits it.
- Test fixtures no longer fake a `vpc_id` in API responses (they now mirror the real
  contract), and a regression test covers the preserve-on-omit behaviour.

## [4.1.1]: 2026-06-02

### Fixed: `ccp_application_gateway.plan`: client-side validation removed

- The hardcoded `OneOf("small", "medium", "large")` validator on
  `ccp_application_gateway.plan` rejected every plan key the live API
  actually accepts (`appgw-small`, `appgw-medium`, `appgw-large`: DB-driven
  via `compute_plans`, kind=`appgw`). Net effect: **no application gateway
  could be created through Terraform at all** (client-side validation and
  server-side validation had an empty intersection).
- The client-side validator is removed entirely: plan keys are now validated
  **server-side only**, against the live plan catalog. Backoffice-defined
  plans are accepted without a provider release (same philosophy as
  containers / VMs since platform v1.7.0).
- Docs + example updated to use the canonical `appgw-*` keys.

## [4.1.0]: 2026-06-01

### Added: `ccp_public_ip` label + description

- **`ccp_public_ip.label`** (Optional, max 100 chars) and
  **`ccp_public_ip.description`** (Optional): client-facing annotations,
  mutable in-place via the backend PATCH endpoint (no detach / no replace).
- The `ccp_public_ip` **data source** now exposes `label` and `description`.
- Docs: allocating several IPs at once is done with Terraform's native
  `count` meta-argument (example added). The CLI (`cetic ip allocate
  --quantity`) and the `network/public-ip` module (variable `quantity`)
  wrap the same capability.

### Added: Let's Encrypt (ACME) on `ccp_load_balancer` + `ccp_appgw_listener`

- `ccp_load_balancer` listeners now support `protocol = "https"` with
  automatic Let's Encrypt certificates: `domain`, `acme_challenge`
  (`http01` | `dns01`), `acme_dns_provider`, `acme_dns_credentials`
  (sensitive), plus `health_check_enabled` / `health_check_path` and the
  computed `acme_status` / `acme_last_error`.
- `ccp_appgw_listener` now supports `acme_challenge`, `acme_dns_provider`,
  `acme_dns_credentials` (sensitive), without `acme_challenge` the backend
  never issues a certificate.
- New data source **`ccp_acme_dns_providers`**: catalog of supported
  DNS-01 providers and their credential fields.

### Fixed: `ccp_load_balancer` / `ccp_appgw_listener` schema corrections

The previous listener implementations were **non-functional** (they called
endpoints that do not exist and sent fields the API ignores), so these
corrections are shipped as fixes rather than a major bump:

- LB listeners are now sent in the initial `POST /v1/load-balancers` call
  (the API does not support adding listeners afterwards: any listener
  change now forces LB replacement). Backends remain reconcilable in-place.
- LB listener fields renamed/aligned: `frontend_port` → `listen_port`,
  algorithm values are `roundrobin` | `leastconn` | `source`.
- **Removed** `ccp_load_balancer` `listener.name` and `backend.scale_set_id`
  (never existed backend-side).
- **Removed** `ccp_appgw_listener.custom_domain` (silently ignored by the
  API: use `acme_challenge = "dns01"` for customer-owned domains).

## [0.22.0]: 2026-05-26

### Added: `ccp_k8s_cluster` data source

- **`data "ccp_k8s_cluster"`**: new data source to look up an existing
  CETIC Cloud Kubernetes (CCKS) cluster by `id` or by the unique
  `(name, region)` pair. Backfills the missing read-side counterpart of
  the `ccp_k8s_cluster` resource (every other resource in the provider
  already had one).
- Exposes every Computed field of the resource counterpart, including
  the v0.21.0 additions:
  - `tier`: `dev` / `prod` HA topology selector.
  - `proxy_secondary_vmid`, `proxy_secondary_node`, `proxy_vip_vnet`:
    read-only HA proxy fields (null for `tier = "dev"`).
- Lookup discriminator semantics match the rest of the provider:
  exactly one of `id` xor `(name + region)` must be set; conflicting
  combinations or no-match / multiple-match results raise an explicit
  diagnostic instead of silently picking a row.

### Changed

- All `~> 0.21.0` version pins in `README.md` and `docs/index.md`
  bumped to `~> 0.22.0`. New `docs/data-sources/k8s_cluster.md` with
  the standard `Example Usage` / `Argument Reference` /
  `Attributes Reference` sections and a side-by-side example for both
  lookup modes.

### Backend dependency

- No new CCP API dependency: the data source reuses
  `GET /v1/k8s/clusters` and `GET /v1/k8s/clusters/{id}`, both already
  consumed by the resource. Backward-compatible with any CCP API
  version that already supports the resource.

## [0.21.0]: 2026-05-26

### Added: CCKS HA tier (`dev` / `prod`)

- **`ccp_k8s_cluster.tier`**: new Optional+Computed attribute (default
  `"dev"`) controlling the topology of the apiserver frontend:
  - `dev`: single frontend (SPOF acceptable in dev/staging: current
    behaviour, preserved as the default for backward compatibility).
  - `prod`: 2 frontends (primary + secondary) with a floating address,
    providing HA at the frontend layer.

  Validators enforce `OneOf("dev", "prod")`. The attribute is immutable:
  changing the tier carries `RequiresReplace()` because the frontend
  topology is baked at provision time on the backend.
- **`ccp_k8s_cluster.proxy_secondary_vmid`** / **`proxy_secondary_node`**:
  new Computed (read-only) attributes (removed in v7.0.0).
- **`ccp_k8s_cluster.proxy_vip_vnet`**: new Computed (read-only) String
  attribute exposing the floating address shared between the two
  frontends. Null for `tier = "dev"`.

### Changed

- All `~> 0.20.0` version pins in `README.md` and `docs/index.md`
  bumped to `~> 0.21.0`. New HCL example added to
  `docs/resources/k8s_cluster.md` showcasing `tier = "prod"`.

### Backend dependency

- Requires CCP API ≥ v2.6.9 (`tenant_k8s_clusters.tier` SAEnum +
  `proxy_secondary_*` + `proxy_vip_vnet` exposed on `GET /v1/k8s/clusters/{id}`).

## [0.20.0]: 2026-05-23

### Added: SSH key scope (visibility levels)

- **`ccp_ssh_key.scope`**: new Optional+Computed attribute (default
  `"user"`) controlling who can see an SSH key once it is registered:
  - `user`: visible only to its creator, survives org switches.
    Any organisation member can create.
  - `org`: visible inside the currently active organization only.
    Org `admin`+ or `owner` required to create.
  - `tenant`: visible across every org of the tenant and every invited
    member. Tenant `owner` only.

  Validators enforce `OneOf("user", "org", "tenant")`. The attribute is
  immutable: changing the scope carries `RequiresReplace()` because the
  CETIC Cloud API has no PATCH endpoint for SSH keys.
- **`ccp_ssh_key.created_by_tenant_id`**: new Computed (read-only)
  attribute exposing the UUID of the tenant the key was created from.
  Null on legacy keys predating the scoping migration.

### Changed

- All `~> 0.19.0` version pins in `README.md` and `docs/index.md`
  bumped to `~> 0.20.0`. New HCL examples added to
  `docs/resources/ssh_key.md` for `scope = "org"` and `scope = "tenant"`.
- `internal/client/types.go::SSHKey` gains `Scope string` and
  `CreatedByTenantID string` fields with `omitempty` JSON tags;
  `SSHKeyCreateRequest` gains an optional `Scope string` (omitted when
  empty so the API default applies: keeps the wire format backwards
  compatible).

### Notes

- Pairs with the backend migration that adds
  `ssh_keys.scope ENUM('user','org','tenant') NOT NULL DEFAULT 'user'`
  and `ssh_keys.created_by_tenant_id UUID NULL`.
- Backward-compatible: existing HCL with no `scope` declaration keeps
  working: Terraform materialises the default `"user"` into state on
  the next apply. No drift, no destroy/recreate of existing keys.
- The TF Modules repo will bump its provider constraint to `>= 0.20.0`
  in its next release.

## [0.19.0]: 2026-05-21

### Added: AppGW route `strip_prefix`

- **`ccp_appgw_route.strip_prefix`**: new Optional+Computed attribute
  (default `false`). When `true` and `path_match` is non-empty in
  `prefix`/`exact` mode, the gateway strips the `path_match` prefix from
  the request URL before forwarding to the backend. E.g. with
  `path_match = "/web-app"` and `strip_prefix = true`, an incoming
  request to `/web-app/foo` reaches the backend as `/foo`. Ignored when
  `path_match` is empty or when `path_match_type = "regex"`.
- `internal/client/appgw_types.go::AppGWRoute` gains a `StripPrefix bool`
  field; `AppGWRouteCreateRequest` / `AppGWRouteUpdateRequest` gain an
  optional `StripPrefix *bool` (omitted when nil so the API default
  applies / a PATCH leaves the value untouched).

### Changed

- All `~> 0.18.0` version pins in `README.md` and `docs/index.md` bumped
  to `~> 0.19.0`. New HCL example added to `docs/resources/appgw_route.md`
  illustrating `strip_prefix = true`.

### Notes

- Pairs with the backend migration 171 (CCP) that adds
  `appgw_routes.strip_prefix BOOLEAN NOT NULL DEFAULT FALSE`.
- The TF Modules repo bumps its provider constraint to `>= 0.19.0` and
  exposes `strip_prefix` on `modules/atomic/appgw-route` plus the route
  schema of `modules/managed/application-gateway` and
  `modules/exposure/web-app-with-appgw`.

## [0.18.0]: 2026-05-20

### Added: Load Balancer plan tiers

- **`ccp_load_balancer.plan`**: new Optional+Computed attribute (default
  `"small"`) that controls the capacity of the LB instance pair. Three
  tiers are exposed by the platform's pricing families v3:
  - `small`: 1 vCPU / 512 MB: 4.99 €/month (default, current behaviour)
  - `medium`: 2 vCPU /   1 GB: 11.99 €/month
  - `large`: 4 vCPU /   2 GB: 27.99 €/month

  Validators enforce `OneOf("small", "medium", "large")`. The attribute is
  immutable: changing the plan carries `RequiresReplace()` since the
  platform does not support in-place resizing of the LB pair (would
  require a rebuild). Existing load balancers with no explicit `plan`
  in HCL continue to default to `small`, matching the API default: no
  drift, no breaking change.

### Changed

- All `~> 0.16.0` / `~> 0.17.0` version pins in `README.md`, `docs/index.md`
  and `examples/loadbalancer/main.tf` bumped to `~> 0.18.0`. The
  `ccp_load_balancer` example now sets `plan = "medium"` to demonstrate
  the new attribute.
- `internal/client/types.go::LoadBalancer` gains a `Plan string` field;
  `LoadBalancerCreateRequest` gains an optional `Plan string` (omitted
  when empty so the API default applies).

### Notes

- This release pairs with the backend pricing-families-v3 work (LB
  `compute_plans` + monthly pricing rows for the three tiers).
- The TF Modules repo bumps its provider constraint to `>= 0.18.0` and
  surfaces a new `plan` variable on `modules/exposure/load-balancer`
  (cf. modules `v0.12.0`).

## [0.17.0]: 2026-05-17

### Added: Support plans

- **`ccp_support_subscription`** resource: singleton-per-tenant
  managing the current support plan (Create = `POST /v1/support/subscribe`,
  Delete = `POST /v1/support/unsubscribe` which downgrades to the
  baseline). Read reflects whatever subscription is currently active
  on the tenant. Cf. CCP backend wave C6.
- **`ccp_support_plan`** data source: exposes `display_name`,
  `price_eur_month{,_cents}`, `sla_first_response_hours`,
  `sla_resolution_hours`, `max_priority`, `channels`, `is_default`,
  `is_active`, `features` for any of the published plans.

## [0.16.0]: 2026-05-16

### Added: Billing v2

- `ccp_pricing` data source for the live tariff catalog (`compute_plans`,
  `db_plans`, public IPs, storage, network egress, …): single round-trip,
  no hard-coded prices in HCL.
- `ccp_promo_codes_available` data source listing promo codes the caller
  is eligible for.
- `ccp_budget` resource: monthly cap in cents + alert thresholds + hard
  stop at 100%.
- `ccp_commit` resource: yearly / monthly engagement with the platform's
  discount tiers (-10% monthly, -20% yearly).

## [0.15.0]: 2026-05-16

### Added: Application Gateway L7 polish

- **`ccp_application_gateway.public_ip_status`**: new Computed attribute
  exposing the lifecycle of the public IP attachment (`allocated` |
  `attaching` | `attached` | `detaching` | `error`, null when no IP is
  attached). Mirrors the standard `public_ip_status` helper already
  shipped on `ccp_load_balancer`, `ccp_vm_instance` and
  `ccp_container_instance` (cf. the platform `public_ip` UX convention,
  2026-05-02). The provider polls this field during apply so attach /
  detach blocks until the asynchronous IPaaS pipeline has converged.
- **`ccp_application_gateway.public_ip_address`**: new Computed
  attribute mirroring the IPv4 string currently bound to the gateway.
  Saves users a `data "ccp_public_ip"` round-trip when they just need
  the address for an output / DNS record.
- **Data source `ccp_application_gateway`**: same two attributes
  surfaced for read-only lookups.

### Fixed

- **`ccp_appgw_route.basic_auth_user.user`**: renamed nested block
  attribute from `username` to `user` and aligned the JSON wire payload
  with the backend Pydantic schema (`AppgwBasicAuthUser.user`). The
  previous `"username"` key was silently dropped by Pydantic
  (`extra=ignore`), the required `user` field was missing, and every
  `POST /v1/app-gateways/{id}/routes` carrying `basic_auth_users`
  would have returned 422. **Breaking change for HCL** that declared
  `basic_auth_user { username = ... }`: rename the attribute to
  `user` and re-apply. No state migration needed: the platform never
  stores plaintext (only `basic_auth_secret_ref`), so re-applying the
  same user/password pair is a no-op server-side.
- **`AppGwStatus` enum**: removed the `updating` value from
  `internal/client/appgw_types.go`. The backend pipeline was
  reworked in v1.8.x to apply PATCHes in place and keep the row
  `active` throughout. No Go code branched on `AppGWStatusUpdating`
  but the constant and doc strings (`status`: "creating | active |
  updating | error | deleting") implied otherwise. Now aligned with
  the backend `AppGwStatus` literal: `creating | active | error |
  deleting`. The `pollUntilReady` loop continues to wait through
  transient intermediate values regardless.

### Changed

- `basic_auth_user` semantics clarified in the resource docs: omitting
  the block on update preserves the existing configuration; passing an
  empty list explicitly clears it. The backend
  `_resolve_basic_auth_ref` helper already implements those three
  cases: the docs now match.
- Added wire-format guards in
  `internal/resources/appgwroute/appgwroute_test.go::TestCreateRoute_SendsAllFields`
  to assert `"user":"admin"` is on the wire and the legacy `username`
  key never leaks back in (regression guard against the JSON-tag bug
  fixed above).

### Notes

- The provider audit also surfaced a mismatch on `ccp_appgw_listener`:
  the Go schema exposes `custom_domain` but the backend
  `AppgwListenerCreate` schema has no such field, while ACME-related
  fields (`acme_challenge`, `acme_dns_provider`,
  `acme_dns_credentials`) supported by the backend are not yet
  represented. Tracked as a separate gap: out of scope for this
  release since it touches the immutable listener identity surface
  and warrants its own design pass (Sensitive nested attribute for
  the DNS credentials, `acme_status` polling, dropdown of providers
  surfaced via `GET /v1/appgw/acme-dns-providers`).

## [0.14.0]: 2026-05-15

### Added: Application Gateway v1 (L7)

- **`ccp_application_gateway`** resource: manages a CETIC Cloud
  Application Gateway (`ccp-appgw`), an L7 HTTP/HTTPS reverse proxy with
  TLS termination, SNI multi-cert, rate limiting, IP allow/deny and WAF
  presets. Each gateway is a highly available pair with a floating
  virtual IP and automatic failover. `region` / `vpc_id` / `vnet_id`
  are immutable; `plan`, public IP attachment, `force_https`, HSTS
  settings, global rate limit and CIDR allow/deny lists are mutable in
  place. The provider polls until status reaches `active` (typically
  3-5 minutes for the initial create).
- **`ccp_appgw_listener`** resource: one hostname + Let's Encrypt cert
  per listener. `hostname` and `custom_domain` are immutable (force
  replacement) to avoid leaving stale certs lying around.
- **`ccp_appgw_target_group`** resource: a backend pool with
  load-balancing algorithm (`roundrobin` / `leastconn` / `source`) and
  L7 health-check configuration. Cookie-based sticky sessions supported
  via `sticky_enabled` / `sticky_cookie_name`.
- **`ccp_appgw_target_group_member`** resource: a single backend
  inside a target group. Exactly one of `container_id`,
  `vm_instance_id` or `target_ip` must be set, enforced at plan-time
  via `ValidateConfig` (early-returns on Unknown to avoid spurious
  errors during `terraform validate`).
- **`ccp_appgw_route`** resource: one L7 routing rule (path + headers
  + methods → target group) with per-route policies: rate limit,
  IP allow/deny, CORS, basic auth (`basic_auth_user.password` is
  Sensitive), WAF preset (`off` / `permissive` / `strict`), request
  and response header injection. Routes are evaluated in ascending
  `priority` order: the first match wins.
- **`ccp_application_gateway`** data source: look up an existing
  gateway by `id` or by `(name, region)`. Returns the full gateway
  plus a read-only summary of attached listeners / target groups /
  routes for inventory queries.

### Notes

- The 5 resources are split (rather than nesting listeners and routes
  inside the gateway) to keep per-route HCL edits idempotent: a
  rate-limit tweak on `ccp_appgw_route.api_v1` PATCHes that one row
  without re-validating the entire gateway.
- `basic_auth_user` is a nested block of `{username, password}`:
  passwords are hashed server-side into a Secret Manager entry
  (`basic_auth_secret_ref`). After `terraform import`, the
  `basic_auth_user` blocks are empty in state; re-running `terraform
  apply` with the expected users reconciles.
- Anti-pattern guard rails from `CLAUDE.md` were respected:
  no `ModifyPlan` on `Required` attributes; FKs (`appgw_id`,
  `listener_id`, `target_group_id`) carry `RequiresReplace`; nested
  block helpers (`applyToModel`) preserve plan-side intent for fields
  the API never echoes back (passwords).

## [0.13.0]: 2026-05-13

### Added: Secret Manager v1

- **`ccp_secret`** resource: manages an encrypted key/value blob in the
  CETIC Cloud Secret Manager. `data` is `Sensitive` and persisted in the
  Terraform state (the API never re-emits plaintext outside the
  audit-logged reveal endpoint, so drift on `data` is **not** detected by
  the provider). `name` is immutable (force replacement); `description`
  and `tags` are mutable in place via `PATCH`; changing `data` triggers
  a server-side rotation (`POST /v1/secrets/{id}/rotate`) and bumps the
  `version` counter. Secrets are K8s-type agnostic: the type is
  specified in the `CCPSecret` CRD when syncing to K8s.
- **`ccp_secret`** data source: looks up secret metadata by `id` or
  `name`. **Never returns plaintext `data`**: data sources never reveal
  secrets on this platform.

### Changed

- Unified `tags` attribute (was `labels` map) to align with other
  resources (`ccp_object_bucket`, `ccp_vm_instance`, `ccp_block_volume`,
  …). Tags are now a `list(string)` (e.g. `["env:prod", "team:platform"]`)
  rather than a `map(string)`.

## [0.11.1]: 2026-05-12

### Fixed

- **`ccp_registry` ValidateConfig**: the `at least one exposure must be
  enabled` check fired spuriously during `terraform validate` of any
  consumer (modules, landing-zones) that omitted `expose_public` /
  `expose_private` to take the defaults. Both attributes are
  Optional+Computed with `booldefault.StaticBool(...)`: at validate-time
  (before PlanModifiers apply), the framework surfaces them as Unknown.
  The validator now skips when either value is Null or Unknown; plan-time
  enforcement (resource logic) and the API CHECK constraint remain in
  place. Affects callers of `cetic-cloud-terraform-modules` v0.5.0+.

## [0.11.0]: 2026-05-11

### Added: IAM Roles v1

- **`ccp_iam_role`** resource: manages a custom IAM role with an
  AWS-style policy document. `policy_document_json` accepts any JSON
  produced by the `ccp_iam_policy_document` data source or hand-rolled.
  Computed `is_built_in` (always `false` for resource-managed roles) and
  `policy_hash` (SHA-256 canonicalized: used for drift detection across
  re-applies). Mutable in place: `name`, `description`, `policy_document_json`.
- **`ccp_iam_role_assignment`** resource: attaches a role to a
  principal (`org_member`, `api_key`, `service_account`, `ccks_workload`).
  All attributes force replacement (revoke + reassign for changes).
  Optional `expires_at` (ISO 8601) auto-revokes after the deadline.
- **`ccp_service_account`** resource: machine identity with rotating
  token. `token` returned ONCE at Create (Sensitive, captured into state
  and explicitly preserved by Read). Same pattern as `ccp_api_key.token`
  and `ccp_registry_user.password`. To rotate, taint the resource.

### Added: data sources

- **`ccp_iam_role`**: look up an existing role by `id` or by `(name,
  built_in)`. Built-ins (`AdminAll`, `ReadOnlyAll`, `Member`,
  `RegistryAdmin`, `RegistryReader`, `BucketReader`, `BucketWriter`,
  `K8sViewer`, `BillingReader`, `NetworkAdmin`) are looked up via
  `built_in = true`.
- **`ccp_iam_policy_document`**: AWS-style helper that transforms
  repeatable `statement {}` blocks (with `effect`, `actions`,
  `resources`, optional `condition` and `sid`) into a canonicalized
  JSON string ready to pass to `ccp_iam_role.policy_document_json`. Pure
  HCL→JSON transformation, no API call.

### Added: internals

- New `internal/client/iam.go` + `iam_types.go` covering the 13
  `/v1/iam/*` endpoints (roles CRUD, role assignments CRUD, principals
  effective-permissions, simulate, resources/actions catalogs).
- New `internal/client/serviceaccount.go` + types for the 6
  `/v1/service-accounts/*` endpoints (CRUD + rotate).
- New `internal/iamarn` package: Go port of the API ARN parser/matcher
  (`apps/api/app/services/iam_arn.py`). 75 cases of the Python test
  suite re-implemented in Go (`iamarn_test.go`) for parity. Use this
  package for any pattern validation client-side.

### Changed

- All `~> 0.10.0` version pins in README, docs/index.md, and examples
  bumped to `~> 0.11.0`.

### Notes

- **Cohabitation with legacy RBAC**: `owner` / `admin` / `member` /
  `viewer` org-member roles continue to work without explicit IAM
  assignments (short-circuit in the API's `require_permission`). IAM
  assignments add fine-grained permissions on top.
- **Cross-tenant isolation**: `ccp_iam_role` policy documents may only
  reference ARNs from the caller's tenant or wildcard `*`. The API
  rejects any cross-tenant ARN at Create/Update time.
- **Self-elevation interdiction**: custom roles cannot contain
  `iam:AttachRole`, `iam:CreateRole`, `iam:UpdateRole`, `iam:DeleteRole`,
  `iam:DetachRole` actions. Only `iam:Get*`, `iam:List*`,
  `iam:Simulate*`, `iam:GetEffectivePermissions` are allowed in custom
  roles. The built-in `AdminAll` is the only role with full `iam:*`.

## [0.10.0]: 2026-05-09

### Added: CETIC Container Registry (CCR, Phase 6)

- **`ccp_registry`** resource: manages a per-tenant Distribution-based
  registry. Supports both `public` (HTTP-01 Let's Encrypt) and `private`
  (DNS-01) exposure modes. Provisioning is asynchronous; the
  provider polls until the registry reaches `active` status with a 20 min
  budget (DNS-01 propagation can stretch a few minutes past TLS issuance).
  - One-shot `admin_password` returned by Create: captured into state,
    never re-emitted by the API. Same pattern as `ccp_api_key.token`. To
    rotate, taint the resource.
  - Mutable in place: `name`, `gc_schedule_cron`, `image_tag`, `tags`,
    `public_ip_id` (attach/detach via dedicated endpoints).
  - `image_tag` is `Optional + Computed` with `UseStateForUnknown`:
    omitting it lets the platform default propagate (currently `2.8`)
    without diff drift on subsequent applies.
- **`ccp_registry_user`** resource: non-admin users for `docker login`.
  `password` is delivered ONCE at Create() and explicitly preserved during
  Read() (the API never re-emits it). All attributes force replacement;
  rotate password by tainting.
- **`ccp_registry_acl`** resource: grants users `pull`/`push`/`*` actions
  on a `repo_pattern`. Update is supported in place (PATCH).
- **`ccp_registry`** data source: look up an existing registry by `id`
  or by `(name, region)`.

### Added: internals

- New `internal/client/registry.go` + `registry_types.go` covering the 14
  `/v1/registries/*` methods.
- New `internal/client/testutil` package: the first shared test helper of
  the repo, providing `NewTestServer(t, Routes)` for unit tests against a
  mocked HTTP backend. Supports stateful BodyFn fixtures, request
  recording, and pending-route tracking.
- First `*_test.go` files of the repo, exercising the four new
  resources/data source against `httptest.Server`. Will serve as the
  template for back-filling tests on existing resources.

### Changed

- README and `docs/index.md` examples now reference `version = "~> 0.10.0"`.
- `docs/ADDING_RESOURCE.md` backlog: registry trio marked implemented.

### Notes

- Workload identity for in-cluster pulls (CCKS) is **not** exposed via
  Terraform: it is handled transparently by the cluster-agent through
  SA-token exchange against `/v1/auth/ccks-registry-exchange`.
- Custom domain support is backlogged: v1 only exposes `<slug>.cloud.cetic-group.com`.

[0.10.0]: https://github.com/cetic-group/terraform-provider-cetic-cloud-platform/releases/tag/v0.10.0
