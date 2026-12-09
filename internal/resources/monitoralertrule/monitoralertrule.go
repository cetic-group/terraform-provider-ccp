// Package monitoralertrule implements the ccp_monitor_alert_rule Terraform
// resource (cetic-cloud-platform#2227): a threshold alert on a PromQL
// (metrics) or LogQL (logs) query of a CCP Monitor workspace, notifying the
// action groups it references.
//
// The platform renders the rule into the workspace's Mimir or Loki ruler
// asynchronously; the query syntax is only checked there. After each write
// the provider waits for `sync_status` to leave `pending` and fails the apply
// when the ruler rejected the rule (`sync_status = error`, `sync_error`).
//
// CRUD semantics:
//   - Create : POST   /v1/monitor/workspaces/{ws}/alert-rules
//   - Read   : GET    …/alert-rules/{id}. 404 ⇒ removed from state.
//   - Update : PATCH  …/alert-rules/{id} — every managed field is sent;
//     `action_group_ids` and `labels` replace the previous values.
//   - Delete : DELETE …/alert-rules/{id}. 404 ⇒ no-op.
//   - Import : `<workspace_id>/<rule_id>`.
package monitoralertrule

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/cetic-group/terraform-provider-ccp/internal/client"
	"github.com/hashicorp/terraform-plugin-framework-validators/float64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/mapvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/mapdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ resource.Resource                   = (*alertRuleResource)(nil)
	_ resource.ResourceWithConfigure      = (*alertRuleResource)(nil)
	_ resource.ResourceWithImportState    = (*alertRuleResource)(nil)
	_ resource.ResourceWithValidateConfig = (*alertRuleResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*alertRuleResource)(nil)
)

