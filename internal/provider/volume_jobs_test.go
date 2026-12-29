package provider

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/cloud-ops-io/terraform-provider-cloudops/internal/client"
	"github.com/cloud-ops-io/terraform-provider-cloudops/internal/fake"
)

// Attach, detach and resize return once the host job has ended, so that the next
// step is not refused; a failed job is an error with the host's reason.
func TestVolumeJobsAreWaitedFor(t *testing.T) {
	srv := fake.New()
	defer srv.Close()
	blockstoreRegisterFake(srv)
	c, ctx := lbTestClient(t, srv), context.Background()
	volume := func(fails bool) string {
		return srv.Seed(blockstoreVolumesPath, fake.Item{"id": map[bool]string{true: "bad", false: "good"}[fails],
			"status": "available", "size_bytes": int64(10) << 30, "transport": "local", "fail_jobs": fails})
	}

	good := volume(false)
	if v, err := c.AttachBlockVolume(ctx, good, "vm"); err != nil || v.Status != "attached" {
		t.Fatalf("attach: %+v, %v", v, err)
	}
	if v, err := c.DetachBlockVolume(ctx, good); err != nil || v.Status != "available" {
		t.Fatalf("detach: %+v, %v", v, err)
	}
	if v, err := c.ResizeBlockVolume(ctx, good, 20); err != nil || v.Status != "available" {
		t.Fatalf("resize: %+v, %v", v, err)
	}
	if err := c.DeleteBlockVolume(ctx, good); err != nil {
		t.Fatalf("delete: %v", err)
	}

	bad := volume(true)
	attached := func() string {
		srv.Seed(blockstoreVolumesPath, fake.Item{"id": bad, "status": "attached", "attached_to_server_id": "vm",
			"size_bytes": int64(10) << 30, "transport": "local", "fail_jobs": true})
		return bad
	}
	for reason, run := range map[string]func() (*client.BlockVolume, error){
		"no such device":     func() (*client.BlockVolume, error) { return c.AttachBlockVolume(ctx, volume(true), "vm") },
		"the pool is full":   func() (*client.BlockVolume, error) { return c.ResizeBlockVolume(ctx, volume(true), 20) },
		"the disk is in use": func() (*client.BlockVolume, error) { return c.DetachBlockVolume(ctx, attached()) },
	} {
		if _, err := run(); err == nil || !strings.Contains(err.Error(), reason) {
			t.Errorf("want an error with %q, got %v", reason, err)
		}
	}
}

// A run that is interrupted while the host attaches must leave the attachment in
// state, and the next one must wait for the host before it detaches.
func TestAnInterruptedAttachIsRemembered(t *testing.T) {
	srv := fake.New()
	defer srv.Close()
	blockstoreRegisterFake(srv)
	c := lbTestClient(t, srv)
	id := srv.Seed(blockstoreVolumesPath, fake.Item{"id": "vol", "status": "available",
		"size_bytes": int64(10) << 30, "transport": "local", "never_ends": true})
	r := &VolumeAttachmentResource{client: c}
	var s resource.SchemaResponse
	r.Schema(context.Background(), resource.SchemaRequest{}, &s)
	planned := tfsdk.Plan{Schema: s.Schema, Raw: tftypes.NewValue(s.Schema.Type().TerraformType(context.Background()), nil)}
	unknown := types.StringUnknown()
	if d := planned.Set(context.Background(), &VolumeAttachmentResourceModel{ID: unknown, VolumeID: types.StringValue(id),
		ServerID: types.StringValue("vm"), AttachmentDevice: unknown, Transport: unknown, ExportIQN: unknown,
		ExportPortal: unknown}); d.HasError() {
		t.Fatal(d)
	}

	ctx, interrupt := context.WithTimeout(context.Background(), time.Second)
	defer interrupt()
	created := resource.CreateResponse{State: tfsdk.State{Schema: s.Schema, Raw: planned.Raw.Copy()}}
	r.Create(ctx, resource.CreateRequest{Plan: planned}, &created)
	var got VolumeAttachmentResourceModel
	created.State.Get(context.Background(), &got)
	if !created.Diagnostics.HasError() || got.ID.ValueString() != "vol:vm" {
		t.Fatalf("want an error and the attachment in state, got %v and %q", created.Diagnostics, got.ID)
	}

	vol := srv.Get(blockstoreVolumesPath, id)
	delete(vol, "never_ends")
	srv.Seed(blockstoreVolumesPath, vol)
	deleted := resource.DeleteResponse{State: created.State}
	r.Delete(context.Background(), resource.DeleteRequest{State: created.State}, &deleted)
	if v := srv.Get(blockstoreVolumesPath, id); deleted.Diagnostics.HasError() || v["status"] != "available" {
		t.Fatalf("want it detached, got %v and %v", deleted.Diagnostics, v["status"])
	}
}

func TestACanceledRunDoesNotWaitForTheLoadBalancer(t *testing.T) {
	g := lbGateFor("busy")
	g.Lock()
	defer g.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if err := lbSave(ctx, nil, "busy", func() error { return nil }); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("save: %v", err)
	}
	if err := lbLock(ctx, g.TryLock); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("apply: %v", err)
	}
}
