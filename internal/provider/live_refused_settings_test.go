package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/cloud-ops-io/terraform-provider-cloudops/internal/client"
)

// liveNoSuchServer is a well-formed id that no tenant has. Every create this
// file sends names it, so a request the API should refuse and does not is still
// refused for its server, before a row exists or a job runs.
const liveNoSuchServer = "00000000-0000-4000-8000-000000000000"

// TestAccLiveSmokeRefusedSettings checks against a REAL tenant that the API and
// this provider refuse the same settings that have no effect, and that the rows
// the tenant already has can be read. It creates nothing and needs no server.
//
// Gated like TestAccLiveSmoke, and run by the same job (its -run pattern matches).
func TestAccLiveSmokeRefusedSettings(t *testing.T) {
	if os.Getenv("CLOUDOPS_ACC_LIVE") != "1" {
		t.Skip("live check skipped: set CLOUDOPS_ACC_LIVE=1 (plus CLOUDOPS_ENDPOINT and CLOUDOPS_API_TOKEN) to run against a real tenant")
	}
	endpoint, token := os.Getenv("CLOUDOPS_ENDPOINT"), os.Getenv("CLOUDOPS_API_TOKEN")
	if endpoint == "" || token == "" {
		t.Fatal("CLOUDOPS_ACC_LIVE=1 but CLOUDOPS_ENDPOINT/CLOUDOPS_API_TOKEN are not set")
	}
	c, err := client.New(client.Config{Endpoint: endpoint, Token: token})
	if err != nil {
		t.Fatalf("client config: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	name := fmt.Sprintf("qa-tfacc-live-%d", time.Now().UnixNano()%1_000_000_000)

	// Rows that exist: the new client must be able to read them.
	if _, err := c.ListDBInstances(ctx, ""); err != nil {
		t.Errorf("list databases: %v", err)
	}
	if _, err := c.ListObjectStores(ctx); err != nil {
		t.Errorf("list object stores: %v", err)
	}
	if _, err := c.ListBlockVolumes(ctx, ""); err != nil {
		t.Errorf("list volumes: %v", err)
	}
	if _, err := c.ListLoadBalancers(ctx); err != nil {
		t.Errorf("list load balancers: %v", err)
	}

	refusal := func(status int, engine string, change func(*client.DBInstanceCreate)) string {
		t.Helper()
		server := liveNoSuchServer
		in := client.DBInstanceCreate{
			Name: name, Engine: engine, InstanceClass: "db.small",
			Storage:        client.DBDataVolumeSpec{Preset: "standard", Backend: "local", SizeGB: 1, StorageType: "ssd"},
			BackupTarget:   client.DBBackupTargetSpec{Kind: "none"},
			HostServerID:   &server,
			MasterUsername: "qa_admin", MasterPassword: "Aa1-not-a-secret",
		}
		change(&in)
		made, err := c.CreateDBInstance(ctx, in)
		if err == nil {
			_ = c.DeleteDBInstance(ctx, made.ID)
			t.Fatalf("the API created database %s on a server that does not exist", made.ID)
		}
		var api *client.APIError
		if !errors.As(err, &api) || api.StatusCode != status {
			t.Fatalf("want a %d from the API, got: %v", status, err)
		}
		return api.Detail
	}

	// First the request without any such setting. It must fail for its server
	// (a 404): only then do the requests below prove that a setting was the reason.
	if got := refusal(http.StatusNotFound, "postgresql", func(*client.DBInstanceCreate) {}); !strings.Contains(got, "host not found") {
		t.Fatalf("the request without unused settings was refused for another reason: %s", got)
	}

	pool, window, off, dir := liveNoSuchServer, "mon:01:00-mon:02:00", false, "/srv/qa-tfacc-live"
	for _, tc := range []struct {
		setting, engine, want string
		change                func(*client.DBInstanceCreate)
	}{
		{"storage.backend", "postgresql", "own disk", func(in *client.DBInstanceCreate) { in.Storage.Backend = "zfs" }},
		{"storage.pool_id", "postgresql", "own disk", func(in *client.DBInstanceCreate) { in.Storage.PoolID = &pool }},
		{"storage.storage_type", "postgresql", "own disk", func(in *client.DBInstanceCreate) { in.Storage.StorageType = "nvme" }},
		{"storage.data_dir", "mysql", "/var/lib/mysql", func(in *client.DBInstanceCreate) { in.Storage.DataDir = &dir }},
		{"preferred_maintenance_window", "postgresql", "preferred_maintenance_window cannot be set", func(in *client.DBInstanceCreate) { in.PreferredMaintenanceWindow = &window }},
		{"auto_minor_version_upgrade", "postgresql", "auto_minor_version_upgrade cannot be set", func(in *client.DBInstanceCreate) { in.AutoMinorVersionUpgrade = &off }},
	} {
		if got := refusal(http.StatusBadRequest, tc.engine, tc.change); !strings.Contains(got, tc.want) {
			t.Errorf("%s: want a refusal with %q, got: %s", tc.setting, tc.want, got)
		}
	}

	// The provider refuses the same things in the plan, so nothing is sent.
	db := func(extra, storage string) string {
		return fmt.Sprintf(`
resource "cloudops_db_instance" "live" {
  name            = %q
  engine          = "postgresql"
  host_server_id  = %q
  storage         = { size_gb = 1%s }
  master_username = "qa_admin"
  master_password = "Aa1-not-a-secret"
%s
}
`, name, liveNoSuchServer, storage, extra)
	}
	steps := []resource.TestStep{}
	for _, tc := range []struct{ config, want string }{
		{db("", `, backend = "zfs", pool_id = "tank"`), `This storage choice is not set up`},
		{db(`  parameter_group = "mine"`, ""), `This setting has no effect`},
		{fmt.Sprintf(`
resource "cloudops_object_store" "live" {
  name         = %q
  tier         = "S"
  node_configs = [{ server_id = %q }]
  quota_bytes  = 1073741824
}
`, name, liveNoSuchServer), `This setting is not available yet`},
		{fmt.Sprintf(`
resource "cloudops_block_volume" "live" {
  name       = %q
  pool_id    = %q
  size_gb    = 1
  iops_limit = 500
}
`, name, liveNoSuchServer), `Volume limits are not applied`},
	} {
		steps = append(steps, resource.TestStep{
			Config:      "provider \"cloudops\" {} # endpoint/token from env\n" + tc.config,
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(tc.want),
		})
	}
	resource.Test(t, resource.TestCase{ProtoV6ProviderFactories: testProtoV6ProviderFactories, Steps: steps})

	// Nothing may be left, whatever was answered above.
	dbs, err := c.ListDBInstances(ctx, "")
	if err != nil {
		t.Fatalf("list databases after the check: %v", err)
	}
	for _, d := range dbs {
		if d.Name == name {
			t.Errorf("database %s is in the tenant after the check", d.ID)
		}
	}
}
