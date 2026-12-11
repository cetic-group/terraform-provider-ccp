// Package monitorprobe implements the ccp_monitor_probe Terraform resource
// (cetic-cloud-platform#2224, #2291): an address whose availability is
// watched by a CCP Monitor workspace, from the Internet (`public`) or from
// the inside of a VPC (`private`).
//
// API: `GET|POST /v1/monitor/workspaces/{ws}/probes`, `PATCH|DELETE
// …/probes/{id}`; no GET for a single address. `kind`, `scope` and `vpc_id`
// cannot be changed: they force replacement.
//
// The API rewrites `target` (`https://Example.com` → `https://example.com/`).
// The configured spelling stays in `target`; the stored one is kept in
// `normalized_target`, and only a change of the latter is drift.
package monitorprobe

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/cetic-group/terraform-provider-ccp/internal/client"
	"github.com/cetic-group/terraform-provider-ccp/internal/resources/monitorworkspace"
	"github.com/cetic-group/terraform-provider-ccp/internal/trimmedstring"
	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/listplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ resource.Resource                   = (*probeResource)(nil)
	_ resource.ResourceWithConfigure      = (*probeResource)(nil)
	_ resource.ResourceWithImportState    = (*probeResource)(nil)
	_ resource.ResourceWithValidateConfig = (*probeResource)(nil)
)

const (
	scopePublic  = "public"
	scopePrivate = "private"
)

var reUUID = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func New() resource.Resource { return &probeResource{} }

type probeResource struct{ client *client.Client }

type probeModel struct {
	ID               types.String        `tfsdk:"id"`
	WorkspaceID      types.String        `tfsdk:"workspace_id"`
	Name             trimmedstring.Value `tfsdk:"name"`
	Kind             types.String        `tfsdk:"kind"`
	Target           types.String        `tfsdk:"target"`
	IntervalSeconds  types.Int64         `tfsdk:"interval_seconds"`
	Enabled          types.Bool          `tfsdk:"enabled"`
	Scope            types.String        `tfsdk:"scope"`
	VPCID            types.String        `tfsdk:"vpc_id"`
	NormalizedTarget types.String        `tfsdk:"normalized_target"`
	TesterStatus     types.String        `tfsdk:"tester_status"`
	TesterIPs        types.List          `tfsdk:"tester_ips"`
	CreatedAt        types.String        `tfsdk:"created_at"`
}

func (r *probeResource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = "ccp_monitor_probe"
}

