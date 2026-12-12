// Package monitoralerttemplates implements the ccp_monitor_alert_templates
// data source (cetic-cloud-platform#2227): the static catalog of ready-made
// alert rules (`vm_cpu_high`, `container_down`, `bastion_session_long`,
// `app_http_5xx`, …) to feed
// a ccp_monitor_alert_rule.
package monitoralerttemplates

import (
	"context"
	"fmt"

	"github.com/cetic-group/terraform-provider-ccp/internal/client"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ datasource.DataSource              = (*templatesDataSource)(nil)
	_ datasource.DataSourceWithConfigure = (*templatesDataSource)(nil)
)

// ResourceTypes are the `resource_type` values of the platform's catalog
// (app/services/monitor_alertes_modeles.py, 59 templates in v4.48.0), in the
// order of the catalog.
var ResourceTypes = []string{
	"vm", "container", "vm_scale_set", "container_scale_set", "database",
	"vpn_gateway", "registry", "load_balancer", "application_gateway",
	"ccks_cluster", "probe", "bastion", "application",
}

func New() datasource.DataSource { return &templatesDataSource{} }

type templatesDataSource struct{ client *client.Client }

type templatesModel struct {
	WorkspaceID  types.String    `tfsdk:"workspace_id"`
	ResourceType types.String    `tfsdk:"resource_type"`
	Templates    []templateModel `tfsdk:"templates"`
}

type templateModel struct {
	ID           types.String  `tfsdk:"id"`
	ResourceType types.String  `tfsdk:"resource_type"`
	Signal       types.String  `tfsdk:"signal"`
	Query        types.String  `tfsdk:"query"`
	Operator     types.String  `tfsdk:"operator"`
	Threshold    types.Float64 `tfsdk:"threshold"`
	ForSeconds   types.Int64   `tfsdk:"for_seconds"`
	Severity     types.String  `tfsdk:"severity"`
}

func (d *templatesDataSource) Metadata(_ context.Context, _ datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = "ccp_monitor_alert_templates"
}

func (d *templatesDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Lists the ready-made CCP Monitor alert rule templates (static catalog), to " +
			"copy into a `ccp_monitor_alert_rule`.",
		Attributes: map[string]schema.Attribute{
			"workspace_id": schema.StringAttribute{
				MarkdownDescription: "UUID of the CCP Monitor workspace the catalog is read through.",
				Required:            true,
			},
			"resource_type": schema.StringAttribute{
				MarkdownDescription: "Optional filter: `vm`, `container`, `vm_scale_set`, " +
					"`container_scale_set`, `database`, `vpn_gateway`, `registry`, `load_balancer`, " +
					"`application_gateway`, `ccks_cluster`, `probe`, `bastion` or `application`.",
				Optional:   true,
				Validators: []validator.String{stringvalidator.OneOf(ResourceTypes...)},
			},
			"templates": schema.ListNestedAttribute{
				MarkdownDescription: "Templates, in the order returned by the API.",
				Computed:            true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"id": schema.StringAttribute{
							MarkdownDescription: "Template id (e.g. `vm_cpu_high`), for `ccp_monitor_alert_rule.template`.",
							Computed:            true,
						},
						"resource_type": schema.StringAttribute{MarkdownDescription: "Kind of resource watched.", Computed: true},
						"signal":        schema.StringAttribute{MarkdownDescription: "`metrics` or `logs`.", Computed: true},
						"query":         schema.StringAttribute{MarkdownDescription: "PromQL or LogQL query.", Computed: true},
						"operator":      schema.StringAttribute{MarkdownDescription: "Comparison operator.", Computed: true},
						"threshold":     schema.Float64Attribute{MarkdownDescription: "Suggested threshold.", Computed: true},
						"for_seconds":   schema.Int64Attribute{MarkdownDescription: "Suggested duration, in seconds.", Computed: true},
						"severity":      schema.StringAttribute{MarkdownDescription: "Suggested severity.", Computed: true},
					},
				},
			},
		},
	}
}

func (d *templatesDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	c, ok := req.ProviderData.(*client.Client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected Data Source Configure Type",
			fmt.Sprintf("Expected *client.Client, got: %T", req.ProviderData))
		return
	}
	d.client = c
}

func (d *templatesDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var cfg templatesModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	tpls, err := d.client.ListMonitorAlertTemplates(ctx, cfg.WorkspaceID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Unable to read CCP Monitor alert templates", err.Error())
		return
	}
	filter := cfg.ResourceType.ValueString()
	cfg.Templates = make([]templateModel, 0, len(tpls))
	for _, t := range tpls {
		if filter != "" && t.ResourceType != filter {
			continue
		}
		cfg.Templates = append(cfg.Templates, templateModel{
			ID:           types.StringValue(t.ID),
			ResourceType: types.StringValue(t.ResourceType),
			Signal:       types.StringValue(t.Signal),
			Query:        types.StringValue(t.Query),
			Operator:     types.StringValue(t.Operator),
			Threshold:    types.Float64Value(t.Threshold),
			ForSeconds:   types.Int64Value(t.ForSeconds),
			Severity:     types.StringValue(t.Severity),
		})
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &cfg)...)
}
