# terraform-provider-cloudops

Terraform provider for the Cloud-Ops tenant platform — manage servers, VMs, networking,
security groups, firewalls, load balancers, block/object storage, managed databases,
Kubernetes clusters, IAM, monitoring, TLS, and DNS declaratively.

- **User docs**: [docs/](docs/) (Terraform Registry format: [index](docs/index.md), resources/, data-sources/)
- **License**: [MPL-2.0](LICENSE)

## Quick start

The provider is on the public Terraform Registry as
[`cloud-ops-io/cloudops`](https://registry.terraform.io/providers/cloud-ops-io/cloudops/latest/docs).
Declare it and `terraform init` downloads it and verifies its signature. There is nothing to
install by hand:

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
  # Or set CLOUDOPS_ENDPOINT / CLOUDOPS_API_TOKEN
  endpoint = "https://acme.cloud-ops.io"
  token    = var.cloudops_token # cop_..., create under Developers -> API Tokens
}
```

Marketplace listings (`cloudops_marketplace_listing`, `cloudops_marketplace_ssh_key`,
`data.cloudops_marketplace_listings`) live on the control plane and use an **org API token**
(`cpt_…`, `control_plane_token` / `CLOUDOPS_CP_TOKEN`) instead; a listings-only configuration
needs no tenant `endpoint`/`token`. See [docs/index.md](docs/index.md#marketplace-listings-org-api-token)
and [examples/marketplace-listing](examples/marketplace-listing/main.tf).

Create an API token: tenant console → Developers → API Tokens, or
`POST /api/iam/api-tokens` with your session. The token is shown once; it inherits at most
your org role and can be scoped lower (e.g. a `member` token for CI). Treat it like a
password — revoke via `DELETE /api/iam/api-tokens/{id}`.

### Moving from `cloud-ops.io/cloud-ops/cloudops`

Earlier releases were installed under the address `cloud-ops.io/cloud-ops/cloudops`. It is the
same provider, so moving is a `source` change. Set `source = "cloud-ops-io/cloudops"` in
`required_providers`, then move existing state and re-initialise:

```sh
terraform state replace-provider cloud-ops.io/cloud-ops/cloudops cloud-ops-io/cloudops
terraform init -upgrade
```

### Upgrading an existing configuration

Terraform keeps the version in `.terraform.lock.hcl` until you run `terraform init -upgrade`. Do that
before you remove lines from a `cloudops_db_instance`: versions before 0.5.0 can replace the database
and delete its data. The steps are in [docs/index.md](docs/index.md#upgrading-to-050).

## Development

Requirements: Go ≥ 1.26; a `terraform` binary for acceptance tests.

```sh
cd terraform-provider
make build      # build the provider binary
make test       # unit tests
make testacc    # acceptance tests: real terraform apply against internal/fake
```

Acceptance tests never touch a live tenant — they run against the in-memory API fake
(`internal/fake`), which enforces bearer auth and the FastAPI response envelopes. The
marketplace resources run against its control-plane twin (`fake.NewControlPlane`), which
enforces `Bearer cpt_` auth with scopes, the `{error, code}` envelope and the listing state
rules. If
`terraform` is not on PATH, point `TF_ACC_TERRAFORM_PATH` at a binary.

To run an unreleased build against a real tenant, use a
[dev override](examples/dev.tfrc): `TF_CLI_CONFIG_FILE=examples/dev.tfrc terraform plan`.

### Adding a resource

`cloudops_ssh_key` (client: `internal/client/ssh_keys.go`, resource:
`internal/provider/ssh_key_resource.go`) is the reference implementation. Resources
self-register via `init()` — no shared files to touch.

Every resource and data source needs a page under `docs/` with Registry frontmatter
(`page_title`, `subcategory` from `.docs-subcategories`, `description`); CI runs
`tfplugindocs validate` and fails on a missing page or bad frontmatter.

## Releases

The provider is developed in the CloudOps platform repository. Each release there publishes
this directory to the public `terraform-provider-cloudops` repository and pushes a `v<semver>`
tag, and the GitHub Actions workflow in `.github/workflows/release.yml` builds, checksums and
GPG-signs the release with goreleaser (`.goreleaser.yml`) in the layout the Terraform Registry
ingests (plugin protocol 6.0, `terraform-registry-manifest.json`).

Every release's `SHA256SUMS` file is signed with the key in [`signing-key.asc`](signing-key.asc)
(fingerprint `0DC7 1463 6E7B 93E8 DF80  5501 49C7 D9EC 1EA4 3A8C`). To check a download by hand:

```sh
gpg --import signing-key.asc
gpg --verify terraform-provider-cloudops_<version>_SHA256SUMS.sig terraform-provider-cloudops_<version>_SHA256SUMS
sha256sum --check --ignore-missing terraform-provider-cloudops_<version>_SHA256SUMS
```