func (r *probeResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "An address whose availability is watched by a `ccp_monitor_workspace`: a web site " +
			"or a TCP port, tested from the Internet (`public`) or from the inside of a VPC (`private`).",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Server-assigned UUID.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"workspace_id": schema.StringAttribute{
				MarkdownDescription: "UUID of the `ccp_monitor_workspace` (which must be `active`). Forces replacement.",
				Required:            true,
				PlanModifiers:       []planmodifier.String{monitorworkspace.RequiresReplaceUnlessCase()},
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "Name, unique within the workspace (1 to 100 characters). Leading and " +
					"trailing whitespace is ignored.",
				Required:   true,
				CustomType: trimmedstring.Type{},
				Validators: []validator.String{stringvalidator.UTF8LengthBetween(1, 100)},
			},
			"kind": schema.StringAttribute{
				MarkdownDescription: "`http` (default) or `tcp`. Forces replacement.",
				Optional:            true,
				Computed:            true,
				Default:             stringdefault.StaticString("http"),
				Validators:          []validator.String{stringvalidator.OneOf("http", "tcp")},
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"target": schema.StringAttribute{
				MarkdownDescription: "Address: `https://…` or `http://…` for `http`, `host:port` for `tcp`.",
				Required:            true,
				Validators:          []validator.String{stringvalidator.UTF8LengthBetween(1, 500)},
			},
			"interval_seconds": schema.Int64Attribute{
				MarkdownDescription: "Seconds between two tests, `60` (default) or `300`.",
				Optional:            true,
				Computed:            true,
				Default:             int64default.StaticInt64(60),
				Validators:          []validator.Int64{int64validator.OneOf(60, 300)},
			},
			"enabled": schema.BoolAttribute{
				MarkdownDescription: "`false` pauses the tests (a paused private address is still billed). " +
					"Defaults to `true`.",
				Optional: true,
				Computed: true,
				Default:  booldefault.StaticBool(true),
			},
			"scope": schema.StringAttribute{
				MarkdownDescription: "`public` (default): tested from the Internet. `private`: tested from the " +
					"inside of `vpc_id`. Forces replacement.",
				Optional:      true,
				Computed:      true,
				Default:       stringdefault.StaticString(scopePublic),
				Validators:    []validator.String{stringvalidator.OneOf(scopePublic, scopePrivate)},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"vpc_id": schema.StringAttribute{
				MarkdownDescription: "UUID of the `ccp_vpc` a `private` address is tested from, in the region of " +
					"the workspace. Required when `scope` is `private`, forbidden otherwise. Forces replacement.",
				Optional:      true,
				Validators:    []validator.String{stringvalidator.RegexMatches(reUUID, "must be a UUID")},
				PlanModifiers: []planmodifier.String{monitorworkspace.RequiresReplaceUnlessCase()},
			},
			"normalized_target": schema.StringAttribute{
				MarkdownDescription: "Address as stored by the platform (lowercase host, default port removed…).",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{keepUnlessTargetChanges{}},
			},
			"tester_status": schema.StringAttribute{
				MarkdownDescription: "Private address: status of the VPC's tester (`creating`, `active`, " +
					"`stopped`, `error`, `deleting`), otherwise null.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"tester_ips": schema.ListAttribute{
				MarkdownDescription: "Private address: IP addresses of the VPC's tester, to allow in your " +
					"firewall. Empty until the tester is created, and for a public address.",
				Computed:      true,
				ElementType:   types.StringType,
				PlanModifiers: []planmodifier.List{listplanmodifier.UseStateForUnknown()},
			},
			"created_at": schema.StringAttribute{
				MarkdownDescription: "RFC 3339 creation time.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

// keepUnlessTargetChanges plans `normalized_target` as unchanged unless
// `target` changes.
type keepUnlessTargetChanges struct{}

func (keepUnlessTargetChanges) Description(context.Context) string {
	return "Unknown only when target changes."
}

func (m keepUnlessTargetChanges) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (keepUnlessTargetChanges) PlanModifyString(ctx context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if req.State.Raw.IsNull() || !req.PlanValue.IsUnknown() {
		return
	}
	var planned, prior types.String
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("target"), &planned)...)
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("target"), &prior)...)
	if planned.Equal(prior) {
		resp.PlanValue = req.StateValue
	}
}

// ValidateConfig refuses at plan time what the platform would refuse at
// apply time: a VPC is required for a private address, and only for it.
func (r *probeResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var scope, vpc types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("scope"), &scope)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("vpc_id"), &vpc)...)
	if resp.Diagnostics.HasError() || scope.IsUnknown() || vpc.IsUnknown() {
		return
	}
	switch private := scope.ValueString() == scopePrivate; {
	case private && vpc.IsNull():
		resp.Diagnostics.AddAttributeError(path.Root("vpc_id"), "Missing vpc_id",
			"A private address is tested from a VPC: set vpc_id.")
	case !private && !vpc.IsNull():
		resp.Diagnostics.AddAttributeError(path.Root("vpc_id"), "Unexpected vpc_id",
			"vpc_id only applies to a private address: set scope = \"private\".")
	}
}

func (r *probeResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	c, ok := req.ProviderData.(*client.Client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data type", fmt.Sprintf("Got %T", req.ProviderData))
		return
	}
	r.client = c
}

// applyComputed copies what the platform alone decides. The arguments keep
// their planned value.
func applyComputed(m *probeModel, p *client.MonitorProbe) {
	m.ID = types.StringValue(p.ID)
	m.NormalizedTarget = types.StringValue(p.Target)
	m.TesterStatus = types.StringPointerValue(p.TesterStatus)
	ips := make([]string, 0, len(p.TesterIPs))
	ips = append(ips, p.TesterIPs...)
	m.TesterIPs, _ = types.ListValueFrom(context.Background(), types.StringType, ips)
	m.CreatedAt = types.StringValue(p.CreatedAt)
}

// applyRead copies the whole server side into a prior state.
func applyRead(m *probeModel, p *client.MonitorProbe) {
	// A null target is an import; otherwise it only follows a real change.
	if m.Target.IsNull() || m.NormalizedTarget.ValueString() != p.Target {
		m.Target = types.StringValue(p.Target)
	}
	m.Name = trimmedstring.NewValue(p.Name)
	m.Kind = types.StringValue(p.Kind)
	m.IntervalSeconds = types.Int64Value(p.IntervalSeconds)
	m.Enabled = types.BoolValue(p.Enabled)
	switch {
	case p.Scope != "":
		m.Scope = types.StringValue(p.Scope)
		if p.VPCID == nil || !strings.EqualFold(m.VPCID.ValueString(), *p.VPCID) {
			m.VPCID = types.StringPointerValue(p.VPCID)
		}
	case m.Scope.IsNull():
		m.Scope = types.StringValue(scopePublic)
		// Otherwise a platform without #2291 (rollback) says nothing of them:
		// the state stands, or a private address would be replaced.
	}
	applyComputed(m, p)
}

