---
page_title: "cloudops_virtual_machine Resource - terraform-provider-cloudops"
subcategory: "Compute"
description: |-
  A virtual machine on one of the tenant's bare-metal hosts.
---

# cloudops_virtual_machine (Resource)

A virtual machine on one of the tenant's bare-metal hosts. Creation is
**asynchronous**: the platform launches a provisioning job (cloud-init +
virt-install) and Terraform waits until the VM reports `running` (see
`create_timeout_minutes`). The injected SSH key is the **sole** credential —
password auth is disabled in cloud-init.

~> This resource does not start, stop or reboot a VM. Use the REST API for
that: `POST /api/servers/{id}/power` with the action `start`, `shutdown`,
`force_stop` or `reboot`. It does not resize a VM either: the API refuses a
change of `vcpus`/`ram_mb`/`disk_gb`, and changing `os_image` updates the
stored spec only.

For bare metal use `cloudops_server` instead — reading a server that turns out
to be bare metal through this resource is an error.

## Example Usage

```hcl
resource "cloudops_ssh_key" "deploy" {
  key_name   = "terraform-deploy"
  public_key = file("~/.ssh/id_ed25519.pub")
}

resource "cloudops_server" "hv1" {
  name       = "hv1"
  user       = "ubuntu"
  ipv4       = "10.10.10.11"
  ssh_key_id = cloudops_ssh_key.deploy.id
}

resource "cloudops_network" "lab" {
  name = "lab-net"
  cidr = "10.42.0.0/24"
}

resource "cloudops_virtual_machine" "app1" {
  name           = "app1"
  user           = "ubuntu"
  host_server_id = cloudops_server.hv1.id
  os_image       = "ubuntu-24.04-server.qcow2"
  ssh_key_id     = cloudops_ssh_key.deploy.id

  # IP auto-allocated from the network's range
  network_id = cloudops_network.lab.id

  vcpus   = 4
  ram_mb  = 8192
  disk_gb = 80
}

output "app1_ip" {
  value = cloudops_virtual_machine.app1.ipv4
}
```

## Argument Reference

- `name` (String, Required) VM name — single-label RFC1123 hostname, unique
  per tenant. It is also the machine's name on its host, so the API refuses to
  change it on an existing VM.
- `user` (String, Required) Login user created by cloud-init (SSH key injected
  for it).
- `host_server_id` (String, Required, **Forces replacement** when you change
  it) ID of the bare-metal `cloudops_server` to run on. Must be a managed bare
  metal in the tenant. A move or an HA restart by the platform does not change
  it, see [Moved VMs](#moved-vms).
- `os_image` (String, Required) OS image name on the host (safe filename, no
  slashes) — see `cloudops_os_image` / `data.cloudops_os_images` for the
  catalog. Changing it after creation updates the record only — it does NOT
  reinstall the VM.
- `ssh_key_id` (String, Required) ID of a `cloudops_ssh_key` injected via
  cloud-init. Required — a VM without a key would be permanently unreachable.
- `ipv4` (String, Optional) IPv4 address. Optional when `network_id` is set
  (auto-allocated from the network's range); otherwise one of `ipv4` or `fqdn`
  is required. When both `network_id` and `ipv4` are set, `ipv4` is a
  requested address.
- `fqdn` (String, Optional) Fully qualified domain name.
- `ipv6` (String, Optional) IPv6 address.
- `notes` (String, Optional) Free-form notes.
- `network_id` (String, Optional) Tenant network (`cloudops_network`) to
  attach to. Triggers IP auto-allocation at create (bridge CIDR or Nebula
  overlay).
- `vcpus` (Number, Optional) Virtual CPUs; 2 when not set. Fixed at creation:
  the API refuses a change.
- `ram_mb` (Number, Optional) RAM in MB; 2048 when not set. Fixed at creation:
  the API refuses a change.
- `disk_gb` (Number, Optional) Disk in GB; 20 when not set. Fixed here at
  creation: the API refuses a change, and growing it is a separate action in
  the console.
- `network_bridge` (String, Optional) Host bridge interface name (max 15
  chars). Overridden by `network_id` allocation for bridge networks.
- `vnc_port` (Number, Optional) VNC port (informational — no console endpoint
  exists yet).
- `boot_order` (String, Optional) Comma-separated boot devices from `hd`,
  `network`, `cdrom`, `fd`. Defaults to `hd,network`.
- `create_timeout_minutes` (Number, Optional) How long to wait for
  provisioning to reach `running`, in minutes. Defaults to `30`.
- `delete_timeout_minutes` (Number, Optional) How long to wait for the
  asynchronous destroy (virsh undefine on the host) to finish, in minutes.
  Defaults to `15`.

## Attribute Reference

- `id` (String) VM identifier (UUID) — VMs are servers with
  `server_type = virtual`.
- `tenant_id` (String) Owning tenant.
- `status` (String) VM status: `provisioning` → `running` | `failed`;
  `destroying` during delete. Server-driven.
- `current_host_server_id` (String) Host the VM runs on now.
- `nebula_ip` (String) Overlay (Nebula mesh) IP, once enrolled.
- `nebula_enrolled` (Bool) Whether the VM is enrolled in the Nebula mesh.
- `created_at` (String) Creation timestamp.
- `updated_at` (String) Last update timestamp.

## Moved VMs

`host_server_id` is the host **your configuration asked for**. When the platform
moves the VM or HA restarts it on another host, `current_host_server_id` changes
and `host_server_id` does not, so the plan stays empty. Setting `host_server_id`
to the current host updates the state only. Any other host forces replacement:
**the VM is destroyed and built again.** To move a VM and keep it, move it in the
console first.

**After an import, or an upgrade from a provider version without
`current_host_server_id`**, the provider does not know which host the
configuration asked for before. Until the first apply that creates or updates the
VM, a different host in the configuration is written to the state with the
warning "Host not changed", and nothing is replaced for it. To rebuild it on the
configured host on purpose, use
`terraform apply -replace=cloudops_virtual_machine.app1`.

## Import

```sh
terraform import cloudops_virtual_machine.app1 <vm-uuid>
```

`create_timeout_minutes` and `delete_timeout_minutes` are config-only and not
populated by import.

## Caveats

- **Create waits for `running`.** The provider polls the VM until it reports
  `running` (or `online`), up to `create_timeout_minutes` (default 30). A
  terminal `failed`/`error` status fails the apply — check the provisioning
  job logs on the host. State is persisted as soon as the record exists, so a
  failed wait leaves a tracked (tainted) resource instead of a leak.
- **Provisioning is kicked explicitly when the backend skips it.** The backend
  silently skips provisioning when the provision job template is not yet
  synced (the VM row just sits there without a status); the provider detects
  this and re-triggers provisioning itself (a 409 "already provisioning"
  response is tolerated).
- **Destroy is always asynchronous.** A durable decommission task destroys the
  libvirt domain on the host, then removes the row; the provider polls until
  the VM 404s, up to `delete_timeout_minutes` (default 15). A terminal
  `error`/`failed` status fails the destroy.
- **No power control, no live resize.** This resource does not start, stop or
  reboot a VM (the REST API does, see above). The API refuses a change of
  `vcpus`/`ram_mb`/`disk_gb`; an `os_image` change updates the stored spec
  only. Taking a size out of the configuration changes nothing: the VM keeps
  the one it has.
- **The SSH key is the only way in.** cloud-init disables password
  authentication; losing the key pair referenced by `ssh_key_id` means losing
  access to the VM.
- Timeouts: this resource uses `create_timeout_minutes` /
  `delete_timeout_minutes` instead of a `timeouts` block.
