// Package monitorworkspace implements the ccp_monitor_workspace Terraform
// resource (cetic-cloud-platform#2226): a CCP Monitor observability workspace
// (metrics, logs and traces of one region).
//
// Platform semantics the resource relies on:
//
//   - `POST` answers 202 with a `creating` workspace; provisioning ends
//     `active` or `error`. Create waits for `active` (timeouts.create).
//   - `PATCH`: an absent field is unchanged; an explicit `null` clears
//     `description` and `daily_cap_cents` (a null retention is ignored). The
//     API accepts a null `daily_cap_alert_pct` too, but the provider sets it
//     back to 80 (attribute default) when the argument is removed. The
//     provider sends only what changed, with an explicit `null` when an
//     optional argument without default is removed.
//   - `DELETE` answers 202 and the teardown takes hours: the provider does
//     not wait for it. A workspace being deleted is gone for Terraform.
package monitorworkspace

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/cetic-group/terraform-provider-ccp/internal/ccks"
	"github.com/cetic-group/terraform-provider-ccp/internal/client"
	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ resource.Resource                = (*workspaceResource)(nil)
	_ resource.ResourceWithConfigure   = (*workspaceResource)(nil)
	_ resource.ResourceWithImportState = (*workspaceResource)(nil)
)

// Bounds of the platform (app/models/monitor.py, app/schemas/monitor.py).
const (
	retentionMin      = 1
	retentionMax      = 400
	capMinCents       = 100
	capMaxCents       = 10_000_000
	alertPctDefault   = 80
	defaultCreateWait = 10 * time.Minute
)

// PollInterval is the delay between two reads while waiting for `active`.
// A variable so that tests run without waiting.
var PollInterval = 10 * time.Second

func New() resource.Resource { return &workspaceResource{} }

type workspaceResource struct{ client *client.Client }

type workspaceModel struct {
	ID                   types.String `tfsdk:"id"`
	Name                 types.String `tfsdk:"name"`
	Region               types.String `tfsdk:"region"`
	Description          types.String `tfsdk:"description"`
	MetricsRetentionDays types.Int64  `tfsdk:"metrics_retention_days"`
	LogsRetentionDays    types.Int64  `tfsdk:"logs_retention_days"`
	TracesRetentionDays  types.Int64  `tfsdk:"traces_retention_days"`
	DailyCapCents        types.Int64  `tfsdk:"daily_cap_cents"`
	DailyCapAlertPct     types.Int64  `tfsdk:"daily_cap_alert_pct"`
	Status               types.String `tfsdk:"status"`
	ErrorMessage         types.String `tfsdk:"error_message"`
	DailyCapReached      types.Bool   `tfsdk:"daily_cap_reached"`
	DailyCapReachedOn    types.String `tfsdk:"daily_cap_reached_on"`
	CreatedAt            types.String `tfsdk:"created_at"`
	UpdatedAt            types.String `tfsdk:"updated_at"`
	Timeouts             types.Object `tfsdk:"timeouts"`
}

func (r *workspaceResource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = "ccp_monitor_workspace"
}

func retentionAttr(signal string) schema.Int64Attribute {
	return schema.Int64Attribute{
		MarkdownDescription: fmt.Sprintf("Retention of the %s, in days (%d to %d). Unset: the platform default "+
			"(30 days) at creation, the current value afterwards. Changed in place, on an `active` workspace only.",
			signal, retentionMin, retentionMax),
		Optional:      true,
		Computed:      true,
		Validators:    []validator.Int64{int64validator.Between(retentionMin, retentionMax)},
		PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
	}
}

