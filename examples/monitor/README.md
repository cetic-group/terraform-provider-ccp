# `examples/monitor` — CCP Monitor, agentless metrics

Routes the platform metrics of a VM, of a managed PostgreSQL database and of
a bastion to a CCP Monitor workspace, and connects a managed Kubernetes
cluster:

- A `ccp_monitor_workspace` with a 90-day metrics retention and a daily cap
  of 20 € on ingestion.
- Three `ccp_monitor_diagnostic_setting`: the VM (`resource_type = "vm"`),
  the PostgreSQL instance (`resource_type = "database"`) and the bastion
  (`resource_type = "bastion"`, its sessions and its audit log). Any database
  engine (MariaDB, Valkey, FerretDB) is connected the same way, and so are a
  VPN gateway, a registry, a load balancer and an application gateway
  (`vpn_gateway`, `registry`, `load_balancer`, `application_gateway`).
- A `ccp_monitor_k8s_collector` on the Kubernetes cluster.

## Usage

```bash
export CCP_API_KEY="ccp_live_..."

terraform init
terraform apply \
  -var vm_id=<uuid of the VM> \
  -var pg_instance_id=<uuid of the PostgreSQL instance> \
  -var bastion_id=<uuid of the bastion> \
  -var cluster_id=<uuid of the Kubernetes cluster>
```

The VM, the database and the bastion must be in the workspace's region and
ready (the VM running or stopped, the bastion `active`). The collection
starts within a minute of the apply: run `terraform refresh` to see
`collection_status` move from `activating` to `active`.

`terraform destroy` disconnects the resources (the data already written
stays until the workspace is gone) and starts the deletion of the
workspace, which the platform completes in the background over several
hours.
