// Package monitork8scollector implements the ccp_monitor_k8s_collector
// Terraform resource (cetic-cloud-platform#2229): a managed Kubernetes
// cluster connected to a CCP Monitor workspace through a collector the
// platform installs in the cluster.
//
// API: `GET|PUT|DELETE /v1/monitor/ccks-clusters/{cluster_id}`. A cluster
// feeds one workspace at most; PUT creates and updates.
package monitork8scollector

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/cetic-group/terraform-provider-ccp/internal/client"
	"github.com/cetic-group/terraform-provider-ccp/internal/resources/monitorworkspace"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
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
	_ resource.Resource                = (*collectorResource)(nil)
	_ resource.ResourceWithConfigure   = (*collectorResource)(nil)
	_ resource.ResourceWithImportState = (*collectorResource)(nil)
)

// statusRemoving: the collector is on its way out, the cluster is already
// disconnected (its ingestion key is revoked).
const statusRemoving = "removing"

// A removal holds the cluster for a few minutes: connecting it again waits.
// Variables for the tests.
var (
	RetryInterval = 10 * time.Second
	RetryTimeout  = 15 * time.Minute
)

var reUUID = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func New() resource.Resource { return &collectorResource{} }

type collectorResource struct{ client *client.Client }

type collectorModel struct {
	ID                    types.String `tfsdk:"id"`
	ClusterID             types.String `tfsdk:"cluster_id"`
	WorkspaceID           types.String `tfsdk:"workspace_id"`
	Signals               types.Set    `tfsdk:"signals"`
	Status                types.String `tfsdk:"status"`
	ErrorCode             types.String `tfsdk:"error_code"`
	ErrorMessage          types.String `tfsdk:"error_message"`
	InClusterEndpointGRPC types.String `tfsdk:"in_cluster_endpoint_grpc"`
	InClusterEndpointHTTP types.String `tfsdk:"in_cluster_endpoint_http"`
	CreatedAt             types.String `tfsdk:"created_at"`
}

func (r *collectorResource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = "ccp_monitor_k8s_collector"
}

func (r *collectorResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	uuid := []validator.String{stringvalidator.RegexMatches(reUUID, "must be a UUID")}
	stable := func(desc string) schema.StringAttribute {
		return schema.StringAttribute{
			MarkdownDescription: desc,
			Computed:            true,
			PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
		}
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Connects a managed Kubernetes cluster to a `ccp_monitor_workspace`: the platform " +
			"installs an OpenTelemetry collector in the cluster (namespace `ccp-monitor`) that sends its metrics, " +
			"logs and traces to the workspace. The installation is not waited for.",
		Attributes: map[string]schema.Attribute{
			"id": stable("UUID of the cluster."),
			"cluster_id": schema.StringAttribute{
				MarkdownDescription: "UUID of the `ccp_k8s_cluster`. Forces replacement.",
				Required:            true,
				Validators:          uuid,
				PlanModifiers:       []planmodifier.String{monitorworkspace.RequiresReplaceUnlessCase()},
			},
			"workspace_id": schema.StringAttribute{
				MarkdownDescription: "UUID of the `ccp_monitor_workspace`, which must be `active` and in the region " +
					"of the cluster. Changing it moves the cluster in place; the data already written stays in the " +
					"former workspace.",
				Required:   true,
				Validators: uuid,
			},
			"signals": schema.SetAttribute{
				MarkdownDescription: "Signals collected, at least one of `metrics`, `logs` and `traces`. Each one is " +
					"billed as ingestion into the workspace.",
				Required:    true,
				ElementType: types.StringType,
				Validators: []validator.Set{
					setvalidator.SizeAtLeast(1),
					setvalidator.ValueStringsAre(stringvalidator.OneOf("metrics", "logs", "traces")),
				},
			},
			"status": schema.StringAttribute{
				MarkdownDescription: "`installing`, `active` or `error`.",
				Computed:            true,
			},
			"error_code": schema.StringAttribute{
				MarkdownDescription: "Stable code of the failure, otherwise null.",
				Computed:            true,
			},
			"error_message": schema.StringAttribute{
				MarkdownDescription: "Reason of the failure, otherwise null.",
				Computed:            true,
			},
			"in_cluster_endpoint_grpc": stable("OTLP/gRPC address of the collector, for the applications of the cluster."),
			"in_cluster_endpoint_http": stable("OTLP/HTTP address of the collector, for the applications of the cluster."),
			"created_at":               stable("RFC 3339 time of the connection."),
		},
	}
}

