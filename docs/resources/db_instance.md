---
page_title: "cloudops_db_instance Resource - terraform-provider-cloudops"
subcategory: "Databases"
description: |-
  A managed database instance (beta).
---

# cloudops_db_instance (Resource)

> **Beta.** The managed-databases backend is live but young: some settings are metadata-only (see caveats below), and details may change before GA.

A managed database instance (RDS-style) provisioned onto one of your tenant's servers. Supported engines: `postgresql`, `mysql`, `mariadb`, and `redis` (the `redis` engine actually runs **Valkey**, a license-safe drop-in replacement).

Creation is **asynchronous**: the API returns immediately with `status = "creating"` and the provider polls until the instance reaches `available` (or errors on `failed`, surfacing the provisioning error). The backend caps its own provisioning run at roughly 30 minutes.

!> **Before you remove a storage setting, upgrade to provider 0.5.0 or newer.** With 0.4.0 or
older, removing `preset`, `backend`, `storage_type`, `pool_id`, `storage_host_id` or `data_dir`
replaces the database and deletes its data. A new database with a setting that has no effect
fails after it was created, and the next apply deletes it and creates another. See
[Upgrading to 0.5.0](../index.md#upgrading-to-050).

## Example Usage

```hcl
resource "cloudops_db_instance" "app" {
  name           = "app-db"
  engine         = "postgresql"
  engine_version = "16"

  storage = {
    size_gb = 50
  }

  master_username  = "app_admin"
  master_password  = var.db_master_password # sensitive; create-only
  initial_database = "app"
}

output "app_db_endpoint" {
  value = "${cloudops_db_instance.app.endpoint_host}:${cloudops_db_instance.app.port}"
}
```

With explicit placement, backups, and an HA standby (PostgreSQL only):

```hcl
resource "cloudops_db_instance" "ha" {
  name           = "orders-db"
  engine         = "postgresql"

  host_server_id         = cloudops_server.db1.id
  standby_host_server_id = cloudops_server.db2.id
  multi_az               = true

  storage = {
    size_gb = 200
  }

  backup_target = {
    kind           = "s3"
    object_store_id = cloudops_object_store.backups.id
    retention_days = 30
  }

  master_username = "orders_admin"
  master_password = var.orders_db_password

  create_timeout_minutes = 60
}
```

## Argument Reference

* `name` — (Required, **forces replacement**) Instance name. 1-63 chars, `^[a-zA-Z][a-zA-Z0-9_-]*$`, unique per tenant. There is no rename path.
* `engine` — (Required, **forces replacement**) `postgresql`, `mysql`, `mariadb`, or `redis` (runs Valkey).
* `engine_version` — (Optional, **forces replacement**) Defaults to postgresql `16`, mysql `8.0`, mariadb `11.4`, redis `7.2`. Supported: postgresql `16`/`15`/`14`/`13`, mysql `8.0`, mariadb `11.4`/`10.11`, redis `7.2`. On a host with Ubuntu 26.04: mysql `8.4` and mariadb `11.8`, once CloudOps offers them for your tenant. A version that is not offered is refused before anything is created, and the error lists those that are.
* `instance_class` — (Optional) A saved label, `db.small`, `db.medium` (default), `db.large` or `db.xlarge`. **It limits nothing**: the database uses the CPU and memory of the server it runs on. Leave it out for a new database. Another value for an existing one is refused at plan time.
* `storage` — (Required) The data is on the own disk of the server the database runs on (for a VM, the VM's disk): MySQL and MariaDB in `/var/lib/mysql`, PostgreSQL and Valkey in `data_dir`. If that disk is lost, so is the data, so set a `backup_target` outside that server.
  * `size_gb` — (Required) 1-65536. A saved number that **limits nothing**: the database uses the disk space of its server. Another value for an existing database is refused at plan time.
  * `preset`, `backend`, `storage_type`, `pool_id`, `storage_host_id` — (Optional, **deprecated**) They have no effect: ZFS, iSCSI and pools were saved and never set up for a database. A value saved earlier may stay in the file; a new or changed one is refused at plan time (`preset = "advanced"` is still accepted for a new database). Removing the lines does not touch the database. **With provider versions before 0.5.0, removing or changing them, or `data_dir`, replaces the database and deletes its data**, so update the provider first.
  * `data_dir` — (Optional) A data folder of your own, for PostgreSQL and Valkey. Server default `/var/lib/cloudops/db/{name}` is applied at provision time and not reflected back here. Refused for a new MySQL or MariaDB database, which always uses `/var/lib/mysql`. **Another folder forces replacement, also in 0.5.0, and that deletes the data.** Removing the line keeps the database and its folder as they are, from 0.5.0 on.
* `backup_target` — (Optional) Where backups go; defaults to `{ kind = "none" }` (no backups). Backups are engine dumps (`pg_dumpall`, `mysqldump`/`mariadb-dump --single-transaction`, Valkey RDB), zstd-compressed, written from the database server straight into **your** storage — CloudOps never holds a copy. A backup is recorded `available` only once the job has proved the artifact (location, size, sha256). **Every field updates in place**: existing backups stay where they were written; only new backups go to the new destination.
  * `kind` — (Optional) `none` (default), `local` (a folder on the database server), `s3` (one of your CloudOps object stores).
  * `object_store_id` — (Optional) For `kind = "s3"`: the object store. CloudOps creates a bucket for the database (`cloudops-db-<name>-<id8>`, unless `bucket` names one) and a key that can reach only that bucket.
  * `bucket` — (Optional) For `kind = "s3"`: use this bucket instead of the default one.
  * `local_path` — (Optional) For `kind = "local"`: the folder (default `/var/backups/cloudops-db`); each database gets its own subfolder. System folders, `/tmp` and the database's data directory are refused. A folder on the server protects against mistakes, not against losing the server.
  * `endpoint_url` — (Optional) Your own S3 bucket outside CloudOps (AWS S3 or any S3-compatible store), for `kind = "s3"` without `object_store_id`: `https://host`, port 443 only (e.g. `https://s3.eu-west-1.amazonaws.com`). With `bucket`, and the key in `backup_access_key_id_wo` / `backup_secret_access_key_wo`. CloudOps checks the key before saving it — it writes, reads and deletes one test object under `<bucket>/<name>/` — and the apply fails with the reason if any step is refused. The key needs `s3:PutObject`, `s3:GetObject`, `s3:DeleteObject` and `s3:AbortMultipartUpload` on `<bucket>/<name>/*`; it does not need to list the bucket. Endpoints on a private network or another port are refused (not supported yet).
  * `region` — (Optional) The outside bucket's region. Default: taken from AWS, Wasabi and Backblaze endpoint names, otherwise `us-east-1`.
  * `path_style` — (Optional) Path-style addressing (`endpoint/bucket/key`) for the outside bucket; MinIO, Ceph and most self-hosted stores need it. Default `false`.
  * `retention_days` — (Optional) 0-3650, default `7`. Automated backups older than this are deleted (artifact first, then the record); `0` turns automated backups off. The newest good backup, and every manual or final backup, is never deleted automatically.
* `host_server_id` — (Optional, forces replacement when you change it, [not on a failover](#failover-and-placement)) Placement server (bare metal or VM). Omit for auto-placement; the chosen server id is then persisted back into this attribute. Must be a fully `managed` server — imported servers are refused.
* `standby_host_server_id` — (Optional, forces replacement when you change it, [not on a failover](#failover-and-placement)) HA standby placement. Requires `multi_az = true` (enforced by the provider — the API would silently drop it otherwise) and must differ from `host_server_id`.
* `network_id` — (Optional, forces replacement) Network pointer. Currently decorative server-side (not validated or enforced).
* `security_group_ids` — (Optional, forces replacement) Security group UUIDs. Validated to exist, but **not yet enforced** on the placement host's firewall.
* `publicly_accessible` — (Optional, forces replacement) Default `false`. Binds the engine to `0.0.0.0` instead of localhost at provision time.
* `multi_az` — (Optional, forces replacement) Default `false`. Provisions a real streaming hot standby (async replica); a failover or switchover [swaps the two servers](#failover-and-placement). PostgreSQL only. Requires `standby_host_server_id` (enforced by the provider at plan time — the API never picks a standby automatically, so `multi_az` alone would silently provision a single-node instance).
* `master_username` — (Required, **forces replacement**) 1-63 chars, `^[a-zA-Z_][a-zA-Z0-9_]*$`.
* `master_password` — (Required, **Sensitive**, **forces replacement**) 8-256 chars. Quotes, backticks, backslashes, and control characters are rejected. **Create-only**: the API has no password rotation endpoint, so any change replaces the instance. Never returned by the API.
* `initial_database` — (Optional, forces replacement) Logical database created at provision time. SQL engines only (silently skipped for `redis`). Not returned by the API.
* `preferred_maintenance_window` — (Optional, **deprecated**) Has no effect: CloudOps does not install database updates by itself. A value saved earlier may stay in the file; a new or changed one is refused at plan time. Remove the line to remove the saved value.
* `backup_access_key_id_wo`, `backup_secret_access_key_wo`, `backup_session_token_wo` — (Optional, **write-only**, sensitive; Terraform 1.11+) The key to the outside S3 bucket in `backup_target`. Never stored in the plan or the state, and never returned by the API (it is sealed server-side). Sent on create, when the bucket or endpoint changes, and when `backup_credentials_wo_version` changes. A session token is for temporary credentials only — backups fail once it expires.
* `backup_credentials_wo_version` — (Optional) Change it (e.g. increment) to send the write-only key again, to rotate it; Terraform cannot see a write-only value change by itself. Rotating the key for the same bucket also applies to the backups already in it.
* `preferred_backup_window` — (Optional) `HH:MM-HH:MM` in UTC, server default `03:00-04:00`; one automated backup is taken per window when `backup_target` has a destination and `retention_days > 0`. A window that cannot start (host offline, destination not ready) is recorded as a failed automated backup with the reason. The API only accepts this on modify, so a custom value at create is applied by a follow-up request after provisioning completes.
* `auto_minor_version_upgrade` — (Optional, **deprecated**) Has no effect: CloudOps does not install database updates by itself. A value saved earlier may stay; a new or changed one is refused at plan time.
* `parameter_group` — (Optional, **deprecated**) Has no effect: parameters cannot be changed through CloudOps. The server saves `default.{engine}{version}`. A value saved earlier may stay; set that default to remove it. A new or changed value is refused at plan time.
* `create_timeout_minutes` — (Optional) How long to wait for `available` after create. Default `45`.

## Attribute Reference

* `id` — Instance UUID.
* `tenant_id` — Owning tenant.
* `category` — `relational`, `nosql`, or `warehouse` (derived from `engine`).
* `status` — `creating`, `available`, `failed`, `stopping`, `stopped`, `starting`, `rebooting`, or `error` (a stop/start/reboot that failed; `status_message` says why).
* `status_message` — Status detail (carries the provisioning error on `failed`).
* `vcpus`, `ram_mb` — Follow `instance_class`; they limit nothing.
* `allocated_storage_gb` — Mirrors `storage.size_gb`.
* `storage_type` — Mirrors `storage.storage_type`.
* `current_host_server_id`, `current_standby_host_server_id` — Servers the primary and the standby run on **now**. The standby one is null while there is no standby, for example right after a failover.
* `host_server_name`, `standby_host_server_name` — Names of the servers they run on now.
* `endpoint_host` — Endpoint host once provisioned (null while creating). **Not a routable DNS name yet.**
* `port` — Engine port (postgresql 5432, mysql/mariadb 3306, redis 6379). Not user-settable.
* `replica_count` — 1 once the PostgreSQL HA standby is up, else 0.
* `source_instance_id` — Read-replica pointer (reserved; never set today).
* `backup_retention_days` — Mirrors `backup_target.retention_days`.
* `backup_credentials_set` — Whether the API holds a key for the outside S3 bucket; backups to it are refused until it does.
* `databases_count` — Number of logical databases on the instance.
* `created_at`, `updated_at` — Timestamps.

## Failover and placement

`host_server_id` and `standby_host_server_id` are the servers **your configuration asked for**. A failover, a switchover or a rebuilt standby changes where the database runs, not these two, so it never plans a replacement. `current_host_server_id` and `current_standby_host_server_id` say where it runs now.

* Leave the configuration as it is after a failover: the plan stays empty.
* Or set the two attributes to the current servers: that updates the state only.
* Any other server forces replacement, and the plan says so. **Replacing a database destroys its data.** Setting the two back to front while the database is not swapped counts as such a change.

**After an import, or an upgrade from a provider version without `current_host_server_id`**, the provider does not know which servers the configuration asked for before. Until the first apply that creates or updates the instance, a different server in the configuration is written to the state with the warning "Host not changed", and nothing is replaced for it. To rebuild it on the configured server on purpose, use `terraform apply -replace=cloudops_db_instance.app`.

## Import

```shell
terraform import cloudops_db_instance.app <instance-uuid>
```

`master_password` and `initial_database` are write-only and cannot be imported. After importing, the first plan will propose **replacing** the instance because the configured `master_password` differs from the (empty) imported one — add:

```hcl
lifecycle {
  ignore_changes = [master_password, initial_database]
}
```

if you want to keep the imported instance as-is.

## Caveats (beta)

* **There is no resize.** A database uses the CPU, memory and disk space of its server. To give it more, give the server more, or restore a backup to a new database on a larger one.
* **`terraform destroy` deletes without a final backup.** The API can take one first (`DELETE /api/databases/{id}?final_snapshot=true` — the instance is deleted only once that backup is stored, and nothing is deleted if it fails), but the provider does not expose it yet; take a backup in the console or API before destroying. Backups outlive their database and stay listed under `GET /api/databases/backups`. Engine teardown on the host continues asynchronously after the resource is gone.
* **stop/start/reboot are not modeled** as attributes. They run the real engine action on the host through the API (`POST /api/databases/{id}/stop|start|reboot`) and the console.
* `security_group_ids` are validated but not applied to the host firewall yet.
* Engine maturity: PostgreSQL (single-node), MariaDB, and Valkey are live-validated; MySQL and PostgreSQL-HA are implemented but less battle-tested; ClickHouse (warehouse) is currently withdrawn.
* Timeouts: this resource uses `create_timeout_minutes` instead of a `timeouts` block.