func (r *workspaceResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "CCP Monitor workspace: stores the metrics, logs and traces of one region. " +
			"Creation waits until the workspace is `active`. Deletion is asynchronous on the platform " +
			"(several hours) and is not waited for.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Server-assigned UUID of the workspace.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "Name, unique within the organisation (1 to 100 characters).",
				Required:            true,
				Validators:          []validator.String{stringvalidator.LengthBetween(1, 100)},
			},
			"region": schema.StringAttribute{
				MarkdownDescription: "Region of the workspace (e.g. `RNN`). Forces replacement.",
				Required:            true,
				Validators:          []validator.String{stringvalidator.LengthBetween(2, 10)},
				PlanModifiers:       []planmodifier.String{RequiresReplaceUnlessCase()},
			},
			"description": schema.StringAttribute{
				MarkdownDescription: "Free description (1000 characters at most). Removing it clears it.",
				Optional:            true,
				Validators:          []validator.String{stringvalidator.LengthAtMost(1000)},
			},
			"metrics_retention_days": retentionAttr("metrics"),
			"logs_retention_days":    retentionAttr("logs"),
			"traces_retention_days":  retentionAttr("traces"),
			"daily_cap_cents": schema.Int64Attribute{
				MarkdownDescription: fmt.Sprintf("Daily cap on the ingestion spend, in euro cents (%d to %d). "+
					"Once reached, ingestion is refused until midnight UTC. Unset: no cap — removing it "+
					"removes the cap.", capMinCents, capMaxCents),
				Optional:   true,
				Validators: []validator.Int64{int64validator.Between(capMinCents, capMaxCents)},
			},
			"daily_cap_alert_pct": schema.Int64Attribute{
				MarkdownDescription: "Threshold of the e-mail alert, in percent of `daily_cap_cents` (1 to 100). " +
					"Defaults to `80`, like the platform. Only meaningful with a cap. It cannot be removed: " +
					"deleting the argument sets it back to `80`.",
				Optional:   true,
				Computed:   true,
				Default:    int64default.StaticInt64(alertPctDefault),
				Validators: []validator.Int64{int64validator.Between(1, 100)},
			},
			"status": schema.StringAttribute{
				MarkdownDescription: "`creating`, `provisioning`, `active` or `error`.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"error_message": schema.StringAttribute{
				MarkdownDescription: "Reason of the `error` status, otherwise null.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"daily_cap_reached": schema.BoolAttribute{
				MarkdownDescription: "`true` while ingestion is refused because the daily cap is reached (until midnight UTC).",
				Computed:            true,
			},
			"daily_cap_reached_on": schema.StringAttribute{
				MarkdownDescription: "Date (`YYYY-MM-DD`, UTC) the daily cap was last reached, otherwise null.",
				Computed:            true,
			},
			"created_at": schema.StringAttribute{
				MarkdownDescription: "RFC 3339 creation timestamp.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"updated_at": schema.StringAttribute{
				MarkdownDescription: "RFC 3339 timestamp of the most recent update.",
				Computed:            true,
			},
			"timeouts": ccks.TimeoutsAttribute(map[string]string{
				"create": "Provisioning until `active`. Default `10m`.",
			}),
		},
	}
}

// RequiresReplaceUnlessCase forces replacement when the value changes other
// than by its case: the platform stores regions upper-cased and UUIDs
// lower-cased, so `rnn` → `RNN` is the same region and changes nothing.
func RequiresReplaceUnlessCase() planmodifier.String {
	return stringplanmodifier.RequiresReplaceIf(
		func(_ context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
			resp.RequiresReplace = !strings.EqualFold(req.StateValue.ValueString(), req.PlanValue.ValueString())
		},
		"Forces replacement unless only the case changes.",
		"Forces replacement unless only the case changes.",
	)
}

