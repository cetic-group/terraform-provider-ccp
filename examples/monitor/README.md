# `examples/monitor` — CCP Monitor, agentless metrics

Routes the platform metrics of a VM and of a managed PostgreSQL database to
a CCP Monitor workspace:

- A `ccp_monitor_workspace` with a 90-day metrics retention and a daily cap
  of 20 € on ingestion.
- Two `ccp_monitor_diagnostic_setting`: the VM (`resource_type = "vm"`) and
  the PostgreSQL instance (`resource_type = "database"`). Any database engine
  (MariaDB, Valkey, FerretDB) is connected the same way.

## Usage

```bash
export CCP_API_KEY="ccp_live_..."

terraform init
terraform apply \
  -var vm_id=<uuid of the VM> \
  -var pg_instance_id=<uuid of the PostgreSQL instance>
```

The VM and the database must be running in the workspace's region. The
collection starts within a minute of the apply: run `terraform refresh` to
see `collection_status` move from `activating` to `active`.

`terraform destroy` disconnects both resources (the data already written
stays until the workspace is gone) and starts the deletion of the
workspace, which the platform completes in the background over several
hours.
