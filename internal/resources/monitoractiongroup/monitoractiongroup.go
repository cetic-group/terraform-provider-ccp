// Package monitoractiongroup implements the ccp_monitor_action_group
// Terraform resource (cetic-cloud-platform#2227): a named set of notification
// receivers (CCP e-mail, signed webhook, Slack, Microsoft Teams) that alert
// rules of the same CCP Monitor workspace point at.
//
// Write-only values:
//   - receiver `url` — the API stores it encrypted and only returns a
//     `url_hint` (`https://hooks.example.com/…`). The provider keeps the
//     configured URL in state and reports drift only when the hint no longer
//     matches it (another URL was set outside Terraform).
//   - `signing_secret` — HMAC secret of the group's webhooks, returned once by
//     the create call and kept in state.
//
// CRUD semantics:
//   - Create : POST   /v1/monitor/workspaces/{ws}/action-groups
//   - Read   : GET    …/action-groups/{id}. 404 ⇒ removed from state.
//   - Update : PATCH  …/action-groups/{id} — `receivers` replaces the whole
//     list, URLs included.
//   - Delete : DELETE …/action-groups/{id}. 404 ⇒ no-op; 409 while an alert
//     rule still references the group.
//   - Import : `<workspace_id>/<action_group_id>`.
package monitoractiongroup

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/cetic-group/terraform-provider-ccp/internal/client"
	"github.com/cetic-group/terraform-provider-ccp/internal/trimmedstring"
	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ resource.Resource                   = (*actionGroupResource)(nil)
	_ resource.ResourceWithConfigure      = (*actionGroupResource)(nil)
	_ resource.ResourceWithImportState    = (*actionGroupResource)(nil)
	_ resource.ResourceWithValidateConfig = (*actionGroupResource)(nil)
)

// receiverTypes mirrors the API enum.
var receiverTypes = []string{"email", "webhook", "slack", "teams"}

var httpsRe = regexp.MustCompile(`^https://`)

func New() resource.Resource { return &actionGroupResource{} }

type actionGroupResource struct{ client *client.Client }

type actionGroupModel struct {
	ID            types.String        `tfsdk:"id"`
	WorkspaceID   types.String        `tfsdk:"workspace_id"`
	Name          trimmedstring.Value `tfsdk:"name"`
	Description   types.String        `tfsdk:"description"`
	Receivers     types.List          `tfsdk:"receivers"`
	SigningSecret types.String        `tfsdk:"signing_secret"`
	RuleCount     types.Int64         `tfsdk:"rule_count"`
	CreatedAt     types.String        `tfsdk:"created_at"`
	UpdatedAt     types.String        `tfsdk:"updated_at"`
}

type receiverModel struct {
	Type    types.String `tfsdk:"type"`
	Address types.String `tfsdk:"address"`
	URL     types.String `tfsdk:"url"`
	URLHint types.String `tfsdk:"url_hint"`
}

func receiverAttrTypes() map[string]attr.Type {
	return map[string]attr.Type{
		"type":     types.StringType,
		"address":  types.StringType,
		"url":      types.StringType,
		"url_hint": types.StringType,
	}
}

func (r *actionGroupResource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = "ccp_monitor_action_group"
}

