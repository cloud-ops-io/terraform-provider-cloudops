---
page_title: "Provider: CloudOps"
description: |-
  The CloudOps provider manages CloudOps tenant infrastructure: servers, virtual machines, networks, firewalls, load balancers, block and object storage, managed databases, Kubernetes clusters, IAM, monitoring, TLS certificates and custom domains, and your organization's marketplace listings.
---

# CloudOps Provider

Manage Cloud-Ops tenant infrastructure — servers, virtual machines, security groups,
firewalls, networks, load balancers, block and object storage, managed databases,
Kubernetes clusters, IAM, monitoring, TLS certificates, and custom domains — and the
servers your organization lists on the CloudOps marketplace, with Terraform.

## Installation

The provider is on the public Terraform Registry as `cloud-ops-io/cloudops`. Declare it in
`required_providers` (see the example below) and `terraform init` downloads it and verifies
its signature. There is nothing to install by hand.

### Moving from `cloud-ops.io/cloud-ops/cloudops`

Earlier releases were installed under the address `cloud-ops.io/cloud-ops/cloudops`. It is the
same provider, so moving is a `source` change. Set `source = "cloud-ops-io/cloudops"`, then
move existing state and re-initialise:

```sh
terraform state replace-provider cloud-ops.io/cloud-ops/cloudops cloud-ops-io/cloudops
terraform init -upgrade
```

## Example Usage

```hcl
terraform {
  required_providers {
    cloudops = {
      source  = "cloud-ops-io/cloudops"
      version = "~> 0.5"
    }
  }
}

provider "cloudops" {
  endpoint = "https://acme.cloud-ops.io"
  token    = var.cloudops_token
}

resource "cloudops_ssh_key" "deploy" {
  key_name   = "terraform-deploy"
  public_key = file("~/.ssh/id_ed25519.pub")
}
```

## Authentication

The provider authenticates with a tenant **API token** (`cop_…`). Create one in the
tenant console under **Developers → API Tokens** (member role or higher). Tokens:

- are shown once at creation and stored hashed server-side;
- carry an org role no higher than yours at creation time, and are further capped by
  your **current** role on every request;
- can expire (default 90 days) and can be revoked at any time;
- cannot create or revoke other tokens.

### Marketplace listings: org API token

The `cloudops_marketplace_*` resources and data sources manage your organization's
marketplace listings on the **control plane** (`https://cloud-ops.io`), not in a tenant.
They authenticate with an **org API token** (`cpt_…`), set as `control_plane_token` or
`CLOUDOPS_CP_TOKEN`. An owner or admin creates one in the console under
**Developers → Control-plane API tokens**; tick **Change listings** for a token that must
create or change listings (without it the token is read-only). Org API tokens last at
most 90 days, work only for organizations on a paid plan, never book or spend money, and
act as the member who created them.

A configuration that only manages listings needs **no** tenant `endpoint` or `token`:

```hcl
provider "cloudops" {
  # CLOUDOPS_CP_TOKEN = cpt_...
}
```

The tenant settings are then only checked when a tenant resource or data source is
used, which fails with a message naming what is missing. Likewise a marketplace resource
fails clearly when `control_plane_token` is not set.

Prefer the `CLOUDOPS_API_TOKEN` and `CLOUDOPS_CP_TOKEN` environment variables over writing
tokens into configuration. Terraform state may contain other sensitive values the provider manages —
use an encrypted/access-controlled state backend.

## Upgrading to 0.5.0

!> **Upgrade the provider before you remove settings from a database.** With 0.4.0 or older,
removing `preset`, `backend`, `storage_type`, `pool_id`, `storage_host_id` or `data_dir` from a
`cloudops_db_instance` **replaces the database and deletes its data**. With 0.5.0 the database
stays as it is when you remove them. **Naming another `data_dir` still replaces it.**

1. Check the version line in `required_providers`. `~> 0.4` allows 0.5.0. `~> 0.4.0` or a fixed
   version does not: change it to `~> 0.5`.
2. Run `terraform init -upgrade`, then `terraform version`. It must show 0.5.0 or newer for
   `cloud-ops-io/cloudops`.
3. Commit `.terraform.lock.hcl`. Terraform stays on the version in that file until somebody upgrades
   it, so without the commit your pipeline and your colleagues keep the old one.
4. Only now remove the lines, if you want to.
5. Run `terraform plan` and read it. If it says `must be replaced` for something you did not mean
   to replace, do not apply it.

Apart from `data_dir` for PostgreSQL and Valkey, these settings were saved and never applied. A new
or changed value of those is now refused in the plan, before anything is created. A file that repeats what you already have keeps working, so you do
not have to remove anything.

| Resource | Setting | On a resource that already has it |
| --- | --- | --- |
| `cloudops_db_instance` | `storage`: `preset`, `backend`, `storage_type`, `pool_id`, `storage_host_id` | Keep the lines, or remove them with 0.5.0 |
| `cloudops_db_instance` | `storage`: `data_dir` | Keep the line, or remove it with 0.5.0. **Another folder replaces the database and deletes its data**; for MySQL and MariaDB it is refused |
| `cloudops_db_instance` | `preferred_maintenance_window`, `auto_minor_version_upgrade`, `parameter_group` | Keep the lines, or remove them |
| `cloudops_db_instance` | `instance_class`, `storage.size_gb` | Keep the value: another one is refused |
| `cloudops_block_volume` | `iops_limit`, `throughput_limit` | Keep the lines, or remove them |
| `cloudops_object_store`, `cloudops_object_bucket` | `quota_bytes` | Keep the line: removing it ends in an error and changes nothing |
| `cloudops_object_bucket` | `versioning_enabled = true`, `public_read = true`, `storage_class = "cold"` | Keep the lines, or remove them |

Load balancer changes now reach the running HAProxy during `terraform apply`, together with
everything else that is saved for that load balancer, also edits made in the console and not
applied yet. See [`cloudops_load_balancer`](resources/load_balancer.md).

## Upgrading to 0.3.0

`cloudops_iam_role`, `cloudops_iam_group`, `cloudops_iam_group_membership` and
`cloudops_iam_user_role_assignment` are removed. They could never be applied, because the IAM
API refuses changes made with an API token. Delete their blocks from your configuration, and
if you imported one, run `terraform state rm <address>` before upgrading; nothing changes in
the tenant. Manage roles and groups in the tenant console. The IAM data sources stay.

## Schema

### Optional

- `endpoint` (String) Tenant API base URL, e.g. `https://acme.cloud-ops.io`.
  Falls back to the `CLOUDOPS_ENDPOINT` environment variable. Needed by tenant resources
  and data sources only.
- `token` (String, Sensitive) API token (`cop_…`). Falls back to `CLOUDOPS_API_TOKEN`.
  Needed by tenant resources and data sources only.
- `control_plane_endpoint` (String) Control-plane base URL for the `cloudops_marketplace_*`
  resources. Default `https://cloud-ops.io`. Falls back to `CLOUDOPS_CP_ENDPOINT`.
- `control_plane_token` (String, Sensitive) Org API token (`cpt_…`) for the
  `cloudops_marketplace_*` resources. Falls back to `CLOUDOPS_CP_TOKEN`.
- `request_timeout_seconds` (Number) Per-request timeout. Default `60`.
- `retry_max` (Number) Max retries for idempotent requests on 429/5xx. Default `4`.