var (
	signals    = []string{"metrics", "logs"}
	operators  = []string{">", ">=", "<", "<=", "==", "!="}
	severities = []string{"critical", "warning", "info"}
	labelKeyRe = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]{0,63}$`)
)

// SyncPollInterval and SyncTimeout bound the wait for the ruler after a
// write. Variables so tests can shorten them.
var (
	SyncPollInterval = 3 * time.Second
	SyncTimeout      = 3 * time.Minute
)

func New() resource.Resource { return &alertRuleResource{} }

type alertRuleResource struct{ client *client.Client }

type alertRuleModel struct {
	ID                        types.String  `tfsdk:"id"`
	WorkspaceID               types.String  `tfsdk:"workspace_id"`
	Name                      types.String  `tfsdk:"name"`
	Description               types.String  `tfsdk:"description"`
	Signal                    types.String  `tfsdk:"signal"`
	Query                     types.String  `tfsdk:"query"`
	Operator                  types.String  `tfsdk:"operator"`
	Threshold                 types.Float64 `tfsdk:"threshold"`
	ForSeconds                types.Int64   `tfsdk:"for_seconds"`
	EvaluationIntervalSeconds types.Int64   `tfsdk:"evaluation_interval_seconds"`
	Severity                  types.String  `tfsdk:"severity"`
	Labels                    types.Map     `tfsdk:"labels"`
	Enabled                   types.Bool    `tfsdk:"enabled"`
	ActionGroupIDs            types.Set     `tfsdk:"action_group_ids"`
	Template                  types.String  `tfsdk:"template"`
	Expression                types.String  `tfsdk:"expression"`
	SyncStatus                types.String  `tfsdk:"sync_status"`
	SyncError                 types.String  `tfsdk:"sync_error"`
	SyncedAt                  types.String  `tfsdk:"synced_at"`
	CreatedAt                 types.String  `tfsdk:"created_at"`
	UpdatedAt                 types.String  `tfsdk:"updated_at"`
}

func (r *alertRuleResource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = "ccp_monitor_alert_rule"
}

func (r *alertRuleResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages a CCP Monitor **alert rule**: `(<query>) <operator> <threshold>` " +
			"evaluated by the workspace's ruler (Mimir for `metrics`, Loki for `logs`), notifying the " +
			"referenced action groups. Up to 100 rules per workspace.\n\n" +
			"~> **The query is checked by the ruler, asynchronously.** After each write the provider " +
			"waits for `sync_status` to leave `pending` and fails when it becomes `error` (see `sync_error`).",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Server-assigned UUID of the rule.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"workspace_id": schema.StringAttribute{
				MarkdownDescription: "UUID of the CCP Monitor workspace. **Immutable** — changing forces replacement.",
				Required:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "Name, unique within the workspace (1 to 100 characters).",
				Required:            true,
				Validators:          []validator.String{stringvalidator.UTF8LengthBetween(1, 100)},
			},
			"description": schema.StringAttribute{
				MarkdownDescription: "Free text (at most 1000 characters). Removing it from the configuration " +
					"keeps the current value: set `\"\"` to clear it.",
				Optional:      true,
				Computed:      true,
				Validators:    []validator.String{stringvalidator.UTF8LengthAtMost(1000)},
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"signal": schema.StringAttribute{
				MarkdownDescription: "`metrics` (PromQL, Mimir) or `logs` (LogQL, Loki). **Immutable** — " +
					"changing forces replacement.",
				Required:      true,
				Validators:    []validator.String{stringvalidator.OneOf(signals...)},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"query": schema.StringAttribute{
				MarkdownDescription: "PromQL or LogQL query (at most 4096 characters), compared to `threshold`.",
				Required:            true,
				Validators:          []validator.String{stringvalidator.UTF8LengthBetween(1, 4096)},
			},
			"operator": schema.StringAttribute{
				MarkdownDescription: "Comparison: `>`, `>=`, `<`, `<=`, `==` or `!=`.",
				Required:            true,
				Validators:          []validator.String{stringvalidator.OneOf(operators...)},
			},
			"threshold": schema.Float64Attribute{
				MarkdownDescription: "Threshold (finite number).",
				Required:            true,
				Validators:          []validator.Float64{float64validator.Between(-1e300, 1e300)},
			},
			"for_seconds": schema.Int64Attribute{
				MarkdownDescription: "How long the condition must hold before firing, `0..86400`. Defaults to `300`.",
				Optional:            true,
				Computed:            true,
				Default:             int64default.StaticInt64(300),
				Validators:          []validator.Int64{int64validator.Between(0, 86400)},
			},
			"evaluation_interval_seconds": schema.Int64Attribute{
				MarkdownDescription: "Evaluation interval, `60..3600`. Defaults to `60`.",
				Optional:            true,
				Computed:            true,
				Default:             int64default.StaticInt64(60),
				Validators:          []validator.Int64{int64validator.Between(60, 3600)},
			},
			"severity": schema.StringAttribute{
				MarkdownDescription: "`critical`, `warning` or `info`. Defaults to `warning`.",
				Optional:            true,
				Computed:            true,
				Default:             stringdefault.StaticString("warning"),
				Validators:          []validator.String{stringvalidator.OneOf(severities...)},
			},
			"labels": schema.MapAttribute{
				MarkdownDescription: "Extra labels of the alert (at most 10). Key `[a-zA-Z_][a-zA-Z0-9_]{0,63}`, " +
					"never `ccp_*`, `__*`, `alertname` or `severity`; value at most 256 characters. " +
					"Removing them from the configuration clears them.",
				ElementType: types.StringType,
				Optional:    true,
				Computed:    true,
				Default:     mapdefault.StaticValue(types.MapValueMust(types.StringType, map[string]attr.Value{})),
				Validators: []validator.Map{
					mapvalidator.SizeAtMost(10),
					mapvalidator.ValueStringsAre(stringvalidator.UTF8LengthAtMost(256)),
				},
			},
			"enabled": schema.BoolAttribute{
				MarkdownDescription: "`false` removes the rule from the ruler but keeps it. Defaults to `true`.",
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(true),
			},
			"action_group_ids": schema.SetAttribute{
				MarkdownDescription: "Action groups of the **same workspace** to notify (at most 5). " +
					"Removing them from the configuration clears them.",
				ElementType: types.StringType,
				Optional:    true,
				Computed:    true,
				Default:     setdefault.StaticValue(types.SetValueMust(types.StringType, []attr.Value{})),
				Validators:  []validator.Set{setvalidator.SizeAtMost(5)},
			},
			"template": schema.StringAttribute{
				MarkdownDescription: "Template the rule comes from (e.g. `vm_cpu_high`, see the " +
					"`ccp_monitor_alert_templates` data source). Informative only. Removing it from the " +
					"configuration keeps the current value.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"expression": schema.StringAttribute{
				MarkdownDescription: "Rendered expression: `(<query>) <operator> <threshold>`.",
				Computed:            true,
			},
			"sync_status": schema.StringAttribute{
				MarkdownDescription: "Ruler synchronisation: `pending`, `synced` or `error`.",
				Computed:            true,
			},
			"sync_error": schema.StringAttribute{
				MarkdownDescription: "Ruler error when `sync_status = error` (e.g. a syntax error), or null.",
				Computed:            true,
			},
			"synced_at": schema.StringAttribute{
				MarkdownDescription: "Last synchronisation timestamp (RFC 3339), or null.",
				Computed:            true,
			},
			"created_at": schema.StringAttribute{
				MarkdownDescription: "Creation timestamp (RFC 3339).",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"updated_at": schema.StringAttribute{
				MarkdownDescription: "Last update timestamp (RFC 3339).",
				Computed:            true,
			},
		},
	}
}

