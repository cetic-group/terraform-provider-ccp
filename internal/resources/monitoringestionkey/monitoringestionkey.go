// Package monitoringestionkey implements the ccp_monitor_ingestion_key
// Terraform resource (cetic-cloud-platform#2223): a key of a CCP Monitor
// workspace, to send data to it (`ingest`) or to read it (`read`).
//
// API: `GET|POST /v1/monitor/workspaces/{ws}/keys`, `POST …/keys/{id}/rotate`,
// `DELETE …/keys/{id}` (revocation); no GET for a single key, no PATCH:
// everything but the token forces replacement.
//
// The token is returned by the creation and the rotation only. A revoked key
// is still listed by the API, with `revoked_at`: it is gone for Terraform.
package monitoringestionkey

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/cetic-group/terraform-provider-ccp/internal/client"
	"github.com/cetic-group/terraform-provider-ccp/internal/resources/monitorworkspace"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ resource.Resource                = (*keyResource)(nil)
	_ resource.ResourceWithConfigure   = (*keyResource)(nil)
	_ resource.ResourceWithImportState = (*keyResource)(nil)
)

var reUUID = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func New() resource.Resource { return &keyResource{} }

type keyResource struct{ client *client.Client }

type keyModel struct {
	ID              types.String `tfsdk:"id"`
	WorkspaceID     types.String `tfsdk:"workspace_id"`
	Name            types.String `tfsdk:"name"`
	Signals         types.Set    `tfsdk:"signals"`
	Kind            types.String `tfsdk:"kind"`
	RotationTrigger types.String `tfsdk:"rotation_trigger"`
	Token           types.String `tfsdk:"token"`
	Prefix          types.String `tfsdk:"prefix"`
	CreatedAt       types.String `tfsdk:"created_at"`
	RotatedAt       types.String `tfsdk:"rotated_at"`
}

func (r *keyResource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = "ccp_monitor_ingestion_key"
}

func (r *keyResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	keep := []planmodifier.String{keepUnlessRotated{}}
	resp.Schema = schema.Schema{
		MarkdownDescription: "A key of a `ccp_monitor_workspace`, to send metrics, logs and traces to it " +
			"(`ingest`) or to read them (`read`). The token is stored in the Terraform state.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Server-assigned UUID. Unchanged by a rotation.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"workspace_id": schema.StringAttribute{
				MarkdownDescription: "UUID of the `ccp_monitor_workspace` (which must be `active`). Forces replacement.",
				Required:            true,
				Validators:          []validator.String{stringvalidator.RegexMatches(reUUID, "must be a UUID")},
				PlanModifiers:       []planmodifier.String{monitorworkspace.RequiresReplaceUnlessCase()},
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "Name (1 to 100 characters), not necessarily unique. Forces replacement.",
				Required:            true,
				Validators:          []validator.String{stringvalidator.UTF8LengthBetween(1, 100)},
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"signals": schema.SetAttribute{
				MarkdownDescription: "Signals the key gives access to, at least one of `metrics`, `logs` and " +
					"`traces`. Forces replacement.",
				Required:    true,
				ElementType: types.StringType,
				Validators: []validator.Set{
					setvalidator.SizeAtLeast(1),
					setvalidator.ValueStringsAre(stringvalidator.OneOf("metrics", "logs", "traces")),
				},
				PlanModifiers: []planmodifier.Set{setplanmodifier.RequiresReplace()},
			},
			"kind": schema.StringAttribute{
				MarkdownDescription: "`ingest` (default): the key sends data. `read`: it reads them. Forces replacement.",
				Optional:            true,
				Computed:            true,
				Default:             stringdefault.StaticString("ingest"),
				Validators:          []validator.String{stringvalidator.OneOf("ingest", "read")},
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"rotation_trigger": schema.StringAttribute{
				MarkdownDescription: "Any value: setting or changing it rotates the key in place. The former token " +
					"stops working within 30 seconds. Removing it does nothing.",
				Optional: true,
			},
			"token": schema.StringAttribute{
				MarkdownDescription: "The key itself, kept in the state. Null after an import, or after a rotation " +
					"made outside Terraform.",
				Computed:      true,
				Sensitive:     true,
				PlanModifiers: keep,
			},
			"prefix": schema.StringAttribute{
				MarkdownDescription: "First 16 characters of the token, as shown in the console.",
				Computed:            true,
				PlanModifiers:       keep,
			},
			"created_at": schema.StringAttribute{
				MarkdownDescription: "RFC 3339 creation time.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"rotated_at": schema.StringAttribute{
				MarkdownDescription: "RFC 3339 time of the last rotation, otherwise null.",
				Computed:            true,
				PlanModifiers:       keep,
			},
		},
	}
}

