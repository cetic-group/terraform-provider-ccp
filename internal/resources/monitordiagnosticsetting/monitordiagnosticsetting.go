// Package monitordiagnosticsetting implements the
// ccp_monitor_diagnostic_setting Terraform resource
// (cetic-cloud-platform#2226): a CCP resource (VM, scale set, container,
// database instance and, since platform v4.48.0, VPN gateway, registry, load
// balancer, application gateway and bastion — #2307 to #2310) connected to a
// CCP Monitor workspace. The platform then collects its platform metrics
// without any agent and writes them into the workspace.
//
// Agent-based logs (`PUT …/sources/{id}/logs`) are not exposed by this
// resource; the platform only offers them for vm, vm_scale_set, container and
// container_scale_set (CHECK `ck_monitor_sources_logs_types`).
//
// API: `POST /v1/monitor/workspaces/{ws}/sources` (a list, all or nothing),
// `GET …/sources` (candidates, the connected ones carry `source`; there is
// no GET for a single source), `DELETE …/sources/{id}`. Nothing is
// updatable: every argument forces replacement.
package monitordiagnosticsetting

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/cetic-group/terraform-provider-ccp/internal/client"
	"github.com/cetic-group/terraform-provider-ccp/internal/resources/monitorworkspace"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ resource.Resource                = (*diagnosticSettingResource)(nil)
	_ resource.ResourceWithConfigure   = (*diagnosticSettingResource)(nil)
	_ resource.ResourceWithImportState = (*diagnosticSettingResource)(nil)
)

// ResourceTypes are the resource families the platform collects: the
// `SourceType` of the API (app/schemas/monitor.py, CHECK
// `ck_monitor_sources_resource_type`), in the same order.
var ResourceTypes = []string{
	"vm", "vm_scale_set", "container", "container_scale_set", "database",
	"vpn_gateway", "registry", "load_balancer", "application_gateway", "bastion",
}

var reUUID = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func New() resource.Resource { return &diagnosticSettingResource{} }

type diagnosticSettingResource struct{ client *client.Client }

type diagnosticSettingModel struct {
	ID              types.String `tfsdk:"id"`
	WorkspaceID     types.String `tfsdk:"workspace_id"`
	ResourceType    types.String `tfsdk:"resource_type"`
	ResourceID      types.String `tfsdk:"resource_id"`
	Status          types.String `tfsdk:"status"`
	ErrorCode       types.String `tfsdk:"error_code"`
	ErrorMessage    types.String `tfsdk:"error_message"`
	LastCollectedAt types.String `tfsdk:"last_collected_at"`
	CreatedAt       types.String `tfsdk:"created_at"`
}

func (r *diagnosticSettingResource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = "ccp_monitor_diagnostic_setting"
}

