package provider

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"

	"github.com/cloud-ops-io/terraform-provider-cloudops/internal/fake"
)

// A host changed by the platform never plans a replacement, a host changed in
// the config does (CLIENT-1 databases, CLIENT-2 VMs). Every step is a real
// `terraform plan` and `apply` against the fake API.

const (
	hostA = "aaaaaaaa-0000-0000-0000-00000000000a"
	hostB = "aaaaaaaa-0000-0000-0000-00000000000b"
	hostC = "aaaaaaaa-0000-0000-0000-00000000000c"
	dbRef = "cloudops_db_instance.test"
	vmRef = "cloudops_virtual_machine.test"
)

func planned(ref string, action plancheck.ResourceActionType) resource.ConfigPlanChecks {
	return resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(ref, action)}}
}

// platformSets changes the only item of a kind behind Terraform's back.
func platformSets(t *testing.T, srv *fake.Server, collection string, id *string, values map[string]any) func() {
	return func() {
		item := srv.Get(collection, *id)
		if item == nil {
			t.Fatalf("%s %s is gone: it was replaced", collection, *id)
		}
		for k, v := range values {
			item[k] = v
		}
		srv.Seed(collection, item)
	}
}

func remember(ref string, id *string) resource.TestCheckFunc {
	return resource.TestCheckResourceAttrWith(ref, "id", func(v string) error {
		*id = v
		return nil
	})
}

func same(ref string, id *string) resource.TestCheckFunc {
	return resource.TestCheckResourceAttrWith(ref, "id", func(v string) error {
		if v != *id {
			return fmt.Errorf("replaced: %s became %s", *id, v)
		}
		return nil
	})
}

func hosts(ref, host, current string) resource.TestCheckFunc {
	return resource.ComposeAggregateTestCheckFunc(
		resource.TestCheckResourceAttr(ref, "host_server_id", host),
		resource.TestCheckResourceAttr(ref, "current_host_server_id", current),
	)
}

func dbConfig(srv *fake.Server, window, placement string) string {
	return srv.ProviderConfig() + fmt.Sprintf(`
resource "cloudops_db_instance" "test" {
  name            = "orders"
  engine          = "postgresql"
  storage         = { size_gb = 20 }
  master_username = "dbadmin"
  master_password = "supersecret123"

  preferred_backup_window = %q
  %s
  lifecycle { ignore_changes = [master_password] }
}
`, window, placement)
}

func pair(host, standby string) string {
	return fmt.Sprintf("multi_az = true\n  host_server_id = %q\n  standby_host_server_id = %q", host, standby)
}

func TestAccDBInstanceSurvivesFailover(t *testing.T) {
	srv := fake.New()
	defer srv.Close()
	registerDBInstances(srv)
	var id string
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: dbConfig(srv, "03:00-04:00", pair(hostA, hostB)), Check: remember(dbRef, &id)},
			{ // Failover: the old primary is dead, so there is no standby yet.
				PreConfig: platformSets(t, srv, "/api/databases", &id, map[string]any{
					"host_server_id": hostB, "standby_host_server_id": nil}),
				Config:           dbConfig(srv, "03:00-04:00", pair(hostA, hostB)),
				ConfigPlanChecks: planned(dbRef, plancheck.ResourceActionNoop),
				Check: resource.ComposeAggregateTestCheckFunc(same(dbRef, &id), hosts(dbRef, hostA, hostB),
					resource.TestCheckResourceAttr(dbRef, "standby_host_server_id", hostB),
					resource.TestCheckNoResourceAttr(dbRef, "current_standby_host_server_id")),
			},
			{ // The old primary is back as the standby.
				PreConfig:        platformSets(t, srv, "/api/databases", &id, map[string]any{"standby_host_server_id": hostA}),
				Config:           dbConfig(srv, "03:00-04:00", pair(hostA, hostB)),
				ConfigPlanChecks: planned(dbRef, plancheck.ResourceActionNoop),
				Check: resource.ComposeAggregateTestCheckFunc(same(dbRef, &id), hosts(dbRef, hostA, hostB),
					resource.TestCheckResourceAttr(dbRef, "current_standby_host_server_id", hostA)),
			},
			{ // Another change while swapped is an ordinary update.
				Config:           dbConfig(srv, "05:00-06:00", pair(hostA, hostB)),
				ConfigPlanChecks: planned(dbRef, plancheck.ResourceActionUpdate),
				Check:            resource.ComposeAggregateTestCheckFunc(same(dbRef, &id), hosts(dbRef, hostA, hostB)),
			},
			{ // The config catches up with where it runs: state only.
				Config:           dbConfig(srv, "05:00-06:00", pair(hostB, hostA)),
				ConfigPlanChecks: planned(dbRef, plancheck.ResourceActionUpdate),
				Check:            resource.ComposeAggregateTestCheckFunc(same(dbRef, &id), hosts(dbRef, hostB, hostB)),
			},
			{ // The standby was rebuilt on a third host.
				PreConfig:        platformSets(t, srv, "/api/databases", &id, map[string]any{"standby_host_server_id": hostC}),
				Config:           dbConfig(srv, "05:00-06:00", pair(hostB, hostA)),
				ConfigPlanChecks: planned(dbRef, plancheck.ResourceActionNoop),
				Check:            same(dbRef, &id),
			},
			{ // ...and the config takes that over.
				Config:           dbConfig(srv, "05:00-06:00", pair(hostB, hostC)),
				ConfigPlanChecks: planned(dbRef, plancheck.ResourceActionUpdate),
				Check:            same(dbRef, &id),
			},
			{ // A standby the user moves is replaced as before, and the plan says so.
				Config:           dbConfig(srv, "05:00-06:00", pair(hostB, hostA)),
				ConfigPlanChecks: planned(dbRef, plancheck.ResourceActionReplace),
				Check:            remember(dbRef, &id),
			},
			{ // So is swapping the two on purpose.
				Config:           dbConfig(srv, "05:00-06:00", pair(hostA, hostB)),
				ConfigPlanChecks: planned(dbRef, plancheck.ResourceActionReplace),
				Check:            hosts(dbRef, hostA, hostA),
			},
		},
	})
}