func (r *collectorResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

// applyComputed copies what the platform alone decides.
func applyComputed(m *collectorModel, c *client.MonitorK8sCollector) {
	m.ID = types.StringValue(strings.ToLower(c.ClusterID))
	m.Status = types.StringValue(c.Status)
	m.ErrorCode = types.StringPointerValue(c.ErrorCode)
	m.ErrorMessage = types.StringPointerValue(c.ErrorMessage)
	m.InClusterEndpointGRPC = types.StringValue(c.InClusterEndpointGRPC)
	m.InClusterEndpointHTTP = types.StringValue(c.InClusterEndpointHTTP)
	m.CreatedAt = types.StringValue(c.CreatedAt)
}

// refuseConnected reports a cluster already connected: the PUT would silently
// take it over.
func (r *collectorResource) refuseConnected(ctx context.Context, cluster string) (diags diag.Diagnostics) {
	cur, err := r.client.GetMonitorK8sCollector(ctx, cluster)
	switch {
	case err == nil && cur.Status != statusRemoving:
		diags.AddAttributeError(path.Root("cluster_id"), "Cluster already connected",
			fmt.Sprintf("This cluster is already connected to the CCP Monitor workspace %s. Import it with "+
				"`terraform import <address> %s`, or disconnect it first.", cur.WorkspaceID, strings.ToLower(cluster)))
	case err != nil && !client.IsNotFound(err):
		diags.AddError("Failed to read the monitor collector of the cluster", err.Error())
	}
	return diags
}

// lostResponse reports whether err leaves the outcome of the request unknown:
// no response, or a 5xx.
func lostResponse(err error) bool {
	var apiErr *client.APIError
	return !errors.As(err, &apiErr) || apiErr.StatusCode >= http.StatusInternalServerError
}

// adopt reads back a connection whose PUT response was lost, so that it does
// not stay out of the state. Nil unless the cluster is connected as asked.
func (r *collectorResource) adopt(ctx context.Context, cluster string, body client.MonitorK8sCollectorPutRequest) *client.MonitorK8sCollector {
	c, err := r.client.GetMonitorK8sCollector(ctx, cluster)
	if err != nil || c.Status == statusRemoving || !strings.EqualFold(c.WorkspaceID, body.WorkspaceID) ||
		len(c.Signals) != len(body.Signals) {
		return nil
	}
	for _, s := range body.Signals {
		if !slices.Contains(c.Signals, s) {
			return nil
		}
	}
	return c
}

// put connects the cluster, waiting for a removal in progress to end. A
// cluster found connected, at creation or after such a wait, is refused.
func (r *collectorResource) put(ctx context.Context, m *collectorModel, create bool) (*client.MonitorK8sCollector, diag.Diagnostics) {
	cluster := m.ClusterID.ValueString()
	body := client.MonitorK8sCollectorPutRequest{WorkspaceID: m.WorkspaceID.ValueString()}
	diags := m.Signals.ElementsAs(ctx, &body.Signals, false)
	if diags.HasError() {
		return nil, diags
	}
	const failed = "Failed to connect the cluster to the monitor workspace"
	unlock, err := r.client.LockMonitorK8sCollector(ctx, cluster)
	if err != nil {
		diags.AddError(failed, err.Error())
		return nil, diags
	}
	defer unlock()
	deadline := time.Now().Add(RetryTimeout)
	for check := create; ; check = true {
		if check {
			diags.Append(r.refuseConnected(ctx, cluster)...)
			if diags.HasError() {
				return nil, diags
			}
		}
		c, err := r.client.PutMonitorK8sCollector(ctx, cluster, body)
		if err == nil {
			return c, diags
		}
		if lostResponse(err) {
			if c := r.adopt(ctx, cluster, body); c != nil {
				return c, diags
			}
		}
		if !client.HasCode(err, client.MonitorK8sRemovalInProgress) || time.Now().After(deadline) {
			diags.AddError(failed, err.Error())
			return nil, diags
		}
		select {
		case <-ctx.Done():
			diags.AddError(failed, ctx.Err().Error())
			return nil, diags
		case <-time.After(RetryInterval):
		}
	}
}

func (r *collectorResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan collectorModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	c, diags := r.put(ctx, &plan, true)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	applyComputed(&plan, c)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *collectorResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state collectorModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// `id` alone is known on import.
	c, err := r.client.GetMonitorK8sCollector(ctx, state.ID.ValueString())
	if client.IsNotFound(err) || (err == nil && c.Status == statusRemoving) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Failed to read the monitor collector of the cluster", err.Error())
		return
	}
	// The configured case of a UUID is kept.
	if !strings.EqualFold(state.ClusterID.ValueString(), c.ClusterID) {
		state.ClusterID = types.StringValue(c.ClusterID)
	}
	if !strings.EqualFold(state.WorkspaceID.ValueString(), c.WorkspaceID) {
		state.WorkspaceID = types.StringValue(c.WorkspaceID)
	}
	signals, diags := types.SetValueFrom(ctx, types.StringType, c.Signals)
	resp.Diagnostics.Append(diags...)
	state.Signals = signals
	applyComputed(&state, c)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *collectorResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan collectorModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	c, diags := r.put(ctx, &plan, false)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	// created_at is planned unchanged: kept as is.
	created := plan.CreatedAt
	applyComputed(&plan, c)
	plan.CreatedAt = created
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *collectorResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state collectorModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// The removal from the cluster goes on in the background.
	err := r.client.DeleteMonitorK8sCollector(ctx, state.ID.ValueString())
	if err != nil && !client.IsNotFound(err) {
		resp.Diagnostics.AddError("Failed to disconnect the cluster from the monitor workspace", err.Error())
	}
}

// ImportState takes the UUID of the cluster.
func (r *collectorResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if !reUUID.MatchString(req.ID) {
		resp.Diagnostics.AddError("Invalid import ID", "Expected the UUID of the cluster, got: "+req.ID)
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), strings.ToLower(req.ID))...)
}
