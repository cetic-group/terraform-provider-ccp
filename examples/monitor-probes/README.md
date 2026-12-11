# `examples/monitor-probes` — CCP Monitor, watched addresses

Watches a public web site from the Internet, and a private TCP port from the
inside of its VPC (`scope = "private"`).

```bash
export CCP_API_KEY="ccp_live_..."

terraform init
terraform apply -var workspace_id=<uuid> -var vpc_id=<uuid> -var private_target=10.0.1.12:5432
```

The first private address of a VPC creates a billed tester in it, within a few
minutes: run `terraform apply -refresh-only` until `tester_ips` is filled, and
allow these addresses in your firewall.
