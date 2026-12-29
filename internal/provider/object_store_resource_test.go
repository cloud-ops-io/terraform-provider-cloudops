package provider

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"

	"github.com/cloud-ops-io/terraform-provider-cloudops/internal/fake"
)

// objectstoreTestStoreID is a fixed parent-store id shared by the bucket /
// credential / replication tests (their collections are registered under it).
const objectstoreTestStoreID = "11111111-2222-3333-4444-555555555555"

// objectstoreRegisterStoresFake registers /api/object-stores with async
// provisioning semantics: created stores start "provisioning" and flip to
// "active" on the first read; admin keys appear only in the create response
// (they are scrubbed from the stored item on read, like the real API).
func objectstoreRegisterStoresFake(s *fake.Server) {
	s.Register(fake.Collection{
		Path:         "/api/object-stores",
		ListEnvelope: "object_stores",
		OnCreate: func(item fake.Item) {
			item["status"] = "provisioning"
			item["replication"] = "000"
			item["filer_backend"] = "leveldb"
			item["bucket_count"] = 0
			item["object_count"] = 0
			item["capacity_alert_pct"] = 90
			item["capacity_alert_fired"] = false
			item["admin_access_key"] = "AKIAFAKEADMIN0000"
			item["admin_secret_key"] = "fake-admin-secret"
		},
		OnRead: func(item fake.Item) {
			// One-time secrets never survive past the create response.
			delete(item, "admin_access_key")
			delete(item, "admin_secret_key")
			if st, _ := item["status"].(string); st == "provisioning" {
				item["status"] = "active"
				item["endpoint_url"] = "http://192.0.2.10:8333"
				item["total_capacity_bytes"] = 1099511627776
			}
		},
	})
}

func TestAccObjectStoreResource(t *testing.T) {
	srv := fake.New()
	defer srv.Close()
	objectstoreRegisterStoresFake(srv)

	config := func(name, description, quota string) string {
		return srv.ProviderConfig() + fmt.Sprintf(`
resource "cloudops_object_store" "test" {
  name        = %q
  description = %q
  tier        = "S"
  data_center = "dc1"
  node_configs = [{
    server_id    = "aaaaaaaa-1111-2222-3333-444444444444"
    storage_mode = "zfs"
    zfs_disks    = ["/dev/sdb", "/dev/sdc"]
  }]
%s
  capacity_alert_pct     = 85
  create_timeout_minutes = 5
  wipe_data_on_destroy   = true
}
`, name, description, quota)
	}

	refused := regexp.MustCompile(`This setting is not available yet`)
	const quota = "  quota_bytes = 1073741824"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config("media", "media assets", quota), ExpectError: refused},
			{ // Create: waits out provisioning, captures one-time admin keys.
				PreConfig: func() {
					if n := srv.Len("/api/object-stores"); n != 0 {
						t.Fatalf("a refused quota left %d stores behind", n)
					}
				},
				Config: config("media", "media assets", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("cloudops_object_store.test", "id"),
					resource.TestCheckResourceAttr("cloudops_object_store.test", "name", "media"),
					resource.TestCheckResourceAttr("cloudops_object_store.test", "tier", "S"),
					resource.TestCheckResourceAttr("cloudops_object_store.test", "region", "us-east-1"),
					resource.TestCheckResourceAttr("cloudops_object_store.test", "status", "active"),
					resource.TestCheckResourceAttr("cloudops_object_store.test", "endpoint_url", "http://192.0.2.10:8333"),
					resource.TestCheckResourceAttr("cloudops_object_store.test", "replication", "000"),
					resource.TestCheckNoResourceAttr("cloudops_object_store.test", "quota_bytes"),
					resource.TestCheckResourceAttr("cloudops_object_store.test", "capacity_alert_pct", "85"),
					resource.TestCheckResourceAttr("cloudops_object_store.test", "admin_access_key", "AKIAFAKEADMIN0000"),
					resource.TestCheckResourceAttr("cloudops_object_store.test", "admin_secret_key", "fake-admin-secret"),
					resource.TestCheckResourceAttr("cloudops_object_store.test", "tenant_id", "test-tenant"),
				),
			},
			{ // Import round-trip. One-time admin keys and the config-only
				// attributes (node topology, dc label, timeout) can't be read
				// back from the API.
				ResourceName:      "cloudops_object_store.test",
				ImportState:       true,
				ImportStateVerify: true,
				ImportStateVerifyIgnore: []string{
					"admin_access_key", "admin_secret_key",
					"node_configs", "data_center", "create_timeout_minutes",
				},
			},
			{Config: config("media", "media assets", quota), ExpectError: refused},
			{ // A quota saved earlier stays, and so does the store.
				PreConfig:        func() { srv.SetAll("/api/object-stores", "quota_bytes", 1073741824.0) },
				Config:           config("media", "media assets", quota),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
			{Config: config("media", "media assets", "  quota_bytes = 2147483648"),
				ExpectError: regexp.MustCompile(`(?s)This setting is not available yet.*1073741824`)},
			{ // In-place update: rename + description (no replacement).
				Config: config("media-renamed", "more media assets", quota),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("cloudops_object_store.test", "name", "media-renamed"),
					resource.TestCheckResourceAttr("cloudops_object_store.test", "description", "more media assets"),
					resource.TestCheckResourceAttr("cloudops_object_store.test", "quota_bytes", "1073741824"),
					// Admin keys survive updates even though the API stopped returning them.
					resource.TestCheckResourceAttr("cloudops_object_store.test", "admin_secret_key", "fake-admin-secret"),
				),
			},
		},
	})

	if n := srv.Len("/api/object-stores"); n != 0 {
		t.Fatalf("expected destroy to remove all object stores, %d left", n)
	}
}

func TestAccObjectStoreDataSource(t *testing.T) {
	srv := fake.New()
	defer srv.Close()
	objectstoreRegisterStoresFake(srv)
	srv.Seed("/api/object-stores", fake.Item{
		"name":                 "seeded-store",
		"tier":                 "M",
		"region":               "us-east-1",
		"status":               "active",
		"endpoint_url":         "http://192.0.2.5:8333",
		"replication":          "001",
		"filer_backend":        "leveldb",
		"bucket_count":         3,
		"object_count":         42,
		"capacity_alert_pct":   90,
		"capacity_alert_fired": false,
		"created_at":           "2026-01-01T00:00:00Z",
		"updated_at":           "2026-01-01T00:00:00Z",
	})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: srv.ProviderConfig() + `
data "cloudops_object_store" "byname" {
  name = "seeded-store"
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("data.cloudops_object_store.byname", "id"),
					resource.TestCheckResourceAttr("data.cloudops_object_store.byname", "tier", "M"),
					resource.TestCheckResourceAttr("data.cloudops_object_store.byname", "status", "active"),
					resource.TestCheckResourceAttr("data.cloudops_object_store.byname", "endpoint_url", "http://192.0.2.5:8333"),
					resource.TestCheckResourceAttr("data.cloudops_object_store.byname", "bucket_count", "3"),
				),
			},
		},
	})
}
