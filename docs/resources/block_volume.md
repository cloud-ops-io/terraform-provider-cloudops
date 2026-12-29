---
page_title: "cloudops_block_volume Resource - terraform-provider-cloudops"
subcategory: "Block Storage"
description: |-
  A block volume (ZFS zvol) carved out of a `cloudops_storage_pool`.
---

# cloudops_block_volume (Resource)

A block volume (ZFS zvol) carved out of a `cloudops_storage_pool`. Attach it to a
VM or bare-metal server with `cloudops_volume_attachment`; snapshot it with
`cloudops_volume_snapshot`.

Creation is **asynchronous**: the API returns immediately with
`status = "creating"` and the provider polls until the volume reaches `available`
(or errors on `error`, surfacing `status_message`). `size_gb` is **grow-only** —
increases resize in place, decreases are rejected at plan time.

## Example Usage

```hcl
resource "cloudops_block_volume" "data" {
  name    = "app-data"
  pool_id = cloudops_storage_pool.tank.id
  size_gb = 100
}

# Encrypted volume with tags
resource "cloudops_block_volume" "db" {
  name        = "db-data"
  pool_id     = cloudops_storage_pool.tank.id
  size_gb     = 500
  description = "PostgreSQL data volume"

  encryption_enabled = true

  tags = {
    role = "database"
    env  = "prod"
  }
}

resource "cloudops_volume_attachment" "db" {
  volume_id = cloudops_block_volume.db.id
  server_id = cloudops_virtual_machine.db1.id
}
```

## Argument Reference

- `name` (String, Required, **forces replacement**) Volume name (1-255 chars,
  `^[a-zA-Z0-9_-]+$`, unique per tenant).
- `pool_id` (String, Required, **forces replacement**) UUID of the parent storage
  pool. The pool must be `active`. Changing it forces a new volume — the API's
  migrate action creates a *new* volume id, so cross-pool moves cannot be modeled
  as an in-place update.
- `size_gb` (Number, Required) Volume size in GiB (1-65536). **Grow-only**:
  increasing it resizes in place via the resize action; decreasing it is a
  plan-time error (replace the volume to shrink).
- `description` (String, Optional) Free-form description.
- `encryption_enabled` (Bool, Optional) Encrypt the zvol at rest. Defaults to
  `false`. **Create-only** — changing it forces a new volume.
- `tags` (Map of String, Optional) Key/value tags.
- `iops_limit` (Number, Optional, **deprecated**) Not applied: CloudOps does not
  limit a volume's speed on the server. A value saved earlier may stay in the file;
  a new or changed one is refused at plan time. Remove the line to remove the saved
  value.
- `throughput_limit` (Number, Optional, **deprecated**) Not applied, like
  `iops_limit`.
- `create_timeout_minutes` (Number, Optional) How long to wait for the volume to
  become `available` after create. Default `30`.

## Attribute Reference

- `id` (String) Volume UUID.
- `tenant_id` (String) Owning tenant.
- `host_server_id` (String) Bare-metal host the volume lives on (inherited from
  the pool).
- `size_bytes` (Number) Size in bytes as reported by the API (`size_gb * 2^30`).
- `backing_type` (String) Backing technology (currently always `zfs_zvol`).
- `backing_ref` (String) ZFS dataset reference (`<pool>/vms/<name>`).
- `status` (String) Lifecycle status: `creating` -> `available` | `error`;
  `attached` while attached to a server.
- `status_message` (String) Human-readable detail for the current status.
- `attached_to_server_id` (String) Server the volume is currently attached to
  (null when detached). Manage attachments with `cloudops_volume_attachment`.
- `attachment_device` (String) The slot asked of the hypervisor (e.g. `vdb`).
  Do not use it in the server: the guest's `vdb` can be another volume.
- `transport` (String) Attachment transport: `local` (same host) or `iscsi`
  (cross-host).
- `export_iqn` (String) iSCSI target IQN (set only for `iscsi` transport).
- `export_portal` (String) iSCSI portal `<pool_host_ip>:3260` (set only for
  `iscsi` transport).

## Import

```shell
terraform import cloudops_block_volume.data <volume-uuid>
```

`create_timeout_minutes` is Terraform-only and imports as null. All other
arguments (including `encryption_enabled` and a saved speed limit) are read back from
the API.

## Caveats

- **Async create with a safety net.** The provider persists the resource to state
  *before* polling, so a wait timeout leaves a tainted (but destroyable) resource
  instead of an orphan. A creation-job launch failure still returns HTTP 201 with
  `status = "error"` — the provider surfaces this immediately via
  `status_message`.
- **Resize waits for the host.** When it fails, the apply ends with the host's reason and
  the volume keeps its previous size.
- **Speed limits are not applied.** CloudOps does not limit a volume's speed on the
  server. Provider 0.4.0 and older still accept `iops_limit` or `throughput_limit` for
  a new volume: they create the volume and are then refused by the API, which leaves
  the volume out of the state. The next apply fails because the name is taken. Remove
  the lines, then import the volume or delete it in the console.
- **Clearing `description` reads back as null.** The API cannot store a null
  description directly, so the provider clears it by sending an empty string,
  which the API normalizes back to null. Never set `description = ""` yourself —
  omit the attribute instead.
- **Delete is guarded, and waits for the host.** Deletion requires the volume to be in
  `available` or `error`. An attached volume is auto-detached first. Destroy returns
  once the host confirmed `zfs destroy`, and reports the reason when it failed.
- Timeouts: this resource uses `create_timeout_minutes` instead of a `timeouts`
  block.
