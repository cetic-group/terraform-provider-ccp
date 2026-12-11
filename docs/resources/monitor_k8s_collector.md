---
page_title: "ccp_monitor_k8s_collector Resource - ccp"
subcategory: "Monitor"
description: |-
  Connects a managed Kubernetes cluster to a CCP Monitor workspace.
---

# ccp_monitor_k8s_collector (Resource)

Connects a managed Kubernetes cluster to a `ccp_monitor_workspace`. The
platform installs an OpenTelemetry collector in the cluster, in the
`ccp-monitor` namespace, and keeps it up to date. It sends the chosen signals
to the workspace, billed like any other ingestion, within its daily cap.

A cluster feeds **one workspace at most**. A cluster already connected, from
the console for example, is refused at creation: [import](#import) it. Do not
connect it from elsewhere during an apply: the last request wins.

## Example Usage

```hcl
resource "ccp_monitor_workspace" "main" {
  name   = "observability"
  region = "RNN"
}

resource "ccp_monitor_k8s_collector" "main" {
  workspace_id = ccp_monitor_workspace.main.id
  cluster_id   = ccp_k8s_cluster.main.id
  signals      = ["metrics", "logs", "traces"]
}
```

## Argument Reference

- `cluster_id` - (Required, Forces new resource) UUID of the
  `ccp_k8s_cluster`, which must be ready.
- `workspace_id` - (Required) UUID of the `ccp_monitor_workspace`, which must
  be `active` and in the region of the cluster. Changing it moves the cluster
  in place: the data already written stays in the former workspace.
- `signals` - (Required) Signals collected, at least one of:
  - `metrics` and `logs`: collected on every node of the cluster, except the
    logs of the platform's own namespaces (`kube-system`, `cilium-system` and
    `ccp-cloud-system`);
  - `traces`: received from your applications only.

  Your applications can send any of the chosen signals to the endpoints below.

The API key needs the right to update the cluster (`k8s:UpdateCluster`), to
read it (`k8s:GetCluster`) and to connect a source to the workspace
(`monitor:ConnectSource`).

## Attributes Reference

In addition to all arguments above, the following attributes are exported:

- `id` - UUID of the cluster.
- `status` - `installing`, `active` or `error`.
- `error_code` - Stable code of the failure, otherwise null.
- `error_message` - Reason of the failure, otherwise null.
- `in_cluster_endpoint_grpc` - OTLP/gRPC address of the collector, for the
  applications of the cluster.
- `in_cluster_endpoint_http` - OTLP/HTTP address of the collector, for the
  applications of the cluster.
- `created_at` - RFC 3339 time of the connection.

Terraform does not wait for the installation: right after the creation
`status` is `installing`. It is updated at a later refresh.

Destroying the resource stops the ingestion within a minute; the collector is then
removed from the cluster in the background. Connecting the same cluster again
in the meantime waits for the end of the removal, for at most 15 minutes. The
data already written stays in the workspace for its retention.

## Import

Connected clusters can be imported using the UUID of the cluster:

```
terraform import ccp_monitor_k8s_collector.main <cluster_id>
```
