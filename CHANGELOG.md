# Changelog

## 0.5.0

**Upgrade before you remove storage settings from a database.** With 0.4.0 or older that plans a
replacement, which deletes the data. Run `terraform init -upgrade` first. All steps:
[Upgrading to 0.5.0](docs/index.md#upgrading-to-050).

A file that repeats what you already have keeps working. Settings that CloudOps saved and never
applied are now refused while planning, before anything is created or replaced.

### Databases

- Removing `data_dir`, `preset`, `backend`, `storage_type`, `pool_id` or `storage_host_id` no longer
  replaces the database. **Naming another `data_dir` still does, and deletes the data.** For MySQL and
  MariaDB, which never used it, a new `data_dir` is refused.
- `preset`, `backend`, `storage_type`, `pool_id`, `storage_host_id`, `preferred_maintenance_window`,
  `auto_minor_version_upgrade` and `parameter_group` never had an effect. They are deprecated, and a
  new or changed value is refused.
- `instance_class` is optional. It and `storage.size_gb` limit nothing, so another value for an
  existing database is refused.

### Volumes

- `iops_limit` and `throughput_limit` were never applied. They are deprecated, and a new or changed
  value is refused.
- Attach, detach and resize wait until the server has done it. A failure is an error with the
  server's reason.

### Load balancers

- Changes to listeners, pools, targets, rules and the stats port are applied to the running load
  balancer during `terraform apply`. **The first change also applies edits that somebody saved in the
  console and had not applied yet.**

### Object storage

- `versioning_enabled = true`, `public_read = true`, `storage_class = "cold"` and `quota_bytes` were
  never applied. A new or changed value is refused. Before, a bucket that had to be replaced could be
  destroyed first and refused after that.

### Alerts, Kubernetes and virtual machines

- An alert rule keeps its webhook address in the state, so it no longer shows a change on every plan.
- A Kubernetes upgrade that ends on the old version is an error, with the reason.
- Taking `vcpus`, `ram_mb` or `disk_gb` out of the file changes nothing: the VM keeps its size.
- A wait for a long operation survives a few requests without an answer.

## 0.4.0 and older

See the [releases](https://github.com/cloud-ops-io/terraform-provider-cloudops/releases).
