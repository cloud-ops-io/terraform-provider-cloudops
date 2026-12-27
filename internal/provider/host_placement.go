package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// Where a database or a VM runs changes without Terraform: a failover or a
// switchover swaps a database's hosts, a move or an HA restart puts a VM on
// another one. The host attributes used to follow that, so the next plan saw a
// "changed" host, and that forces replacement: the data was destroyed.
//
// So a host attribute in the state is the host the CONFIG last asked for (or the
// one the platform picked when it asked for none), and Read never overwrites it.
// Where the resource runs now is in current_host_server_id and, for a
// database's standby, current_standby_host_server_id.
//
// A state written before this holds whatever host the last refresh saw, and an
// import has no config to go by. Such a state carries no mark (placementKey), and
// a host that differs from it is adopted with a warning, never a replacement.

// placementKey marks, in the resource's private state, that the host attributes
// came from a config. Set by Create and Update.
const placementKey = "host_from_config"

type privateReader interface {
	GetKey(ctx context.Context, key string) ([]byte, diag.Diagnostics)
}

type privateWriter interface {
	SetKey(ctx context.Context, key string, value []byte) diag.Diagnostics
}

func markPlacement(ctx context.Context, private privateWriter) diag.Diagnostics {
	return private.SetKey(ctx, placementKey, []byte(`true`))
}

func placementIsFromConfig(ctx context.Context, private privateReader) (bool, diag.Diagnostics) {
	value, diags := private.GetKey(ctx, placementKey)
	return string(value) == "true", diags
}

// replaceWhenHostReconfigured forces replacement when the user asks for another
// host, and only then. current is the attribute with the host in use now.
func replaceWhenHostReconfigured(current path.Path) planmodifier.String {
	return hostPlacementModifier{current: current}
}

type hostPlacementModifier struct {
	current path.Path
}

func (m hostPlacementModifier) Description(_ context.Context) string {
	return "Forces replacement when the configured host changes, not when the platform moved the resource."
}

func (m hostPlacementModifier) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (m hostPlacementModifier) PlanModifyString(ctx context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() || req.PlanValue.Equal(req.StateValue) {
		return // create, destroy, or the host that was asked for before
	}
	if req.PlanValue.IsUnknown() {
		// Comes from something this same apply creates or replaces.
		resp.RequiresReplace = true
		return
	}
	var current types.String
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, m.current, &current)...)
	fromConfig, diags := placementIsFromConfig(ctx, req.Private)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !req.PlanValue.IsNull() && req.PlanValue.Equal(current) {
		return // the config catches up with where it already runs
	}
	if fromConfig {
		resp.RequiresReplace = true
		return
	}
	resp.Diagnostics.AddAttributeWarning(req.Path, "Host not changed",
		fmt.Sprintf("The configuration says %s, the platform reports %s. This state was imported or written by an "+
			"older provider version, so the provider can't tell whether you changed the host or the platform moved "+
			"the resource. It assumes the platform did: this difference replaces and moves nothing, only the state is updated. "+
			"If you do want it on the configured host, replace it on purpose with "+
			"`terraform apply -replace=ADDRESS`. That destroys its data.",
			hostInWords(req.PlanValue), hostInWords(current)))
}

func hostInWords(v types.String) string {
	if v.IsNull() || v.IsUnknown() {
		return "no host"
	}
	return v.ValueString()
}