func (r *alertRuleResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	c, ok := req.ProviderData.(*client.Client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data type",
			fmt.Sprintf("Expected *client.Client, got %T. This is a bug in the provider — please report it.", req.ProviderData))
		return
	}
	r.client = c
}

// LabelKeyProblem returns why a label key is refused, or "".
func LabelKeyProblem(k string) string {
	switch {
	case !labelKeyRe.MatchString(k):
		return "must match [a-zA-Z_][a-zA-Z0-9_]{0,63}"
	case strings.HasPrefix(k, "ccp_"), strings.HasPrefix(k, "__"):
		return "the `ccp_` and `__` prefixes are reserved"
	case k == "alertname", k == "severity":
		return "`alertname` and `severity` are set by the platform"
	}
	return ""
}

func (r *alertRuleResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var labels types.Map
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("labels"), &labels)...)
	if resp.Diagnostics.HasError() || labels.IsNull() || labels.IsUnknown() {
		return
	}
	for k := range labels.Elements() {
		if p := LabelKeyProblem(k); p != "" {
			resp.Diagnostics.AddAttributeError(path.Root("labels").AtMapKey(k), "Invalid label key",
				fmt.Sprintf("Label key %q: %s.", k, p))
		}
	}
}

// ModifyPlan cancels an update whose only "change" is the precision of
// `threshold`. A threshold copied from a computed value (e.g. the
// ccp_monitor_alert_templates data source) is a float64 in memory, while the
// state read back from disk holds the decimal parsed at a higher precision:
// the framework sees two different numbers, marks every computed attribute
// unknown and plans a perpetual in-place update. When every configurable
// attribute matches the state — `threshold` compared as float64 — the prior
// state is kept as the plan (threshold taken from the configuration).
func (r *alertRuleResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	var plan, state, config alertRuleModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// Optional+Computed left out of the configuration: UseStateForUnknown
	// leaves a null prior value unknown — that is not a change either.
	sameOC := func(p, s, c types.String) bool {
		return p.Equal(s) || (p.IsUnknown() && c.IsNull())
	}
	if plan.Threshold.IsUnknown() || plan.Threshold.IsNull() || state.Threshold.IsNull() ||
		plan.Threshold.ValueFloat64() != state.Threshold.ValueFloat64() {
		return
	}
	same := []bool{
		plan.ID.Equal(state.ID), plan.WorkspaceID.Equal(state.WorkspaceID), plan.Name.Equal(state.Name),
		sameOC(plan.Description, state.Description, config.Description), plan.Signal.Equal(state.Signal), plan.Query.Equal(state.Query),
		plan.Operator.Equal(state.Operator), plan.ForSeconds.Equal(state.ForSeconds),
		plan.EvaluationIntervalSeconds.Equal(state.EvaluationIntervalSeconds), plan.Severity.Equal(state.Severity),
		plan.Labels.Equal(state.Labels), plan.Enabled.Equal(state.Enabled),
		plan.ActionGroupIDs.Equal(state.ActionGroupIDs), sameOC(plan.Template, state.Template, config.Template),
		plan.CreatedAt.Equal(state.CreatedAt),
	}
	for _, ok := range same {
		if !ok {
			return
		}
	}
	keep := state
	keep.Threshold = plan.Threshold
	resp.Diagnostics.Append(resp.Plan.Set(ctx, &keep)...)
}