func TestAccDBInstanceAutoPlacedSurvivesFailover(t *testing.T) {
	srv := fake.New()
	defer srv.Close()
	registerDBInstances(srv)
	var id string
	auto := fmt.Sprintf("multi_az = true\n  standby_host_server_id = %q", hostB)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: dbConfig(srv, "03:00-04:00", auto), Check: resource.ComposeAggregateTestCheckFunc(
				remember(dbRef, &id), hosts(dbRef, dbTestHostID, dbTestHostID))},
			{
				PreConfig: platformSets(t, srv, "/api/databases", &id, map[string]any{
					"host_server_id": hostB, "standby_host_server_id": dbTestHostID}),
				Config:           dbConfig(srv, "03:00-04:00", auto),
				ConfigPlanChecks: planned(dbRef, plancheck.ResourceActionNoop),
				Check:            resource.ComposeAggregateTestCheckFunc(same(dbRef, &id), hosts(dbRef, dbTestHostID, hostB)),
			},
			{ // Pinning the host the platform picked first is no change either.
				Config:           dbConfig(srv, "03:00-04:00", pair(dbTestHostID, hostB)),
				ConfigPlanChecks: planned(dbRef, plancheck.ResourceActionNoop),
				Check:            same(dbRef, &id),
			},
			{Config: dbConfig(srv, "03:00-04:00", pair(hostC, hostB)),
				ConfigPlanChecks: planned(dbRef, plancheck.ResourceActionReplace)},
		},
	})
}

// An import has no last configured host, like a state from an older provider
// that already holds the swapped hosts: a difference is adopted, not replaced.
func TestAccDBInstanceImportedAfterFailover(t *testing.T) {
	srv := fake.New()
	defer srv.Close()
	registerDBInstances(srv)
	id := "dddddddd-0000-0000-0000-000000000001"
	item := dbSeedInstance(id, "orders", "postgresql", "16", "relational", 5432)
	item["multi_az"], item["host_server_id"], item["standby_host_server_id"] = true, hostB, hostA
	srv.Seed("/api/databases", item)
	before := dbConfig(srv, "03:00-04:00", pair(hostA, hostB))
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: before, ResourceName: dbRef, ImportState: true, ImportStateId: id, ImportStatePersist: true},
			{Config: before, ConfigPlanChecks: planned(dbRef, plancheck.ResourceActionUpdate),
				Check: resource.ComposeAggregateTestCheckFunc(same(dbRef, &id), hosts(dbRef, hostA, hostB))},
			{Config: before, ConfigPlanChecks: planned(dbRef, plancheck.ResourceActionNoop)},
			// From here on the provider knows what the config asked for.
			{Config: dbConfig(srv, "03:00-04:00", pair(hostC, hostB)),
				ConfigPlanChecks: planned(dbRef, plancheck.ResourceActionReplace)},
		},
	})
}

