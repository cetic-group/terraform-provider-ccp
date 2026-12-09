---
page_title: "ccp_monitor_action_group Resource - ccp"
subcategory: "Monitor"
description: |-
  CCP Monitor action group — the receivers (CCP e-mail, signed webhook, Slack, Microsoft Teams) notified by the alert rules of a workspace.
---

# ccp_monitor_action_group (Resource)

Manages a CCP Monitor **action group**: a named list of receivers notified
when an alert rule of the same workspace fires or resolves. Alert rules point
at action groups through `action_group_ids`.

Receiver types (`type`):

- **`email`** — a CCP e-mail to **any address**, organization member or not
  (on-call, mailing list, contractor). Only the address of a **disabled**
  member of the organization is refused, when saved and again at each
  sending. Emails to addresses outside the organization are capped at 30 per
  hour and per organization; removing a member also removes their address
  from the action groups.
- **`webhook`** — a signed `POST` to your HTTPS endpoint (see
  [Verifying webhook signatures](#verifying-webhook-signatures)).
- **`slack`** — a Slack incoming webhook (`https://hooks.slack.com/…`).
- **`teams`** — a Microsoft Teams webhook or Workflow (host ending in
  `.webhook.office.com`, `.logic.azure.com` or `.powerplatform.com`).

Limits: 20 action groups per workspace, 10 receivers per group. Notifications
are capped (60 per workspace and per sliding hour by default); beyond, events are
recorded as `throttled` and nothing is sent.

~> **Depends on a CCP Monitor workspace.** `workspace_id` is the UUID of an
existing workspace (console or CLI). The provider does not manage workspaces
yet.

~> **Receiver URLs are write-only.** The platform stores them encrypted and
never returns them: the API only gives `url_hint` (`https://host/…`). The
provider keeps the configured URL in state (sensitive) and reports drift only
when `url_hint` no longer matches it — a URL changed outside Terraform on the
**same host** is not detected.

~> **`signing_secret` is returned once, at creation**, and kept in state
(sensitive). It is null after `terraform import`. Rotating it is done from
the console, the API (`rotate-secret`) or the CLI (`cetic monitor alert
action-group rotate-secret`), not by this resource — and the provider cannot
see it: after a rotation made outside Terraform, `signing_secret` in state is
**stale** (the old secret) until the resource is replaced. Read the new secret
where the rotation was made, and do not verify signatures with the value from
state.

## Example Usage

```hcl
resource "ccp_monitor_action_group" "oncall" {
  workspace_id = var.monitor_workspace_id
  name         = "On-call"
  description  = "Platform team on-call"

  receivers = [
    { type = "email", address = "ops@example.com" },
    { type = "webhook", url = var.webhook_url },
    { type = "slack", url = var.slack_webhook_url },
  ]
}

output "webhook_signing_secret" {
  value     = ccp_monitor_action_group.oncall.signing_secret
  sensitive = true
}
```

## Argument Reference

### Required

- `workspace_id` - (Required, ForceNew) UUID of the CCP Monitor workspace.
  Changing forces replacement.
- `name` - (Required) Name, unique within the workspace (1 to 100
  characters).
- `receivers` - (Required) List of 1 to 10 receivers. An update replaces the
  whole list and sends every URL again. See [below](#receivers).

### Optional

- `description` - (Optional) Free text, at most 1000 characters. Removing it
  from the configuration keeps the current value: set `""` to clear it.

### `receivers`

- `type` - (Required) `email`, `webhook`, `slack` or `teams`.
- `address` - (Optional) `email` only, required for it: any email address,
  except that of a disabled member of the organization.
- `url` - (Optional, Sensitive) `webhook`, `slack` and `teams` only, required
  for them: HTTPS URL, port 443 or 8443, without credentials or fragment, at
  most 2048 characters. Slack: host `hooks.slack.com`. Teams: host ending in
  `.webhook.office.com`, `.logic.azure.com` or `.powerplatform.com`.

At each sending the platform resolves the host and refuses to connect when
one of its addresses is not public (private, loopback, link-local, …);
redirects are not followed.

## Attributes Reference

- `id` - UUID of the action group.
- `url_hint` - (in each receiver) Shortened URL returned by the API.
- `signing_secret` - (Sensitive) HMAC secret (`ccpwh_…`) of the webhook
  notifications of this group. Null after import.
- `rule_count` - Number of alert rules referencing the group.
- `created_at` - Creation timestamp (RFC 3339).
- `updated_at` - Last update timestamp (RFC 3339).

## Verifying webhook signatures

Each webhook notification is a `POST` with `Content-Type: application/json`,
`User-Agent: CCP-Monitor/1` and the headers:

- `X-CCP-Event-Id` — UUID of the event;
- `X-CCP-Timestamp` — Unix time, in seconds;
- `X-CCP-Signature` — `v1=<hex>`, where `<hex>` is
  HMAC-SHA256(`signing_secret`, `"<timestamp>.<raw body>"`).

Recompute the signature on the **raw** body (before any JSON parsing),
compare it in constant time and refuse a timestamp more than 5 minutes away:

```python
import hashlib, hmac, time

def verify(secret: str, headers: dict, raw_body: bytes) -> bool:
    ts = headers["X-CCP-Timestamp"]
    if abs(time.time() - int(ts)) > 300:
        return False
    expected = hmac.new(secret.encode(), ts.encode() + b"." + raw_body,
                        hashlib.sha256).hexdigest()
    return hmac.compare_digest("v1=" + expected, headers["X-CCP-Signature"])
```

The body carries `version`, `event_id`, `kind` (`alert` or `test`),
`status` (`firing` or `resolved`), `workspace`, `rule`, `alerts` (at most 20),
`truncated_alerts` and `console_url`.

## Import

Action groups are imported with `<workspace_id>/<action_group_id>`:

```
terraform import ccp_monitor_action_group.oncall <workspace_id>/<action_group_id>
```

The API returns neither the receiver URLs nor the signing secret: after
import `url` and `signing_secret` are null. The next apply sends the URLs of
the configuration again (in-place update); `signing_secret` stays null.