func requestFromModel(ctx context.Context, m *alertRuleModel) (client.MonitorAlertRuleRequest, diag.Diagnostics) {
	var diags diag.Diagnostics
	req := client.MonitorAlertRuleRequest{
		Name:                      m.Name.ValueString(),
		Signal:                    m.Signal.ValueString(),
		Query:                     m.Query.ValueString(),
		Operator:                  m.Operator.ValueString(),
		Threshold:                 m.Threshold.ValueFloat64(),
		ForSeconds:                m.ForSeconds.ValueInt64(),
		EvaluationIntervalSeconds: m.EvaluationIntervalSeconds.ValueInt64(),
		Severity:                  m.Severity.ValueString(),
		Enabled:                   m.Enabled.ValueBool(),
		Labels:                    map[string]string{},
		ActionGroupIDs:            []string{},
	}
	if !m.Description.IsNull() && !m.Description.IsUnknown() {
		req.Description = m.Description.ValueStringPointer()
	}
	if !m.Template.IsNull() && !m.Template.IsUnknown() {
		req.Template = m.Template.ValueStringPointer()
	}
	if !m.Labels.IsNull() && !m.Labels.IsUnknown() {
		diags.Append(m.Labels.ElementsAs(ctx, &req.Labels, false)...)
	}
	if !m.ActionGroupIDs.IsNull() && !m.ActionGroupIDs.IsUnknown() {
		diags.Append(m.ActionGroupIDs.ElementsAs(ctx, &req.ActionGroupIDs, false)...)
		sort.Strings(req.ActionGroupIDs)
	}
	return req, diags
}

// keepUntrimmed returns the value the provider already holds (plan after a
// write, state on a refresh) when the API only stripped its leading and
// trailing whitespace: a heredoc `query` ends with a newline, and copying the
// stripped value back would make Terraform fail the apply ("Provider
// produced inconsistent result"). Any other difference is real drift.
func keepUntrimmed(prior types.String, api string) types.String {
	if !prior.IsNull() && !prior.IsUnknown() && strings.TrimSpace(prior.ValueString()) == api {
		return prior
	}
	return types.StringValue(api)
}

func applyToModel(m *alertRuleModel, a *client.MonitorAlertRule) diag.Diagnostics {
	var diags diag.Diagnostics
	m.ID = types.StringValue(a.ID)
	if a.WorkspaceID != "" {
		m.WorkspaceID = types.StringValue(a.WorkspaceID)
	}
	m.Name = keepUntrimmed(m.Name, a.Name)
	if a.Description != nil {
		m.Description = types.StringValue(*a.Description)
	} else {
		m.Description = types.StringValue("")
	}
	m.Signal = types.StringValue(a.Signal)
	m.Query = keepUntrimmed(m.Query, a.Query)
	m.Operator = types.StringValue(a.Operator)
	// Keep the configured number when it is the same float64: the value
	// parsed from the configuration may carry more precision than the JSON
	// round trip, and Terraform would see a different number.
	if m.Threshold.IsNull() || m.Threshold.IsUnknown() || m.Threshold.ValueFloat64() != a.Threshold {
		m.Threshold = types.Float64Value(a.Threshold)
	}
	m.ForSeconds = types.Int64Value(a.ForSeconds)
	m.EvaluationIntervalSeconds = types.Int64Value(a.EvaluationIntervalSeconds)
	m.Severity = types.StringValue(a.Severity)
	m.Enabled = types.BoolValue(a.Enabled)
	m.Template = types.StringPointerValue(a.Template)

	labels := map[string]attr.Value{}
	for k, v := range a.Labels {
		labels[k] = types.StringValue(v)
	}
	lv, d := types.MapValue(types.StringType, labels)
	diags.Append(d...)
	m.Labels = lv

	ids := make([]attr.Value, 0, len(a.ActionGroupIDs))
	for _, id := range a.ActionGroupIDs {
		ids = append(ids, types.StringValue(id))
	}
	sv, d := types.SetValue(types.StringType, ids)
	diags.Append(d...)
	m.ActionGroupIDs = sv

	m.Expression = types.StringValue(a.Expression)
	m.SyncStatus = types.StringValue(a.SyncStatus)
	m.SyncError = types.StringPointerValue(a.SyncError)
	m.SyncedAt = types.StringPointerValue(a.SyncedAt)
	m.CreatedAt = types.StringValue(a.CreatedAt)
	m.UpdatedAt = types.StringValue(a.UpdatedAt)
	return diags
}

// waitSynced polls the rule until the ruler has taken it (`synced`) or
// refused it (`error`). A rule still `pending` at the timeout is returned as
// is: the platform keeps reconciling it.
func (r *alertRuleResource) waitSynced(ctx context.Context, wsID string, a *client.MonitorAlertRule) (*client.MonitorAlertRule, error) {
	deadline := time.Now().Add(SyncTimeout)
	for a.SyncStatus == "pending" && time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return a, ctx.Err()
		case <-time.After(SyncPollInterval):
		}
		got, err := r.client.GetMonitorAlertRule(ctx, wsID, a.ID)
		if err != nil {
			return a, err
		}
		a = got
	}
	return a, nil
}