func (r *probeResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan probeModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := client.MonitorProbeCreateRequest{
		Name:            plan.Name.ValueString(),
		Kind:            plan.Kind.ValueString(),
		Target:          plan.Target.ValueString(),
		IntervalSeconds: plan.IntervalSeconds.ValueInt64(),
	}
	if plan.Scope.ValueString() == scopePrivate {
		body.Scope = plan.Scope.ValueStringPointer()
		body.VPCID = plan.VPCID.ValueStringPointer()
	}
	ws := plan.WorkspaceID.ValueString()
	p, err := r.client.CreateMonitorProbe(ctx, ws, body)
	if err != nil {
		resp.Diagnostics.AddError("Failed to create monitor probe", err.Error())
		return
	}
	// The tester of a private address is created in the background: its
	// status and addresses are read at the next refresh, not waited for.
	applyComputed(&plan, p)
	if !plan.Enabled.ValueBool() {
		// The API always creates an active address. Recorded first: if the
		// pause fails, the address is not lost.
		resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
		paused, err := r.client.UpdateMonitorProbe(ctx, ws, p.ID, client.MonitorProbeUpdateRequest{
			Enabled: plan.Enabled.ValueBoolPointer()})
		if err != nil {
			resp.Diagnostics.AddError("The monitor probe was created but could not be paused", err.Error())
			return
		}
		applyComputed(&plan, paused)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *probeResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state probeModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	list, err := r.client.ListMonitorProbes(ctx, state.WorkspaceID.ValueString())
	if err != nil {
		if client.IsNotFound(err) { // the workspace is gone
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Failed to read monitor probes", err.Error())
		return
	}
	for i := range list {
		if strings.EqualFold(list[i].ID, state.ID.ValueString()) {
			applyRead(&state, &list[i])
			resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
			return
		}
	}
	resp.State.RemoveResource(ctx)
}

func (r *probeResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state probeModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// Only what changed. Sent empty after a mere change of case of a UUID:
	// the platform then returns the address unchanged.
	var body client.MonitorProbeUpdateRequest
	if !plan.Name.Equal(state.Name) {
		body.Name = plan.Name.ValueStringPointer()
	}
	if !plan.Target.Equal(state.Target) {
		body.Target = plan.Target.ValueStringPointer()
	}
	if !plan.IntervalSeconds.Equal(state.IntervalSeconds) {
		body.IntervalSeconds = plan.IntervalSeconds.ValueInt64Pointer()
	}
	if !plan.Enabled.Equal(state.Enabled) {
		body.Enabled = plan.Enabled.ValueBoolPointer()
	}
	p, err := r.client.UpdateMonitorProbe(ctx, state.WorkspaceID.ValueString(), state.ID.ValueString(), body)
	if err != nil {
		resp.Diagnostics.AddError("Failed to update monitor probe", err.Error())
		return
	}
	applyComputed(&plan, p)
	// Planned as unchanged, so that a rename does not recreate the firewall
	// rules built on them: they only move at a refresh.
	plan.TesterStatus, plan.TesterIPs = state.TesterStatus, state.TesterIPs
	if body.Target == nil {
		// Same, and an address changed outside Terraform since the last
		// refresh must remain visible as drift.
		plan.NormalizedTarget = state.NormalizedTarget
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *probeResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state probeModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.client.DeleteMonitorProbe(ctx, state.WorkspaceID.ValueString(), state.ID.ValueString())
	if err != nil && !client.IsNotFound(err) {
		resp.Diagnostics.AddError("Failed to delete monitor probe", err.Error())
	}
}

// ImportState parses `<workspace_id>/<probe_id>`.
func (r *probeResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	ws, id, ok := strings.Cut(req.ID, "/")
	if !ok || ws == "" || id == "" {
		resp.Diagnostics.AddError("Invalid import ID",
			"Expected `<workspace_id>/<probe_id>`, got: "+req.ID)
		return
	}
	// The API renders UUIDs in lowercase.
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("workspace_id"), strings.ToLower(ws))...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), strings.ToLower(id))...)
}
