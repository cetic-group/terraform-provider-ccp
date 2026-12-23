package appgwtargetgroup

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// hcEnabledDefault plans hc_enabled when the configuration leaves it out:
// true for a pool of servers (the historical default), false for a bucket
// target, which the platform never probes. kind is read from the
// configuration: left out, it means upstream. While it is unknown, the value
// stays unknown and the API response decides.
type hcEnabledDefault struct{}

func (hcEnabledDefault) Description(context.Context) string {
	return "Defaults to true for an upstream target group and to false for a bucket target group."
}

func (m hcEnabledDefault) MarkdownDescription(ctx context.Context) string { return m.Description(ctx) }

func (hcEnabledDefault) PlanModifyBool(ctx context.Context, req planmodifier.BoolRequest, resp *planmodifier.BoolResponse) {
	if !req.ConfigValue.IsNull() {
		return
	}
	var kind types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("kind"), &kind)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if kind.IsUnknown() {
		resp.PlanValue = types.BoolUnknown()
		return
	}
	resp.PlanValue = types.BoolValue(kind.ValueString() != kindBucket)
}