// reportSync turns the final sync state into diagnostics.
func reportSync(diags *diag.Diagnostics, a *client.MonitorAlertRule) {
	switch a.SyncStatus {
	case "error":
		msg := "no detail returned"
		if a.SyncError != nil && *a.SyncError != "" {
			msg = *a.SyncError
		}
		diags.AddError("Alert rule rejected by the ruler",
			fmt.Sprintf("Rule %s was saved but the ruler refused it: %s\n\nFix `query` and apply again.", a.ID, msg))
	case "pending":
		diags.AddWarning("Alert rule not synchronised yet",
			fmt.Sprintf("Rule %s is still `pending` after %s; the platform keeps reconciling it. "+
				"Check `sync_status` on the next refresh.", a.ID, SyncTimeout))
	}
}

func (r *alertRuleResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan alertRuleModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body, d := requestFromModel(ctx, &plan)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	wsID := plan.WorkspaceID.ValueString()
	created, err := r.client.CreateMonitorAlertRule(ctx, wsID, body)
	if err != nil {
		resp.Diagnostics.AddError("Failed to create CCP Monitor alert rule", err.Error())
		return
	}
	// The rule exists from here on: record it before waiting for the ruler.
	resp.Diagnostics.Append(applyToModel(&plan, created)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	final, err := r.waitSynced(ctx, wsID, created)
	if err != nil {
		resp.Diagnostics.AddWarning("Could not follow the ruler synchronisation", err.Error())
	}
	resp.Diagnostics.Append(applyToModel(&plan, final)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	reportSync(&resp.Diagnostics, final)
}

func (r *alertRuleResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state alertRuleModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	got, err := r.client.GetMonitorAlertRule(ctx, state.WorkspaceID.ValueString(), state.ID.ValueString())
	if err != nil {
		if client.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Failed to read CCP Monitor alert rule", err.Error())
		return
	}
	resp.Diagnostics.Append(applyToModel(&state, got)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	if got.SyncStatus == "error" {
		msg := ""
		if got.SyncError != nil {
			msg = *got.SyncError
		}
		resp.Diagnostics.AddWarning("Alert rule rejected by the ruler",
			fmt.Sprintf("Rule %s (%s) is not evaluated: %s", got.ID, got.Name, msg))
	}
}

func (r *alertRuleResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state alertRuleModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body, d := requestFromModel(ctx, &plan)
	resp.Diagnostics.Append(d...)
	// Optional+Computed left out of the configuration keep their value: only
	// configured ones are sent.
	var cfgDesc, cfgTpl types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("description"), &cfgDesc)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("template"), &cfgTpl)...)
	if resp.Diagnostics.HasError() {
		return
	}
	body.Description = cfgDesc.ValueStringPointer()
	body.Template = cfgTpl.ValueStringPointer()
	wsID := state.WorkspaceID.ValueString()
	updated, err := r.client.UpdateMonitorAlertRule(ctx, wsID, state.ID.ValueString(), body)
	if err != nil {
		resp.Diagnostics.AddError("Failed to update CCP Monitor alert rule", err.Error())
		return
	}
	final, err := r.waitSynced(ctx, wsID, updated)
	if err != nil {
		resp.Diagnostics.AddWarning("Could not follow the ruler synchronisation", err.Error())
	}
	resp.Diagnostics.Append(applyToModel(&plan, final)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	reportSync(&resp.Diagnostics, final)
}

func (r *alertRuleResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state alertRuleModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.client.DeleteMonitorAlertRule(ctx, state.WorkspaceID.ValueString(), state.ID.ValueString())
	if err != nil && !client.IsNotFound(err) {
		resp.Diagnostics.AddError("Failed to delete CCP Monitor alert rule", err.Error())
	}
}

// ImportState accepts `<workspace_id>/<rule_id>`.
func (r *alertRuleResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts := strings.SplitN(req.ID, "/", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		resp.Diagnostics.AddError("Invalid import ID",
			fmt.Sprintf("Expected `<workspace_id>/<rule_id>`, got %q.", req.ID))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("workspace_id"), parts[0])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), parts[1])...)
}