func (r *diagnosticSettingResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Connects a CCP resource (VM, scale set, container, database instance, VPN " +
			"gateway, registry, load balancer, application gateway or bastion) to a `ccp_monitor_workspace`: " +
			"the platform collects its platform metrics without any agent and writes them into the workspace. " +
			"Collection starts at the next pass (within a minute): the provider does " +
			"not wait for it. Every argument forces replacement.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Server-assigned UUID of the connection (the workspace's source).",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"workspace_id": schema.StringAttribute{
				MarkdownDescription: "UUID of the `ccp_monitor_workspace` (which must be `active`). Forces replacement.",
				Required:            true,
				PlanModifiers:       []planmodifier.String{monitorworkspace.RequiresReplaceUnlessCase()},
			},
			"resource_type": schema.StringAttribute{
				MarkdownDescription: "`vm`, `vm_scale_set`, `container`, `container_scale_set`, `database`, " +
					"`vpn_gateway`, `registry`, `load_balancer`, `application_gateway` or `bastion`. " +
					"Forces replacement.",
				Required:      true,
				Validators:    []validator.String{stringvalidator.OneOf(ResourceTypes...)},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"resource_id": schema.StringAttribute{
				MarkdownDescription: "UUID of the resource. For `database`, the id of a database instance of any " +
					"engine (PostgreSQL, MariaDB, Valkey, FerretDB); for `vpn_gateway`, `registry`, " +
					"`load_balancer`, `application_gateway` and `bastion`, the id of the `ccp_vpn_gateway`, " +
					"`ccp_registry`, `ccp_load_balancer`, `ccp_application_gateway` or `ccp_bastion`. " +
					"Forces replacement.",
				Required: true,
				Validators: []validator.String{stringvalidator.RegexMatches(reUUID,
					"must be a UUID")},
				PlanModifiers: []planmodifier.String{monitorworkspace.RequiresReplaceUnlessCase()},
			},
			"status": schema.StringAttribute{
				MarkdownDescription: "`activating` (until the first collection), `active` or `error`.",
				Computed:            true,
			},
			"error_code": schema.StringAttribute{
				MarkdownDescription: "Stable code of the collection failure (`read_failed`, `write_failed`, " +
					"`daily_cap`, `rate_limited`, `key_unavailable`, `not_found` (no metrics found), " +
					"`audit_rejected` for a bastion), otherwise null.",
				Computed: true,
			},
			"error_message": schema.StringAttribute{
				MarkdownDescription: "Reason of the `error` status, otherwise null.",
				Computed:            true,
			},
			"last_collected_at": schema.StringAttribute{
				MarkdownDescription: "RFC 3339 time of the last collection, null before the first one.",
				Computed:            true,
			},
			"created_at": schema.StringAttribute{
				MarkdownDescription: "RFC 3339 time of the connection.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *diagnosticSettingResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

// applySource copies the server-side attributes. The arguments keep their
// prior (planned) spelling when the platform renders the same value — UUIDs
// come back in lowercase.
func applySource(m *diagnosticSettingModel, s *client.MonitorSource) {
	m.ID = types.StringValue(s.ID)
	if m.ResourceType.IsNull() || m.ResourceType.IsUnknown() || m.ResourceType.ValueString() != s.ResourceType {
		m.ResourceType = types.StringValue(s.ResourceType)
	}
	if m.ResourceID.IsNull() || m.ResourceID.IsUnknown() || !strings.EqualFold(m.ResourceID.ValueString(), s.ResourceID) {
		m.ResourceID = types.StringValue(s.ResourceID)
	}
	m.Status = types.StringValue(s.Status)
	m.ErrorCode = strOrNull(s.ErrorCode)
	m.ErrorMessage = strOrNull(s.ErrorMessage)
	m.LastCollectedAt = strOrNull(s.LastCollectedAt)
	m.CreatedAt = types.StringValue(s.CreatedAt)
}

func (r *diagnosticSettingResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan diagnosticSettingModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	sources, err := r.client.ConnectMonitorSources(ctx, plan.WorkspaceID.ValueString(), client.MonitorSourcesConnectRequest{
		Resources: []client.MonitorSourceRef{{Type: plan.ResourceType.ValueString(), ID: plan.ResourceID.ValueString()}},
	})
	if err != nil {
		resp.Diagnostics.AddError("Failed to connect the resource to the monitor workspace", err.Error())
		return
	}
	if len(sources) == 0 {
		resp.Diagnostics.AddError("Failed to connect the resource to the monitor workspace",
			"The platform answered without any connected source.")
		return
	}
	// Collection starts at the next pass (within a minute): the source is
	// `activating` and is deliberately not waited for.
	applySource(&plan, &sources[0])
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// find looks the source up among the workspace's candidates. A nil result
// without error means it is no longer connected.
func (r *diagnosticSettingResource) find(ctx context.Context, workspaceID, id string) (*client.MonitorSource, error) {
	list, err := r.client.ListMonitorSources(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	for i := range list {
		if s := list[i].Source; s != nil && strings.EqualFold(s.ID, id) {
			return s, nil
		}
	}
	return nil, nil
}

// keptWhileDeleting tells whether a connection missing from the candidates is
// kept while its resource is being deleted. The platform keeps the connection
// until the resource is gone for every type but `bastion`, whose connection is
// deleted as soon as the bastion is being deleted
// (app/services/monitor_sources_bastions.py).
func keptWhileDeleting(resourceType string) bool {
	switch resourceType {
	case "vm", "vm_scale_set", "container", "container_scale_set", "database",
		"vpn_gateway", "registry", "load_balancer", "application_gateway":
		return true
	}
	return false
}

// resourceStatus reads the status of the connected resource itself. A
// database is looked up in each engine: the connection does not say which.
func (r *diagnosticSettingResource) resourceStatus(ctx context.Context, resourceType, id string) (string, error) {
	switch resourceType {
	case "vm":
		v, err := r.client.GetVMInstance(ctx, id)
		return statusOf(v, err, func() string { return v.Status })
	case "vm_scale_set":
		v, err := r.client.GetVMScaleSet(ctx, id)
		return statusOf(v, err, func() string { return v.Status })
	case "container":
		v, err := r.client.GetContainer(ctx, id)
		return statusOf(v, err, func() string { return v.Status })
	case "container_scale_set":
		v, err := r.client.GetContainerScaleSet(ctx, id)
		return statusOf(v, err, func() string { return v.Status })
	case "vpn_gateway":
		v, err := r.client.GetVPNGateway(ctx, id)
		return statusOf(v, err, func() string { return v.Status })
	case "registry":
		v, err := r.client.GetRegistry(ctx, id)
		return statusOf(v, err, func() string { return v.Status })
	case "load_balancer":
		v, err := r.client.GetLoadBalancer(ctx, id)
		return statusOf(v, err, func() string { return v.Status })
	case "application_gateway":
		v, err := r.client.GetApplicationGateway(ctx, id)
		return statusOf(v, err, func() string { return v.Status })
	case "bastion":
		v, err := r.client.GetBastion(ctx, id)
		return statusOf(v, err, func() string { return v.Status })
	case "database":
		lookups := []func() (string, error){
			func() (string, error) {
				v, err := r.client.GetDbPg(ctx, id)
				return statusOf(v, err, func() string { return v.Status })
			},
			func() (string, error) {
				v, err := r.client.GetDbValkey(ctx, id)
				return statusOf(v, err, func() string { return v.Status })
			},
			func() (string, error) {
				v, err := r.client.GetDbMysql(ctx, id)
				return statusOf(v, err, func() string { return v.Status })
			},
			func() (string, error) {
				v, err := r.client.GetDbFerretdb(ctx, id)
				return statusOf(v, err, func() string { return v.Status })
			},
		}
		// A 404 or a 403 on one engine says nothing about the others: the
		// next engine is tried. The last error is returned when none answers.
		var last error
		for _, lookup := range lookups {
			status, err := lookup()
			if err == nil || (!client.IsNotFound(err) && !client.IsForbidden(err)) {
				return status, err
			}
			last = err
		}
		return "", last
	}
	return "", fmt.Errorf("unsupported resource_type %q", resourceType)
}

// statusOf returns the status of a fetched resource, or the fetch error.
func statusOf[T any](v *T, err error, status func() string) (string, error) {
	if err != nil {
		return "", err
	}
	if v == nil {
		return "", nil
	}
	return status(), nil
}

func (r *diagnosticSettingResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state diagnosticSettingModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	s, err := r.find(ctx, state.WorkspaceID.ValueString(), state.ID.ValueString())
	if err != nil {
		if client.IsNotFound(err) { // workspace gone or being deleted
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Failed to read monitor sources", err.Error())
		return
	}
	if s == nil {
		// The platform leaves a resource being deleted out of the candidates,
		// while its connection lasts until the resource is gone: keep it.
		// Not for a bastion (its connection is deleted as soon as the bastion
		// is being deleted), nor without a known type (import of an unknown
		// connection): removed, as before.
		resourceType := state.ResourceType.ValueString()
		if !keptWhileDeleting(resourceType) {
			resp.State.RemoveResource(ctx)
			return
		}
		status, err := r.resourceStatus(ctx, resourceType, state.ResourceID.ValueString())
		if err != nil && !client.IsNotFound(err) && !client.IsForbidden(err) {
			resp.Diagnostics.AddError("Failed to read the connected resource", err.Error())
			return
		}
		if err == nil && status == "deleting" {
			// Previous state kept as is, `status` included.
			return
		}
		resp.State.RemoveResource(ctx)
		return
	}
	applySource(&state, s)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update only sees a change of case of a UUID (anything else forces
// replacement): nothing to send, the server-side attributes are kept.
func (r *diagnosticSettingResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state diagnosticSettingModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	plan.ID, plan.Status, plan.ErrorCode, plan.ErrorMessage = state.ID, state.Status, state.ErrorCode, state.ErrorMessage
	plan.LastCollectedAt, plan.CreatedAt = state.LastCollectedAt, state.CreatedAt
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *diagnosticSettingResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state diagnosticSettingModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	err := r.client.DisconnectMonitorSource(ctx, state.WorkspaceID.ValueString(), state.ID.ValueString())
	if err != nil && !client.IsNotFound(err) {
		resp.Diagnostics.AddError("Failed to disconnect the resource from the monitor workspace", err.Error())
	}
}

// ImportState parses `<workspace_id>/<source_id>`.
func (r *diagnosticSettingResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	parts := strings.SplitN(req.ID, "/", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		resp.Diagnostics.AddError("Invalid import ID",
			"Expected `<workspace_id>/<source_id>`, got: "+req.ID)
		return
	}
	// The API renders UUIDs in lowercase.
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("workspace_id"), strings.ToLower(parts[0]))...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), strings.ToLower(parts[1]))...)
}