// keepUnlessRotated plans as unchanged, null included, what only a rotation
// changes.
type keepUnlessRotated struct{}

func (keepUnlessRotated) Description(context.Context) string {
	return "Unknown only when rotation_trigger is set or changes."
}

func (m keepUnlessRotated) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (keepUnlessRotated) PlanModifyString(ctx context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	var planned, prior types.String
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("rotation_trigger"), &planned)...)
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("rotation_trigger"), &prior)...)
	if !resp.Diagnostics.HasError() && !rotates(planned, prior) {
		resp.PlanValue = req.StateValue
	}
}

// rotates tells whether the key must be rotated. An unknown trigger may.
func rotates(planned, prior types.String) bool {
	return !planned.IsNull() && !planned.Equal(prior)
}

func (r *keyResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

// isGone tells a missing workspace or key from CCP Monitor being disabled on
// the platform, also a 404: the key then still exists.
func isGone(err error) bool {
	return client.IsNotFound(err) && !client.HasCode(err, "module_disabled")
}

// applySecret copies what the creation and the rotation return.
func applySecret(m *keyModel, k *client.MonitorKey) {
	m.Token = types.StringValue(k.Token)
	m.Prefix = types.StringValue(k.Prefix)
	m.RotatedAt = types.StringPointerValue(k.RotatedAt)
}

func find(list []client.MonitorKey, id string) *client.MonitorKey {
	for i := range list {
		if strings.EqualFold(list[i].ID, id) {
			return &list[i]
		}
	}
	return nil
}

// rotatedSince tells whether the API reports a rotation later than the one in
// the state. An earlier one is a stale answer, not a rotation.
func rotatedSince(api *string, state types.String) bool {
	if api == nil {
		return false
	}
	if state.IsNull() {
		return true
	}
	a, errA := time.Parse(time.RFC3339, *api)
	s, errS := time.Parse(time.RFC3339, state.ValueString())
	if errA != nil || errS != nil {
		return *api != state.ValueString()
	}
	return a.After(s)
}

// recentCreation is how long a key that the platform does not list yet stays
// in the state: the list may lag behind a creation, and dropping the key would
// lose its token for good and leave it live, outside Terraform.
const recentCreation = 5 * time.Minute

// privateCreatedAt keeps, in the private state, when this machine created the
// key. The window is measured on that clock alone: comparing the server's
// created_at to the local clock would shrink it by any clock skew.
const privateCreatedAt = "created_at_local"

// createdAt tells when the key was created: the local time saved at creation,
// or, for a state written before it existed, the server's created_at.
func createdAt(ctx context.Context, req resource.ReadRequest, state *keyModel) (time.Time, error) {
	if raw, diags := req.Private.GetKey(ctx, privateCreatedAt); !diags.HasError() && len(raw) > 0 {
		var local string
		if json.Unmarshal(raw, &local) == nil {
			if t, err := time.Parse(time.RFC3339Nano, local); err == nil {
				return t, nil
			}
		}
	}
	return time.Parse(time.RFC3339, state.CreatedAt.ValueString())
}

func removeUnlessRecent(ctx context.Context, req resource.ReadRequest, state *keyModel, resp *resource.ReadResponse,
	workspaceGone bool) {
	created, err := createdAt(ctx, req, state)
	if err != nil || time.Since(created).Abs() > recentCreation {
		resp.State.RemoveResource(ctx)
		return
	}
	what := "the platform does not list it yet"
	if workspaceGone {
		what = "the platform does not find its workspace yet"
	}
	resp.Diagnostics.AddWarning("Monitor key not listed yet",
		fmt.Sprintf("The key %q was just created and %s: it is kept in the state. If it was deleted, "+
			"a refresh in a few minutes will notice it.", state.Name.ValueString(), what))
}

func (r *keyResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan keyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := client.MonitorKeyCreateRequest{Name: plan.Name.ValueString(), Kind: plan.Kind.ValueString()}
	resp.Diagnostics.Append(plan.Signals.ElementsAs(ctx, &body.Signals, false)...)
	if resp.Diagnostics.HasError() {
		return
	}
	k, err := r.client.CreateMonitorKey(ctx, plan.WorkspaceID.ValueString(), body)
	if err != nil {
		resp.Diagnostics.AddError("Failed to create monitor key", err.Error())
		return
	}
	plan.ID = types.StringValue(k.ID)
	plan.CreatedAt = types.StringValue(k.CreatedAt)
	applySecret(&plan, k)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	if local, err := json.Marshal(time.Now().UTC().Format(time.RFC3339Nano)); err == nil {
		resp.Diagnostics.Append(resp.Private.SetKey(ctx, privateCreatedAt, local)...)
	}
}

func (r *keyResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state keyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	list, err := r.client.ListMonitorKeys(ctx, state.WorkspaceID.ValueString())
	if err != nil {
		if isGone(err) { // the workspace is gone
			removeUnlessRecent(ctx, req, &state, resp, true)
			return
		}
		resp.Diagnostics.AddError("Failed to read monitor keys", err.Error())
		return
	}
	k := find(list, state.ID.ValueString())
	if k == nil {
		removeUnlessRecent(ctx, req, &state, resp, false)
		return
	}
	if k.RevokedAt != nil {
		resp.State.RemoveResource(ctx)
		return
	}
	state.Name = types.StringValue(k.Name)
	state.Kind = types.StringValue(k.Kind)
	state.CreatedAt = types.StringValue(k.CreatedAt)
	signals, diags := types.SetValueFrom(ctx, types.StringType, k.Signals)
	resp.Diagnostics.Append(diags...)
	state.Signals = signals
	if state.Prefix.IsNull() || rotatedSince(k.RotatedAt, state.RotatedAt) {
		if !state.Token.IsNull() {
			// The stored token is dead. Not rotated again on its own: that
			// would cut off whoever uses the new one.
			state.Token = types.StringNull()
			resp.Diagnostics.AddWarning("Monitor key rotated outside Terraform",
				fmt.Sprintf("The token of the key %q no longer works and the new one cannot be read: "+
					"`token` is now null. Change `rotation_trigger` to issue another one.", k.Name))
		}
		state.Prefix = types.StringValue(k.Prefix)
		state.RotatedAt = types.StringPointerValue(k.RotatedAt)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update only ever rotates: every other change forces replacement, or is a
// mere change of case of workspace_id.
func (r *keyResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state keyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// Unknown in the plan when the trigger was.
	plan.Token, plan.Prefix, plan.RotatedAt = state.Token, state.Prefix, state.RotatedAt
	if rotates(plan.RotationTrigger, state.RotationTrigger) {
		k, err := r.client.RotateMonitorKey(ctx, state.WorkspaceID.ValueString(), state.ID.ValueString())
		if err != nil {
			resp.Diagnostics.AddError("Failed to rotate monitor key", err.Error())
			return
		}
		applySecret(&plan, k)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *keyResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state keyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.client.RevokeMonitorKey(ctx, state.WorkspaceID.ValueString(), state.ID.ValueString())
	if err != nil && !isGone(err) {
		resp.Diagnostics.AddError("Failed to revoke monitor key", err.Error())
	}
}

// ImportState parses `<workspace_id>/<key_id>` and checks the key: one
// managed by CCP can be neither rotated nor revoked.
func (r *keyResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	ws, id, _ := strings.Cut(req.ID, "/")
	if !reUUID.MatchString(ws) || !reUUID.MatchString(id) {
		resp.Diagnostics.AddError("Invalid import ID",
			"Expected `<workspace_id>/<key_id>`, two UUIDs, got: "+req.ID)
		return
	}
	// The API renders UUIDs in lowercase.
	ws, id = strings.ToLower(ws), strings.ToLower(id)
	list, err := r.client.ListMonitorKeys(ctx, ws)
	if err != nil {
		resp.Diagnostics.AddError("Failed to read monitor keys", err.Error())
		return
	}
	switch k := find(list, id); {
	case k == nil:
		resp.Diagnostics.AddError("Monitor key not found", "The workspace "+ws+" has no key "+id+".")
		return
	case k.RevokedAt != nil:
		resp.Diagnostics.AddError("Monitor key revoked",
			fmt.Sprintf("The key %q is revoked: it cannot be imported.", k.Name))
		return
	case k.ManagedByCCP:
		resp.Diagnostics.AddError("Monitor key managed by CCP",
			fmt.Sprintf("The key %q is created and revoked by the platform: it cannot be imported.", k.Name))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("workspace_id"), ws)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
	resp.Diagnostics.AddWarning("The token cannot be imported",
		"`token` is null: the platform only returns it at creation and rotation. Set `rotation_trigger` to "+
			"issue a new one, which stops the current one from working.")
}
