# `examples/monitor-ingestion-key` — CCP Monitor, a key to send data

Creates a key that sends metrics, logs and traces to a CCP Monitor workspace,
and rotates it at the first apply run more than 90 days after the last one.

```bash
export CCP_API_KEY="ccp_live_..."

terraform init
terraform apply -var workspace_id=<uuid>
terraform output -raw token
```

The token is stored in the Terraform state: keep the state in a private,
encrypted backend. A rotation stops the former token from working within 30
seconds: give the new one to the application right away.
