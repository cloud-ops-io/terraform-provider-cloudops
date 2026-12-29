package provider

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/cloud-ops-io/terraform-provider-cloudops/internal/fake"
)

// objectstoreBucketsPath is the bucket collection under the fixed test store.
func objectstoreBucketsPath() string {
	return "/api/object-stores/" + objectstoreTestStoreID + "/buckets"
}

// objectstoreRegisterBucketsFake registers the bucket sub-collection of the
// fixed test store.
func objectstoreRegisterBucketsFake(s *fake.Server) {
	s.Register(fake.Collection{
		Path:         objectstoreBucketsPath(),
		ListEnvelope: "buckets",
		OnCreate: func(item fake.Item) {
			item["object_store_id"] = objectstoreTestStoreID
			item["owner"] = "alice@test"
			item["size_bytes"] = 0
			item["object_count"] = 0
		},
	})
}

// objectstoreCompositeImportID builds "attr:id" import ids from state.
func objectstoreCompositeImportID(resourceName, parentAttr string) resource.ImportStateIdFunc {
	return func(s *terraform.State) (string, error) {
		rs, ok := s.RootModule().Resources[resourceName]
		if !ok {
			return "", fmt.Errorf("resource %s not found in state", resourceName)
		}
		return rs.Primary.Attributes[parentAttr] + ":" + rs.Primary.ID, nil
	}
}

func TestAccObjectBucketResource(t *testing.T) {
	srv := fake.New()
	defer srv.Close()
	objectstoreRegisterBucketsFake(srv)

	createConfig := srv.ProviderConfig() + fmt.Sprintf(`
resource "cloudops_object_bucket" "test" {
  object_store_id    = %q
  name               = "assets"
  tags = {
    team = "media"
  }
  lifecycle_rules = jsonencode([{ days = 30, prefix = "logs/" }])
}
`, objectstoreTestStoreID)

	updateConfig := srv.ProviderConfig() + fmt.Sprintf(`
resource "cloudops_object_bucket" "test" {
  object_store_id    = %q
  name               = "assets"
  tags = {
    team = "media"
    env  = "prod"
  }
  lifecycle_rules = jsonencode([{ days = 7, prefix = "tmp/" }])
}
`, objectstoreTestStoreID)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{ // Create (lifecycle rules applied via the follow-up PATCH).
				Config: createConfig,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttrSet("cloudops_object_bucket.test", "id"),
					resource.TestCheckResourceAttr("cloudops_object_bucket.test", "name", "assets"),
					resource.TestCheckResourceAttr("cloudops_object_bucket.test", "versioning_enabled", "false"),
					resource.TestCheckResourceAttr("cloudops_object_bucket.test", "encryption_enabled", "true"),
					resource.TestCheckResourceAttr("cloudops_object_bucket.test", "public_read", "false"),
					resource.TestCheckResourceAttr("cloudops_object_bucket.test", "storage_class", "standard"),
					resource.TestCheckNoResourceAttr("cloudops_object_bucket.test", "quota_bytes"),
					resource.TestCheckResourceAttr("cloudops_object_bucket.test", "tags.team", "media"),
					resource.TestCheckResourceAttr("cloudops_object_bucket.test", "lifecycle_rules", `[{"days":30,"prefix":"logs/"}]`),
					resource.TestCheckResourceAttr("cloudops_object_bucket.test", "owner", "alice@test"),
				),
			},
			{ // Import round-trip via composite "<store>:<bucket>" id.
				ResourceName:      "cloudops_object_bucket.test",
				ImportState:       true,
				ImportStateVerify: true,
				ImportStateIdFunc: objectstoreCompositeImportID("cloudops_object_bucket.test", "object_store_id"),
			},
			{ // In-place update: tags, lifecycle rules.
				Config: updateConfig,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("cloudops_object_bucket.test", "tags.env", "prod"),
					resource.TestCheckResourceAttr("cloudops_object_bucket.test", "lifecycle_rules", `[{"days":7,"prefix":"tmp/"}]`),
				),
			},
		},
	})

	if n := srv.Len(objectstoreBucketsPath()); n != 0 {
		t.Fatalf("expected destroy to remove all buckets, %d left", n)
	}
}

// Nothing applies these on the store: a new one is refused while planning, also for the
// bucket a replacement would create, and one saved earlier may stay.
func TestAccObjectBucketUnappliedSettings(t *testing.T) {
	srv := fake.New()
	defer srv.Close()
	objectstoreRegisterBucketsFake(srv)
	refused := regexp.MustCompile(`This setting is not available yet`)
	config := func(name, extra string) string {
		return srv.ProviderConfig() + fmt.Sprintf(`
resource "cloudops_object_bucket" "test" {
  object_store_id = %q
  name            = %q
%s
}
`, objectstoreTestStoreID, name, extra)
	}
	settings := map[string]any{"versioning_enabled": true, "public_read": true, "storage_class": "cold", "quota_bytes": 5368709120.0}
	const all = "  versioning_enabled = true\n  public_read = true\n  storage_class = \"cold\"\n  quota_bytes = 5368709120\n"
	unchanged := resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}}

	var steps []resource.TestStep
	for _, one := range strings.Split(strings.TrimSpace(all), "\n") {
		steps = append(steps, resource.TestStep{Config: config("assets", one), ExpectError: refused})
	}
	steps = append(steps,
		resource.TestStep{
			PreConfig: func() {
				if n := srv.Len(objectstoreBucketsPath()); n != 0 {
					t.Fatalf("a refused setting left %d buckets behind", n)
				}
			},
			Config: config("assets", ""),
		},
		resource.TestStep{Config: config("assets", all), ExpectError: refused},
		resource.TestStep{ // What an earlier version of the provider saved: no change planned.
			PreConfig: func() {
				for field, value := range settings {
					srv.SetAll(objectstoreBucketsPath(), field, value)
				}
			},
			Config: config("assets", all), ConfigPlanChecks: unchanged,
		},
		resource.TestStep{Config: config("assets", all+"  tags = { team = \"media\" }\n")},
		resource.TestStep{Config: config("renamed", all), ExpectError: refused},
		resource.TestStep{
			PreConfig: func() {
				if n := srv.Len(objectstoreBucketsPath()); n != 1 {
					t.Fatalf("the refused replacement left %d buckets, not the old one", n)
				}
			},
			Config: config("assets", "  quota_bytes = 5368709120\n"),
			Check:  resource.TestCheckResourceAttr("cloudops_object_bucket.test", "versioning_enabled", "false"),
		},
	)
	resource.Test(t, resource.TestCase{ProtoV6ProviderFactories: testProtoV6ProviderFactories, Steps: steps})
}