func (r *actionGroupResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages a CCP Monitor **action group**: the receivers notified when an alert " +
			"rule of the same workspace fires or resolves — CCP e-mail to a member of the organization, " +
			"signed webhook, Slack or Microsoft Teams. Up to 20 groups per workspace, 10 receivers per group.\n\n" +
			"~> **Receiver URLs are write-only.** The platform stores them encrypted and only returns " +
			"`url_hint`. The configured URL is kept in state (sensitive); drift is detected only when " +
			"`url_hint` no longer matches it.\n\n" +
			"~> **`signing_secret` is returned once, at creation.** It is kept in state (sensitive) and " +
			"is unknown after `terraform import`. A rotation made outside Terraform (console, API, CLI) is not " +
			"seen: the value in state then stays the old, stale secret.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Server-assigned UUID of the action group.",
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
				MarkdownDescription: "Name, unique within the workspace (1 to 100 characters). Mutable in place. " +
					"Leading and trailing whitespace is ignored.",
				Required:   true,
				CustomType: trimmedstring.Type{},
				Validators: []validator.String{stringvalidator.UTF8LengthBetween(1, 100)},
			},
			"description": schema.StringAttribute{
				MarkdownDescription: "Free text (at most 1000 characters). Mutable in place. Removing it from " +
					"the configuration keeps the current value: set `\"\"` to clear it.",
				Optional:      true,
				Computed:      true,
				Validators:    []validator.String{stringvalidator.UTF8LengthAtMost(1000)},
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"receivers": schema.ListNestedAttribute{
				MarkdownDescription: "Notification targets (1 to 10). An update replaces the whole list and " +
					"sends every URL again.",
				Required:   true,
				Validators: []validator.List{listvalidator.SizeBetween(1, 10)},
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"type": schema.StringAttribute{
							MarkdownDescription: "`email`, `webhook`, `slack` or `teams`.",
							Required:            true,
							Validators:          []validator.String{stringvalidator.OneOf(receiverTypes...)},
						},
						"address": schema.StringAttribute{
							MarkdownDescription: "`email` only: address of a member of the organization " +
								"(owner or accepted, active member), checked again at each sending.",
							Optional: true,
						},
						"url": schema.StringAttribute{
							MarkdownDescription: "`webhook`, `slack` and `teams` only: HTTPS URL, port 443 or " +
								"8443, without credentials or fragment (at most 2048 characters). Slack: host " +
								"`hooks.slack.com`. Teams: host ending in `.webhook.office.com`, " +
								"`.logic.azure.com` or `.powerplatform.com`. Sensitive, never returned by the API.",
							Optional:  true,
							Sensitive: true,
							Validators: []validator.String{
								stringvalidator.UTF8LengthAtMost(2048),
								stringvalidator.RegexMatches(httpsRe, "must be an https:// URL"),
							},
						},
						"url_hint": schema.StringAttribute{
							MarkdownDescription: "Shortened URL returned by the API (`https://hooks.example.com/…`).",
							Computed:            true,
						},
					},
				},
			},
			"signing_secret": schema.StringAttribute{
				MarkdownDescription: "HMAC-SHA256 secret (`ccpwh_…`) signing the webhook notifications of " +
					"this group (header `X-CCP-Signature`). Returned once at creation; null after import.",
				Computed:      true,
				Sensitive:     true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"rule_count": schema.Int64Attribute{
				MarkdownDescription: "Number of alert rules referencing this group.",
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

func (r *actionGroupResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

// ValidateConfig enforces the receiver shape: `address` for email, `url` for
// the others — never both.
func (r *actionGroupResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var list types.List
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("receivers"), &list)...)
	if resp.Diagnostics.HasError() || list.IsNull() || list.IsUnknown() {
		return
	}
	var recs []receiverModel
	resp.Diagnostics.Append(list.ElementsAs(ctx, &recs, false)...)
	if resp.Diagnostics.HasError() {
		return
	}
	for i, rec := range recs {
		if rec.Type.IsNull() || rec.Type.IsUnknown() {
			continue
		}
		p := path.Root("receivers").AtListIndex(i)
		if rec.Type.ValueString() == "email" {
			if rec.Address.IsNull() {
				resp.Diagnostics.AddAttributeError(p.AtName("address"), "Missing address",
					"An `email` receiver needs `address`.")
			}
			if !rec.URL.IsNull() {
				resp.Diagnostics.AddAttributeError(p.AtName("url"), "Unexpected url",
					"An `email` receiver takes `address`, not `url`.")
			}
			continue
		}
		if rec.URL.IsNull() {
			resp.Diagnostics.AddAttributeError(p.AtName("url"), "Missing url",
				fmt.Sprintf("A `%s` receiver needs `url`.", rec.Type.ValueString()))
		}
		if !rec.Address.IsNull() {
			resp.Diagnostics.AddAttributeError(p.AtName("address"), "Unexpected address",
				fmt.Sprintf("A `%s` receiver takes `url`, not `address`.", rec.Type.ValueString()))
		}
	}
}

func receiversFromModel(ctx context.Context, list types.List) ([]receiverModel, []client.MonitorReceiver, diag.Diagnostics) {
	var diags diag.Diagnostics
	if list.IsNull() || list.IsUnknown() {
		return nil, []client.MonitorReceiver{}, diags
	}
	var recs []receiverModel
	diags.Append(list.ElementsAs(ctx, &recs, false)...)
	out := make([]client.MonitorReceiver, 0, len(recs))
	for _, rec := range recs {
		out = append(out, client.MonitorReceiver{
			Type:    rec.Type.ValueString(),
			Address: rec.Address.ValueStringPointer(),
			URL:     rec.URL.ValueStringPointer(),
		})
	}
	return recs, out, diags
}

// HintMatches tells whether the API `url_hint` still describes `u`. The hint
// is the URL cut short and ended by an ellipsis (`https://host/…`): same
// scheme, host and effective port, and — when the hint keeps part of the
// path — a path starting with it. An empty hint proves nothing: it matches.
func HintMatches(hint, u string) bool {
	h := strings.TrimSpace(hint)
	h = strings.TrimSuffix(h, "…")
	h = strings.TrimSuffix(h, "...")
	if h == "" {
		return true
	}
	hu, err1 := url.Parse(h)
	uu, err2 := url.Parse(u)
	if err1 != nil || err2 != nil || hu.Host == "" {
		return strings.HasPrefix(strings.ToLower(u), strings.ToLower(h))
	}
	if !strings.EqualFold(hu.Scheme, uu.Scheme) || !strings.EqualFold(hu.Hostname(), uu.Hostname()) {
		return false
	}
	if effectivePort(hu) != effectivePort(uu) {
		return false
	}
	if hu.Path != "" && hu.Path != "/" && !strings.HasPrefix(uu.Path, hu.Path) {
		return false
	}
	return true
}

func effectivePort(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	if strings.EqualFold(u.Scheme, "http") {
		return "80"
	}
	return "443"
}

// receiversToState maps the API receivers onto the model. `prior` is what
// the provider holds for the same position (plan after a write, state on a
// refresh). trustPrior: right after a write the URL just sent is kept as is;
// on a refresh it is kept only while the hint still matches it.
func receiversToState(api []client.MonitorReceiverResponse, prior []receiverModel, trustPrior bool) []receiverModel {
	out := make([]receiverModel, 0, len(api))
	for i, a := range api {
		m := receiverModel{
			Type:    types.StringValue(a.Type),
			Address: types.StringPointerValue(a.Address),
			URL:     types.StringNull(),
			URLHint: types.StringPointerValue(a.URLHint),
		}
		if i < len(prior) && prior[i].Type.ValueString() == a.Type {
			p := prior[i]
			if a.Address != nil && !p.Address.IsNull() && !p.Address.IsUnknown() &&
				strings.EqualFold(strings.TrimSpace(p.Address.ValueString()), *a.Address) {
				m.Address = p.Address // platform strips and lower-cases it
			}
			if !p.URL.IsNull() && !p.URL.IsUnknown() {
				hint := ""
				if a.URLHint != nil {
					hint = *a.URLHint
				}
				if trustPrior || HintMatches(hint, p.URL.ValueString()) {
					m.URL = p.URL
				}
			}
		}
		out = append(out, m)
	}
	return out
}

func applyToModel(ctx context.Context, m *actionGroupModel, g *client.MonitorActionGroup, prior []receiverModel, trustPrior bool) diag.Diagnostics {
	var diags diag.Diagnostics
	m.ID = types.StringValue(g.ID)
	if g.WorkspaceID != "" {
		m.WorkspaceID = types.StringValue(g.WorkspaceID)
	}
	// trimmedstring: the framework keeps the value held when the API only
	// stripped its whitespace (semantic equality).
	m.Name = trimmedstring.NewValue(g.Name)
	if g.Description != nil {
		m.Description = types.StringValue(*g.Description)
	} else {
		m.Description = types.StringValue("")
	}
	m.RuleCount = types.Int64Value(g.RuleCount)
	m.CreatedAt = types.StringValue(g.CreatedAt)
	m.UpdatedAt = types.StringValue(g.UpdatedAt)
	list, d := types.ListValueFrom(ctx, types.ObjectType{AttrTypes: receiverAttrTypes()},
		receiversToState(g.Receivers, prior, trustPrior))
	diags.Append(d...)
	m.Receivers = list
	return diags
}

func (r *actionGroupResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan actionGroupModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	prior, recs, d := receiversFromModel(ctx, plan.Receivers)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	payload := client.MonitorActionGroupCreateRequest{Name: plan.Name.ValueString(), Receivers: recs}
	if !plan.Description.IsNull() && !plan.Description.IsUnknown() {
		payload.Description = plan.Description.ValueStringPointer()
	}
	created, err := r.client.CreateMonitorActionGroup(ctx, plan.WorkspaceID.ValueString(), payload)
	if err != nil {
		resp.Diagnostics.AddError("Failed to create CCP Monitor action group", err.Error())
		return
	}
	resp.Diagnostics.Append(applyToModel(ctx, &plan, created, prior, true)...)
	plan.SigningSecret = types.StringPointerValue(created.SigningSecret)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *actionGroupResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state actionGroupModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	got, err := r.client.GetMonitorActionGroup(ctx, state.WorkspaceID.ValueString(), state.ID.ValueString())
	if err != nil {
		if client.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Failed to read CCP Monitor action group", err.Error())
		return
	}
	prior, _, d := receiversFromModel(ctx, state.Receivers)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(applyToModel(ctx, &state, got, prior, false)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *actionGroupResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state actionGroupModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	prior, recs, d := receiversFromModel(ctx, plan.Receivers)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	name := plan.Name.ValueString()
	payload := client.MonitorActionGroupUpdateRequest{Name: &name, Receivers: recs}
	// Only a configured description is sent: left out, it keeps its value.
	var cfgDesc types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("description"), &cfgDesc)...)
	if !cfgDesc.IsNull() && !cfgDesc.IsUnknown() {
		payload.Description = cfgDesc.ValueStringPointer()
	}
	updated, err := r.client.UpdateMonitorActionGroup(ctx, state.WorkspaceID.ValueString(), state.ID.ValueString(), payload)
	if err != nil {
		resp.Diagnostics.AddError("Failed to update CCP Monitor action group", err.Error())
		return
	}
	resp.Diagnostics.Append(applyToModel(ctx, &plan, updated, prior, true)...)
	plan.SigningSecret = state.SigningSecret // PATCH never returns it
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *actionGroupResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state actionGroupModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.client.DeleteMonitorActionGroup(ctx, state.WorkspaceID.ValueString(), state.ID.ValueString())
	if err != nil && !client.IsNotFound(err) {
		detail := err.Error()
		if client.IsConflict(err) {
			detail += "\n\nThe action group is still referenced by an alert rule: remove it from the " +
				"rule's `action_group_ids` (or delete the rule) first."
		}
		resp.Diagnostics.AddError("Failed to delete CCP Monitor action group", detail)
	}
}

// ImportState accepts `<workspace_id>/<action_group_id>`. Receiver URLs and
// the signing secret are not returned by the API: they import as null.
func (r *actionGroupResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts := strings.SplitN(req.ID, "/", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		resp.Diagnostics.AddError("Invalid import ID",
			fmt.Sprintf("Expected `<workspace_id>/<action_group_id>`, got %q.", req.ID))
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("workspace_id"), parts[0])...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), parts[1])...)
}