func (r *workspaceResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func strOrNull(p *string) types.String {
	if p == nil {
		return types.StringNull()
	}
	return types.StringValue(*p)
}

func int64OrNull(p *int64) types.Int64 {
	if p == nil {
		return types.Int64Null()
	}
	return types.Int64Value(*p)
}

func knownInt64(v types.Int64) *int64 {
	if v.IsNull() || v.IsUnknown() {
		return nil
	}
	x := v.ValueInt64()
	return &x
}

// applyComputed copies the server-side attributes. After a write the
// arguments keep the PLANNED values (the platform strips the name and
// upper-cases the region); only the retentions, unknown in the plan when
// unset, come from the response.
func applyComputed(m *workspaceModel, w *client.MonitorWorkspace) {
	m.ID = types.StringValue(w.ID)
	m.MetricsRetentionDays = types.Int64Value(w.MetricsRetentionDays)
	m.LogsRetentionDays = types.Int64Value(w.LogsRetentionDays)
	m.TracesRetentionDays = types.Int64Value(w.TracesRetentionDays)
	m.Status = types.StringValue(w.Status)
	m.ErrorMessage = strOrNull(w.ErrorMessage)
	m.DailyCapReached = types.BoolValue(w.DailyCapReached)
	m.DailyCapReachedOn = strOrNull(w.DailyCapReachedOn)
	m.CreatedAt = types.StringValue(w.CreatedAt)
	m.UpdatedAt = types.StringValue(w.UpdatedAt)
}

// applyRead maps a refreshed workspace onto the prior state. The name and
// region keep the prior spelling when the platform stores the same value
// (stripped name, upper-cased region); any other difference is drift.
func applyRead(m *workspaceModel, w *client.MonitorWorkspace) {
	if m.Name.IsNull() || m.Name.IsUnknown() || strings.TrimSpace(m.Name.ValueString()) != w.Name {
		m.Name = types.StringValue(w.Name)
	}
	if m.Region.IsNull() || m.Region.IsUnknown() || !strings.EqualFold(m.Region.ValueString(), w.Region) {
		m.Region = types.StringValue(w.Region)
	}
	m.Description = strOrNull(w.Description)
	m.DailyCapCents = int64OrNull(w.DailyCapCents)
	m.DailyCapAlertPct = int64OrNull(w.DailyCapAlertPct)
	applyComputed(m, w)
}

func (r *workspaceResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan workspaceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := client.MonitorWorkspaceCreateRequest{
		Name:                 plan.Name.ValueString(),
		Region:               plan.Region.ValueString(),
		MetricsRetentionDays: knownInt64(plan.MetricsRetentionDays),
		LogsRetentionDays:    knownInt64(plan.LogsRetentionDays),
		TracesRetentionDays:  knownInt64(plan.TracesRetentionDays),
		DailyCapCents:        knownInt64(plan.DailyCapCents),
		DailyCapAlertPct:     knownInt64(plan.DailyCapAlertPct),
	}
	if !plan.Description.IsNull() && !plan.Description.IsUnknown() {
		d := plan.Description.ValueString()
		body.Description = &d
	}
	created, err := r.client.CreateMonitorWorkspace(ctx, body)
	if err != nil {
		resp.Diagnostics.AddError("Failed to create monitor workspace", err.Error())
		return
	}
	// Persist before waiting: the workspace exists from here on, and a failed
	// or timed-out wait must leave it in the state (tainted), not orphaned.
	// Projected into a copy: `plan` keeps the practitioner's intent.
	early := plan
	applyComputed(&early, created)
	resp.Diagnostics.Append(resp.State.Set(ctx, &early)...)
	if resp.Diagnostics.HasError() {
		return
	}

	id := created.ID
	last := created
	timeout := ccks.Timeout(plan.Timeouts, "create", defaultCreateWait)
	pollErr := client.Poll(ctx, PollInterval, timeout, func(ctx context.Context) (bool, error) {
		w, err := r.client.GetMonitorWorkspace(ctx, id)
		if err != nil {
			return false, err
		}
		last = w
		switch w.Status {
		case "active":
			return true, nil
		case "error":
			msg := "no reason given by the platform"
			if w.ErrorMessage != nil && *w.ErrorMessage != "" {
				msg = *w.ErrorMessage
			}
			return false, fmt.Errorf("the workspace is in error: %s", msg)
		}
		return false, nil
	})
	applyComputed(&plan, last)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	if pollErr != nil {
		resp.Diagnostics.AddError("Monitor workspace did not become active",
			fmt.Sprintf("Workspace %s: %s (last status: %s).", id, pollErr.Error(), last.Status))
	}
}

func (r *workspaceResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state workspaceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	w, err := r.client.GetMonitorWorkspace(ctx, state.ID.ValueString())
	if err != nil {
		if client.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Failed to read monitor workspace", err.Error())
		return
	}
	// A workspace being deleted is gone for Terraform: it can no longer be
	// changed, its data is being purged and its name is released at the end.
	if w.Status == "deleting" || w.Status == "deleted" {
		resp.State.RemoveResource(ctx)
		return
	}
	applyRead(&state, w)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func sameString(a, b types.String) bool {
	return a.IsNull() == b.IsNull() && a.ValueString() == b.ValueString()
}

func sameInt64(a, b types.Int64) bool {
	return a.IsNull() == b.IsNull() && a.ValueInt64() == b.ValueInt64()
}

// patchBody lists the changed fields only. A removed optional argument is
// sent as an explicit `null` (cleared); an unchanged one is not sent.
func patchBody(plan, state workspaceModel) client.MonitorWorkspaceUpdate {
	body := client.MonitorWorkspaceUpdate{}
	if !plan.Name.Equal(state.Name) {
		body["name"] = plan.Name.ValueString()
	}
	if !sameString(plan.Description, state.Description) {
		if plan.Description.IsNull() {
			body["description"] = nil
		} else {
			body["description"] = plan.Description.ValueString()
		}
	}
	for key, pair := range map[string][2]types.Int64{
		"metrics_retention_days": {plan.MetricsRetentionDays, state.MetricsRetentionDays},
		"logs_retention_days":    {plan.LogsRetentionDays, state.LogsRetentionDays},
		"traces_retention_days":  {plan.TracesRetentionDays, state.TracesRetentionDays},
	} {
		// A null retention is ignored by the platform: never sent.
		if v := knownInt64(pair[0]); v != nil && !sameInt64(pair[0], pair[1]) {
			body[key] = *v
		}
	}
	for key, pair := range map[string][2]types.Int64{
		"daily_cap_cents":     {plan.DailyCapCents, state.DailyCapCents},
		"daily_cap_alert_pct": {plan.DailyCapAlertPct, state.DailyCapAlertPct},
	} {
		if pair[0].IsUnknown() || sameInt64(pair[0], pair[1]) {
			continue
		}
		if pair[0].IsNull() {
			body[key] = nil
		} else {
			body[key] = pair[0].ValueInt64()
		}
	}
	return body
}

func (r *workspaceResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state workspaceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body := patchBody(plan, state)
	if len(body) == 0 {
		// Only `timeouts` changed: nothing to send, server-side attributes kept.
		plan.ID, plan.Status, plan.ErrorMessage = state.ID, state.Status, state.ErrorMessage
		plan.DailyCapReached, plan.DailyCapReachedOn = state.DailyCapReached, state.DailyCapReachedOn
		plan.CreatedAt, plan.UpdatedAt = state.CreatedAt, state.UpdatedAt
		plan.MetricsRetentionDays, plan.LogsRetentionDays = state.MetricsRetentionDays, state.LogsRetentionDays
		plan.TracesRetentionDays = state.TracesRetentionDays
		resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
		return
	}
	updated, err := r.client.UpdateMonitorWorkspace(ctx, state.ID.ValueString(), body)
	if err != nil {
		resp.Diagnostics.AddError("Failed to update monitor workspace", err.Error())
		return
	}
	applyComputed(&plan, updated)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *workspaceResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state workspaceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// 202: the teardown (data purge, release of the name) takes hours on the
	// platform and is not waited for. 409: a deletion is already in progress.
	err := r.client.DeleteMonitorWorkspace(ctx, state.ID.ValueString())
	if err != nil && !client.IsNotFound(err) && !client.IsConflict(err) {
		resp.Diagnostics.AddError("Failed to delete monitor workspace", err.Error())
	}
}

func (r *workspaceResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), strings.ToLower(strings.TrimSpace(req.ID)))...)
}
