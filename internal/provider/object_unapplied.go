package provider

import (
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
)

// objectSetting is a setting of a store or bucket that is saved and never applied.
// off is the value that switches it off, saved what the store or bucket already has.
type objectSetting struct {
	name             string
	want, off, saved attr.Value
}

// refuseUnappliedObjectSettings refuses such a setting while planning. The API refuses
// it too, but for a new store only in the second of the two calls that make one: the
// store then exists, and every apply would replace it. A saved value may stay. For a
// new object, also the one a replacement creates, saved is the off value.
func refuseUnappliedObjectSettings(diags *diag.Diagnostics, settings ...objectSetting) {
	for _, s := range settings {
		if s.want.IsNull() || s.want.IsUnknown() || s.want.Equal(s.off) || s.want.Equal(s.saved) {
			continue
		}
		advice := "Leave it out."
		if !s.saved.Equal(s.off) {
			advice = fmt.Sprintf("Put the saved value back: %s.", s.saved)
		}
		diags.AddAttributeError(path.Root(s.name), "This setting is not available yet",
			fmt.Sprintf("CloudOps does not apply %s on the object store, so it would have no effect. %s", s.name, advice))
	}
}