func vmConfig(srv *fake.Server, vcpus int, host string) string {
	return srv.ProviderConfig() + fmt.Sprintf(`
resource "cloudops_virtual_machine" "test" {
  name           = "vm01"
  user           = "ubuntu"
  host_server_id = %s
  os_image       = "ubuntu-24.04.iso"
  ssh_key_id     = "6f9619ff-8b86-4d01-b42d-00cf4fc964ff"
  ipv4           = "10.10.122.50"
  vcpus          = %d
}
`, host, vcpus)
}

func seedHosts(srv *fake.Server) (a, b, c string) {
	for i, p := range []*string{&a, &b, &c} {
		*p = srv.Seed("/api/servers", fake.Item{
			"name": fmt.Sprintf("host%d", i), "user": "root", "ipv4": fmt.Sprintf("10.10.1.%d", i+1),
			"server_type": "baremetal", "management_level": "managed",
			"created_at": "2026-01-01T00:00:00Z", "updated_at": "2026-01-01T00:00:00Z",
		})
	}
	return a, b, c
}

func TestAccVirtualMachineSurvivesMove(t *testing.T) {
	srv := fake.New()
	defer srv.Close()
	registerComputeFake(srv)
	a, b, c := seedHosts(srv)
	q := func(s string) string { return fmt.Sprintf("%q", s) }
	var id string
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: vmConfig(srv, 2, q(a)), Check: remember(vmRef, &id)},
			{ // Moved in the console, or restarted elsewhere by HA.
				PreConfig:        platformSets(t, srv, "/api/servers", &id, map[string]any{"host_server_id": b}),
				Config:           vmConfig(srv, 2, q(a)),
				ConfigPlanChecks: planned(vmRef, plancheck.ResourceActionNoop),
				Check:            resource.ComposeAggregateTestCheckFunc(same(vmRef, &id), hosts(vmRef, a, b)),
			},
			{Config: vmConfig(srv, 4, q(a)), ConfigPlanChecks: planned(vmRef, plancheck.ResourceActionUpdate),
				Check: resource.ComposeAggregateTestCheckFunc(same(vmRef, &id), hosts(vmRef, a, b))},
			{Config: vmConfig(srv, 4, q(b)), ConfigPlanChecks: planned(vmRef, plancheck.ResourceActionUpdate),
				Check: resource.ComposeAggregateTestCheckFunc(same(vmRef, &id), hosts(vmRef, b, b))},
			{Config: vmConfig(srv, 4, q(c)), ConfigPlanChecks: planned(vmRef, plancheck.ResourceActionReplace),
				Check: hosts(vmRef, c, c)},
			{ // Not known until apply: planned as a replacement, as before.
				Config: `resource "terraform_data" "host" { input = "` + a + `" }` +
					vmConfig(srv, 4, "terraform_data.host.output"),
				ConfigPlanChecks: planned(vmRef, plancheck.ResourceActionReplace),
			},
		},
	})
}

func TestAccVirtualMachineImportedAfterMove(t *testing.T) {
	srv := fake.New()
	defer srv.Close()
	registerComputeFake(srv)
	a, b, c := seedHosts(srv)
	id := srv.Seed("/api/servers", fake.Item{
		"name": "vm01", "user": "ubuntu", "ipv4": "10.10.122.50", "server_type": "virtual", "host_server_id": b,
		"os_image": "ubuntu-24.04.iso", "ssh_key_id": "6f9619ff-8b86-4d01-b42d-00cf4fc964ff", "vcpus": 2,
		"management_level": "managed", "status": "running",
		"created_at": "2026-01-01T00:00:00Z", "updated_at": "2026-01-01T00:00:00Z",
	})
	config := func(host string) string { return vmConfig(srv, 2, fmt.Sprintf("%q", host)) }
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config(a), ResourceName: vmRef, ImportState: true, ImportStateId: id, ImportStatePersist: true},
			{Config: config(a), ConfigPlanChecks: planned(vmRef, plancheck.ResourceActionUpdate),
				Check: resource.ComposeAggregateTestCheckFunc(same(vmRef, &id), hosts(vmRef, a, b))},
			{Config: config(c), ConfigPlanChecks: planned(vmRef, plancheck.ResourceActionReplace)},
		},
	})
}
