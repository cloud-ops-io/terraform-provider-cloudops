---
page_title: "cloudops_load_balancer Resource - terraform-provider-cloudops"
subcategory: "Load Balancing"
description: |-
  An HAProxy load balancer instance provisioned on one of your tenant's bare-metal servers.
---

# cloudops_load_balancer (Resource)

An HAProxy load balancer instance provisioned on one of your tenant's bare-metal
servers. The load balancer itself only carries the instance-level settings; manage
frontends and backends with the `cloudops_lb_listener`, `cloudops_lb_backend_pool`,
`cloudops_lb_target`, and `cloudops_lb_rule` sub-resources.

Provisioning is **asynchronous**: the API returns immediately with `status = "pending"`
and the provider polls until the platform reports `active` (or errors on `error`,
surfacing the provisioning job's failure output).

Listener, pool, target and rule changes are applied to the running HAProxy as part of
`terraform apply`. See "Changes go live" under Caveats.

## Example Usage

```hcl
resource "cloudops_load_balancer" "web" {
  name      = "web-lb"
  server_id = cloudops_server.edge1.id
  lb_type   = "external"

  description = "Public entry point for the web tier"
}

resource "cloudops_lb_backend_pool" "web" {
  lb_id = cloudops_load_balancer.web.id
  name  = "web-servers"
}

resource "cloudops_lb_listener" "http" {
  lb_id           = cloudops_load_balancer.web.id
  name            = "http"
  port            = 80
  protocol        = "HTTP"
  default_pool_id = cloudops_lb_backend_pool.web.id
}

output "web_lb_address" {
  value = cloudops_load_balancer.web.bind_address
}
```

## Argument Reference

- `name` (String, Required, **Forces replacement**) Load balancer name
  (`^[a-zA-Z0-9_-]+$`, unique per tenant among non-deleted load balancers). There is
  no rename path; a name collision fails the create with a conflict error.
- `server_id` (String, Required, **Forces replacement**) UUID of the bare-metal server
  that hosts HAProxy. The server must be at management level `managed`.
- `lb_type` (String, Required, **Forces replacement**) `external` (binds the server's
  public IPv4) or `internal` (binds its Nebula mesh IP).
- `description` (String, Optional) Free-form description. Removing it clears the
  description (updatable in place).
- `stats_port` (Number, Optional) HAProxy stats/metrics port (1024-65535, default
  `8404`). Checked for collisions against every port on the server at create.
  Updatable in place; the change is applied to the running HAProxy.
- `bootstrap_port` (Number, Optional) Port used by the temporary `tf-bootstrap`
  listener during creation only (default `65535`). Set this if another load balancer
  on the same server already occupies it. Has no effect after create. The API has no
  such field: an imported load balancer reads it as `65535`.
- `create_timeout_minutes` (Number, Optional) How long to wait for provisioning to
  reach `active`. Default `20`.
- `delete_timeout_minutes` (Number, Optional) How long to wait for the decommission
  job to finish on destroy. Default `20`.

## Attribute Reference

- `id` (String) Load balancer UUID.
- `status` (String) Lifecycle status: `pending` → `provisioning` → `active` | `error`;
  `updating`, `deleting` while transitioning.
- `status_message` (String) Failure detail (the last lines of the provisioning job
  output) when `status` is `error`.
- `bind_address` (String) Address all listeners bind to, resolved from the server at
  create (`ipv4` for `external`, `nebula_ip` for `internal`).
- `tenant_id` (String) Owning tenant.

## Import

```sh
terraform import cloudops_load_balancer.web <load-balancer-uuid>
```

Every attribute is read back from the API except `bootstrap_port` (create-only, not
stored by the platform), which an import sets to its default `65535`; a configuration
that leaves it out plans no change. `create_timeout_minutes`/`delete_timeout_minutes`
import as unset. Listeners, pools, targets and rules are separate resources, imported
on their own.

## Caveats

- **Changes go live.** The provider saves a change and then has the platform apply the
  load balancer's configuration, which takes about a minute. Changes made at the same
  moment share one such run. Terraform makes ten changes at a time (`-parallelism`), so
  a load balancer with many targets needs several runs, one after the other.
- **A failed run is an error.** The change is saved and HAProxy keeps running the
  previous configuration. Remove the cause, then press Apply on the load balancer's
  page in the console. Running `terraform apply` again repeats a failed create, but
  not a failed update or delete, which are saved already.
- **A run applies everything that is saved**, also edits that somebody saved in the
  console and had not applied yet.
- **Bootstrap listener/pool.** The create API mandates at least one inline listener
  and one inline pool, so the provider creates a temporary `tf-bootstrap` listener/pool
  pair (listener on `bootstrap_port`, protocol TCP), removes it once provisioning
  settles, and pushes a config apply so the live HAProxy drops the bootstrap frontend
  too. If cleanup or the apply fails, the apply succeeds with a warning — delete the
  leftover `tf-bootstrap` listener/pool manually (or re-apply the LB config).
- **Parallel creates on one server collide on `bootstrap_port`.** Two load balancers
  on the same server created in the same apply both bootstrap on port 65535 and the
  second fails with a port collision. Give each a distinct `bootstrap_port`, or
  serialize with `depends_on`.
- **Failed provisioning taints, not leaks.** The resource is recorded in state as soon
  as the API row exists; if the wait for `active` times out or ends in `error`, the
  apply errors and the resource is replaced on the next apply instead of being
  orphaned.
- **Updates are limited and gated.** Only `description` and `stats_port` are updatable
  in place; everything else forces replacement. The API rejects changes while a job
  runs on the load balancer; the provider waits for that job and then tries again.
- **Destroy is asynchronous.** DELETE flips the status to `deleting`; the platform
  hard-deletes the row once the host-side decommission job succeeds, and repeats that
  job when it fails. The provider polls until the load balancer is gone (up to
  `delete_timeout_minutes`).
- **Destroy keeps the HAProxy package** on the server, stopped and disabled. To remove it
  too, delete the server's last load balancer in the console and tick that option.
- Timeouts: this resource uses `create_timeout_minutes`/`delete_timeout_minutes`
  instead of a `timeouts` block.
