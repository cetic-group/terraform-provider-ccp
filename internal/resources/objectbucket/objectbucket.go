// Package objectbucket implements the ccp_object_bucket Terraform
// resource.
//
// An object bucket in CETIC Cloud is an S3 bucket owned by a per-tenant
// storage user. Provisioning and deletion are asynchronous: the API
// returns 201/202 with a transient status (`creating`, `deleting`) and a
// platform task performs the storage operations. The provider
// therefore polls GetObjectBucket after creation until the bucket reaches a
// quiescent state.
//
// Mutability matrix (handled in Update):
//
//   - name        RequiresReplace (S3 bucket names are immutable)
//   - region      RequiresReplace
//   - tags        RequiresReplace (no PATCH endpoint for tags)
//   - is_public   mutable in place (synchronous PATCH)
//   - cors_rule   mutable in place, opt-in (cors.go)
//   - versioning  mutable in place, opt-in, never disabled (versioning.go)
//
// Credentials (`access_key`, `secret_key`) are fetched via the
// `/credentials` endpoint after the bucket reaches `active` and stored in
// Terraform state. They are tenant-region-wide master credentials: every
// bucket of the same (tenant, region) shares them, and the API does not
// rotate them today.
package objectbucket

import (
	"context"
	"fmt"
	"regexp"
	"time"

	"github.com/cetic-group/terraform-provider-ccp/internal/client"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/listplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// Compile-time interface assertions.
var (
	_ resource.Resource                   = (*objectBucketResource)(nil)
	_ resource.ResourceWithConfigure      = (*objectBucketResource)(nil)
	_ resource.ResourceWithImportState    = (*objectBucketResource)(nil)
	_ resource.ResourceWithValidateConfig = (*objectBucketResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*objectBucketResource)(nil)
)

// New returns a freshly-constructed ccp_object_bucket resource.
// Wired in by provider.go via objectbucket.New.
func New() resource.Resource {
	return &objectBucketResource{}
}

// objectBucketResource is the framework Resource implementation. The client
// is stashed in Configure and reused by Create/Read/Update/Delete.
type objectBucketResource struct {
	client *client.Client
}

// objectBucketResourceModel mirrors the schema below 1-to-1. Tag names must
// match the schema attribute keys exactly.
type objectBucketResourceModel struct {
	ID             types.String `tfsdk:"id"`
	Name           types.String `tfsdk:"name"`
	Region         types.String `tfsdk:"region"`
	IsPublic       types.Bool   `tfsdk:"is_public"`
	CorsRule       types.List   `tfsdk:"cors_rule"`
	CorsRevision   types.String `tfsdk:"cors_revision"`
	Versioning     types.Object `tfsdk:"versioning"`
	Tags           types.List   `tfsdk:"tags"`
	EndpointURL    types.String `tfsdk:"endpoint_url"`
	SizeBytes      types.Int64  `tfsdk:"size_bytes"`
	Status         types.String `tfsdk:"status"`
	ErrorMessage   types.String `tfsdk:"error_message"`
	AccessKey      types.String `tfsdk:"access_key"`
	SecretKey      types.String `tfsdk:"secret_key"`
	CreatedAt      types.String `tfsdk:"created_at"`
	UpdatedAt      types.String `tfsdk:"updated_at"`
	EncryptionMode types.String `tfsdk:"encryption_mode"`
}

// bucketNamePattern matches the API constraint: S3-compliant DNS names,
// lowercase alphanumerics and hyphens, must start and end with an
// alphanumeric, length 3..63.
var bucketNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9\-]{1,61}[a-z0-9]$`)

// encryptionModePattern is a format check only: the platform validates the
// value, so a new mode needs no provider release.
var encryptionModePattern = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// encryptionNotAppliedError returns a diagnostic when a mode other than "none"
// was requested and the platform reports another one (an older platform ignores
// the field and creates the bucket without encryption).
func encryptionNotAppliedError(requested, reported string) diag.Diagnostics {
	var d diag.Diagnostics
	if requested == "" || requested == "none" {
		return d
	}
	if reported == "" {
		reported = "none"
	}
	if reported != requested {
		d.AddAttributeError(path.Root("encryption_mode"),
			"Encryption mode not applied by the platform",
			fmt.Sprintf("The bucket was created, but the platform did not apply the mode `%s` (reported: `%s`): "+
				"incompatible platform version or feature not enabled. The bucket is marked as tainted: "+
				"your files would not be protected by your key. Destroy it or apply again to replace it.",
				requested, reported))
	}
	return d
}

// Polling parameters.
//
//   - createPollTimeout: time we wait for `creating` → `active`.
//   - deletePollTimeout: time we wait for the API to start returning 404.
const (
	pollInterval      = 5 * time.Second
	createPollTimeout = 90 * time.Second
	deletePollTimeout = 120 * time.Second
)

// encryptionModeRequiresReplace replaces the bucket only when a known prior
// mode differs from the planned one. A null prior value (state written before
// this attribute existed, read without refresh) must never plan a replacement:
// that would delete a bucket and its files.
func encryptionModeRequiresReplace() planmodifier.String {
	return stringplanmodifier.RequiresReplaceIf(
		func(_ context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
			resp.RequiresReplace = !req.StateValue.IsNull() && !req.StateValue.IsUnknown() &&
				!req.PlanValue.IsNull() && !req.PlanValue.IsUnknown() &&
				!req.StateValue.Equal(req.PlanValue)
		},
		"Changing the encryption mode replaces the bucket: the bucket and all its files will be deleted.",
		"Changing the encryption mode replaces the bucket: the bucket and all its files will be deleted.",
	)
}

func (r *objectBucketResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = "ccp_object_bucket"
}

func (r *objectBucketResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages a CETIC Cloud S3 object bucket. " +
			"Buckets are owned by a per-tenant storage user; their S3 master " +
			"credentials are exposed as `access_key` and `secret_key` and are " +
			"shared by every bucket of the same `(tenant, region)`. Bucket " +
			"names must follow S3 DNS rules (lowercase, 3–63 chars). The " +
			"`is_public` flag is mutable in place; `name`, `region`, and " +
			"`tags` force replacement.",
		Blocks: map[string]schema.Block{
			"cors_rule":  corsRuleBlock(),
			"versioning": versioningBlock(),
		},
		Attributes: map[string]schema.Attribute{
			"cors_revision": corsRevisionAttribute(),
			"id": schema.StringAttribute{
				MarkdownDescription: "Server-assigned UUID of the bucket.",
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "Bucket name. Must follow S3 DNS rules: " +
					"lowercase letters, digits and hyphens; must start and end " +
					"with an alphanumeric; 3–63 characters. Bucket names are " +
					"immutable, so changes force replacement.",
				Required: true,
				Validators: []validator.String{
					stringvalidator.LengthBetween(3, 63),
					stringvalidator.RegexMatches(
						bucketNamePattern,
						"must be 3–63 chars, lowercase alphanumerics or hyphens, "+
							"starting and ending with an alphanumeric",
					),
				},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"region": schema.StringAttribute{
				MarkdownDescription: "CETIC Cloud region. One of `RNN` (Rennes, France), " +
					"`PAR` (Paris, France), or `ABJ` (Abidjan, Côte d'Ivoire).",
				Required: true,
				Validators: []validator.String{
					stringvalidator.OneOf("RNN", "PAR", "ABJ"),
				},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"is_public": schema.BoolAttribute{
				MarkdownDescription: "When true, the bucket policy grants anonymous " +
					"read access to its objects. Mutable in place via the API's " +
					"PATCH endpoint.",
				Optional: true,
				Computed: true,
				Default:  booldefault.StaticBool(false),
				PlanModifiers: []planmodifier.Bool{
					boolplanmodifier.UseStateForUnknown(),
				},
			},
			"encryption_mode": schema.StringAttribute{
				MarkdownDescription: "Encryption of the bucket's files, chosen at creation and not changeable in place: " +
					"`none` or `sse_c` (a key you provide on every read and write; " +
					"CETIC never knows the key and cannot recover it). " +
					"A bucket with a customer key always stays private: `is_public` cannot be `true` with `sse_c`. " +
					"The platform may refuse `sse_c` if it has not enabled it. " +
					"Left out, the existing mode is kept (`none` for a new bucket), which also suits an imported bucket. " +
					"Setting a different value than the existing one forces replacement of the bucket, which deletes the bucket and all its files; copy them first.",
				Optional: true,
				Computed: true,
				Validators: []validator.String{
					stringvalidator.RegexMatches(
						encryptionModePattern,
						"must start with a lowercase letter and contain only lowercase letters, digits and underscores (known values: `none`, `sse_c`)",
					),
				},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
					encryptionModeRequiresReplace(),
				},
			},
			"tags": schema.ListAttribute{
				MarkdownDescription: "Free-form labels attached to the bucket. The " +
					"API has no endpoint to mutate tags after creation, so " +
					"changes here force replacement.",
				Optional:    true,
				Computed:    true,
				ElementType: types.StringType,
				PlanModifiers: []planmodifier.List{
					listplanmodifier.RequiresReplace(),
					listplanmodifier.UseStateForUnknown(),
				},
			},
			"endpoint_url": schema.StringAttribute{
				MarkdownDescription: "Public S3 endpoint URL for the bucket's region " +
					"(e.g. `https://s3-rnn.cloud.cetic-group.com`). Null until the bucket " +
					"reaches `active`.",
				Computed: true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"size_bytes": schema.Int64Attribute{
				MarkdownDescription: "Total size of the objects stored in the bucket, " +
					"in bytes, as reported by the storage usage statistics.",
				Computed: true,
				// No UseStateForUnknown: the usage statistics move on their own, and an
				// in-place update re-reads them, so the plan must not promise the state
				// value (#117).
			},
			"status": schema.StringAttribute{
				MarkdownDescription: "Current lifecycle state. One of `creating`, " +
					"`active`, `deleting`, or `error`.",
				Computed: true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"error_message": schema.StringAttribute{
				MarkdownDescription: "Last error message reported by the provisioner, if any.",
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"access_key": schema.StringAttribute{
				MarkdownDescription: "S3 access key for this bucket's tenant in the " +
					"region. Tenant-region-wide master key — every bucket of the " +
					"same `(tenant, region)` shares it. Sensitive.",
				Computed:  true,
				Sensitive: true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"secret_key": schema.StringAttribute{
				MarkdownDescription: "S3 secret key paired with `access_key`. Sensitive.",
				Computed:            true,
				Sensitive:           true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"created_at": schema.StringAttribute{
				MarkdownDescription: "RFC 3339 timestamp at which the bucket was created.",
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"updated_at": schema.StringAttribute{
				MarkdownDescription: "RFC 3339 timestamp of the last server-side update.",
				Computed:            true,
				// No UseStateForUnknown: every in-place update moves it on the platform side,
				// so the plan must not promise the state value (#117).
			},
		},
	}
}

func (r *objectBucketResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		// Provider not yet configured (e.g. validate-only run). Nothing to do.
		return
	}
	c, ok := req.ProviderData.(*client.Client)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected provider data type",
			fmt.Sprintf("Expected *client.Client, got %T. This is a bug in the provider — please report it.", req.ProviderData),
		)
		return
	}
	r.client = c
}

func (r *objectBucketResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan objectBucketResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	tags, diags := stringsFromList(ctx, plan.Tags)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	createReq := client.ObjectBucketCreateRequest{
		Name:     plan.Name.ValueString(),
		Region:   plan.Region.ValueString(),
		IsPublic: plan.IsPublic.ValueBool(),
		Tags:     tags,
	}
	// "none" is the platform default: leaving it out keeps the payload of
	// configurations that never set the attribute unchanged.
	if m := plan.EncryptionMode.ValueString(); m != "" && m != "none" {
		createReq.EncryptionMode = m
	}

	created, err := r.client.CreateObjectBucket(ctx, createReq)
	if err != nil {
		switch {
		case client.IsConflict(err):
			resp.Diagnostics.AddError(
				"Object bucket name already exists in this region",
				fmt.Sprintf("CETIC Cloud rejected the create call with a 409 conflict. "+
					"Bucket names must be unique within a region. Underlying error: %s",
					err.Error()),
			)
			return
		default:
			// 422 (invalid bucket name per S3 rules) and other validation
			// errors land here — surface the API detail directly.
			resp.Diagnostics.AddError(
				"Failed to create object bucket",
				fmt.Sprintf("CETIC Cloud API error: %s", err.Error()),
			)
			return
		}
	}

	// The remote object exists from here on. Persist it before waiting: if
	// provisioning fails, Terraform keeps the resource (tainted) and replaces it
	// on the next apply. Dropped from state it would be neither destroyed nor
	// re-planned, and the next apply would strand it and create a second one.
	// The projection runs on a COPY: `plan` still carries the practitioner's
	// intent, which later code reads to decide follow-up calls (VNet isolation,
	// public IP attach). Overwriting it here would silently drop that intent.
	early := plan
	resp.Diagnostics.Append(applyBucketToModel(ctx, created, &early)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &early)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// State is written: an error here leaves the resource tainted, not orphaned.
	resp.Diagnostics.Append(encryptionNotAppliedError(createReq.EncryptionMode, created.EncryptionMode)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Wait for `creating` → `active`. An immediate `error` short-circuits.
	if err := pollForActive(ctx, r.client, created.ID, createPollTimeout); err != nil {
		resp.Diagnostics.AddError(
			"Object bucket failed to reach active state",
			fmt.Sprintf("Bucket %s did not reach `active` within %s: %s",
				created.ID, createPollTimeout, err.Error()),
		)
		return
	}

	// Re-fetch the authoritative record so endpoint_url, size_bytes,
	// timestamps and tags echo what the API has on file.
	fresh, err := r.client.GetObjectBucket(ctx, created.ID)
	if err != nil {
		resp.Diagnostics.AddError(
			"Failed to read object bucket after provisioning",
			fmt.Sprintf("Bucket %s was created but the follow-up GET failed: %s",
				created.ID, err.Error()),
		)
		return
	}

	diags = applyBucketToModel(ctx, fresh, &plan)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	if d := encryptionNotAppliedError(createReq.EncryptionMode, fresh.EncryptionMode); d.HasError() {
		// Persist what the platform reports, then fail: tainted, not orphaned.
		resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
		resp.Diagnostics.Append(d...)
		return
	}

	// CORS rules, once the bucket is active. A refusal never taints the bucket
	// (see applyCorsOnCreate): the state keeps the truth and a warning explains.
	resp.Diagnostics.Append(r.applyCorsOnCreate(ctx, created.ID, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Versioning, same rule: a refusal is a warning, never a tainted bucket.
	resp.Diagnostics.Append(r.applyVersioningOnCreate(ctx, created.ID, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Fetch credentials. The bucket is `active` per the poll above, so the API
	// should hand them out — but a `write`-scoped key is denied by design.
	//
	// ⚠️ On failure the two attributes MUST be written, not left as they are:
	// they are Computed, hence unknown at this point, and returning unknown
	// after apply is a protocol violation Terraform reports as a provider bug.
	if err := r.refreshCredentials(ctx, &plan, fresh); err != nil {
		blankCredentials(&plan)
		resp.Diagnostics.AddWarning(
			"Object bucket credentials not available",
			credentialsUnavailableDetail(created.ID, err),
		)
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *objectBucketResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state objectBucketResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	got, err := r.client.GetObjectBucket(ctx, state.ID.ValueString())
	if err != nil {
		if client.IsNotFound(err) {
			// Standard drift handling: bucket was deleted out-of-band.
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError(
			"Failed to read object bucket",
			fmt.Sprintf("CETIC Cloud API error for id %s: %s",
				state.ID.ValueString(), err.Error()),
		)
		return
	}

	// `deleting` is a transient state we leave in state as-is — the next
	// refresh will pick up the eventual 404 and remove the resource.
	if got.Status == client.BucketStatusDeleting {
		state.Status = types.StringValue(got.Status)
		resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
		return
	}

	diags := applyBucketToModel(ctx, got, &state)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	// CORS drift: only when the practitioner manages rules here. Without any
	// `cors_rule` the resource ignores CORS, so a configuration made elsewhere
	// is never reported as a difference to remove.
	if corsRuleCount(state.CorsRule) > 0 {
		cors, err := r.client.GetBucketCors(ctx, got.ID)
		if err != nil {
			resp.Diagnostics.AddError("Failed to read object bucket CORS rules",
				fmt.Sprintf("CETIC Cloud API error for id %s: %s", got.ID, err.Error()))
			return
		}
		if title, detail, warn := corsStatusWarning(got.ID, cors); warn {
			resp.Diagnostics.AddWarning(title, detail)
		}
		list, d := corsRulesToState(ctx, cors.Rules)
		resp.Diagnostics.Append(d...)
		if resp.Diagnostics.HasError() {
			return
		}
		state.CorsRule = list
		state.CorsRevision = revisionValue(cors.Revision)
	} else {
		state.CorsRevision = types.StringNull()
	}

	// Versioning drift: only when the practitioner manages it here, like CORS.
	if !state.Versioning.IsNull() {
		v, err := r.client.GetBucketVersioning(ctx, got.ID)
		if err != nil {
			resp.Diagnostics.AddError("Failed to read object bucket versioning",
				fmt.Sprintf("CETIC Cloud API error for id %s: %s", got.ID, err.Error()))
			return
		}
		if title, detail, warn := versioningStatusWarning(got.ID, v); warn {
			resp.Diagnostics.AddWarning(title, detail)
		}
		state.Versioning = versioningFromAPI(v)
	}

	// Refresh credentials only when the bucket is `active` — in any other
	// state the endpoint is likely to 409, and we'd rather keep whatever was
	// already in state than blank it out — and only when there is something
	// to gain from the call.
	//
	// A key that could not read the credentials at create time will never be
	// able to: `bucket:GetCredentials` hands out the tenant-region master key
	// and is denied to `write`-scoped keys by an explicit IAM Deny, which no
	// additional role attachment overrides. Calling the endpoint on every
	// Read then costs one guaranteed-403 request per plan, per refresh and per
	// apply, and prints a warning the practitioner can do nothing about — on a
	// resource whose two credential attributes are, in that setup, never
	// populated and therefore never referenced.
	if got.Status == client.BucketStatusActive && credentialsWorthRefreshing(&state) {
		if err := r.refreshCredentials(ctx, &state, got); err != nil {
			// A 403 here means a key that COULD read them no longer can —
			// worth reporting, unlike the steady state above, which never
			// reaches this branch.
			resp.Diagnostics.AddWarning(
				"Could not refresh object bucket credentials",
				credentialsUnavailableDetail(got.ID, err)+
					" Existing `access_key` / `secret_key` in state are left "+
					"untouched.",
			)
		}
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update handles the single mutable axis — is_public — via the synchronous
// PATCH endpoint. Any tags drift would have triggered RequiresReplace; if
// it somehow gets here, we surface a defensive diagnostic.
func (r *objectBucketResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state objectBucketResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	id := state.ID.ValueString()

	// Defensive check: tags should have triggered RequiresReplace before we
	// ever reach Update. If we still see a divergence, refuse rather than
	// silently dropping the change.
	if !plan.Tags.Equal(state.Tags) {
		resp.Diagnostics.AddError(
			"Object bucket tags cannot be updated in place",
			"The CETIC Cloud API does not expose an endpoint to mutate bucket "+
				"tags. Changing `tags` should force replacement; reaching this "+
				"branch indicates a provider bug — please report it.",
		)
		return
	}

	// Two writes can depend on each other: the platform refuses to make a bucket
	// private while a rule with the origin `*` remains. Going public → private
	// therefore writes the CORS rules first; every other change keeps the
	// visibility first (a `*` rule needs the bucket to be public already).
	updateVisibility := func() bool {
		if plan.IsPublic.Equal(state.IsPublic) {
			return true
		}
		newVal := plan.IsPublic.ValueBool()
		if _, err := r.client.UpdateObjectBucket(ctx, id, client.ObjectBucketUpdateRequest{
			IsPublic: &newVal,
		}); err != nil {
			if client.IsConflict(err) {
				resp.Diagnostics.AddError(
					"Object bucket update conflicts with current state",
					fmt.Sprintf("CETIC Cloud rejected the PATCH for bucket %s: %s",
						id, err.Error()),
				)
				return false
			}
			resp.Diagnostics.AddError(
				"Failed to update object bucket",
				fmt.Sprintf("CETIC Cloud API error for id %s: %s", id, err.Error()),
			)
			return false
		}
		return true
	}

	// CORS rules, only when the practitioner manages some: a bucket whose state
	// has no rule and whose configuration has none is left alone, so a
	// configuration made from the console or the CLI (or an imported bucket) is
	// never deleted by an unrelated change. Removing every block of a bucket that
	// had some deletes them.
	var corsRevision types.String
	corsWritten := false
	updateCors := func() bool {
		if corsRuleCount(plan.CorsRule) == 0 && corsRuleCount(state.CorsRule) == 0 {
			return true
		}
		if plan.CorsRule.Equal(state.CorsRule) {
			return true
		}
		rules, d := corsRulesFromPlan(ctx, plan.CorsRule)
		resp.Diagnostics.Append(d...)
		if resp.Diagnostics.HasError() {
			return false
		}
		rev, err := r.writeCors(ctx, id, rules, state.CorsRevision.ValueString())
		if err != nil {
			resp.Diagnostics.AddError("Failed to update CORS rules",
				fmt.Sprintf("CETIC Cloud refused the CORS rules of bucket %s: %s", id, err.Error()))
			return false
		}
		corsRevision = revisionValue(rev)
		corsWritten = true
		return true
	}

	if state.IsPublic.ValueBool() && !plan.IsPublic.ValueBool() {
		if !updateCors() || !updateVisibility() {
			return
		}
	} else if !updateVisibility() || !updateCors() {
		return
	}

	// Versioning, only when the practitioner manages it. Without the block the
	// resource stops managing it: nothing is written (it is never disabled).
	planV, d := versioningFromObject(ctx, plan.Versioning)
	resp.Diagnostics.Append(d...)
	stateV, d := versioningFromObject(ctx, state.Versioning)
	resp.Diagnostics.Append(d...)
	if resp.Diagnostics.HasError() {
		return
	}
	// The retention is only sent when it is written in the configuration. Unset,
	// the plan carries the state value (UseStateForUnknown), which a saved plan or
	// `-refresh=false` may hold stale: sending it would overwrite a retention
	// changed in the console in the meantime.
	if planV != nil {
		var cfgDays types.Int64
		resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("versioning").AtName("noncurrent_version_expiration_days"), &cfgDays)...)
		if resp.Diagnostics.HasError() {
			return
		}
		if cfgDays.IsNull() {
			planV.NoncurrentVersionExpirationDays = types.Int64Unknown()
		}
	}
	switch {
	case planV == nil:
		plan.Versioning = nullVersioning()
	case versioningNeedsWrite(planV, stateV):
		out, err := r.client.PutBucketVersioning(ctx, id, versioningRequest(planV))
		if err != nil {
			resp.Diagnostics.AddError("Failed to update versioning",
				fmt.Sprintf("CETIC Cloud refused the versioning of bucket %s: %s", id, err.Error()))
			return
		}
		plan.Versioning = versioningFromAPI(out)
	default:
		plan.Versioning = keptVersioning(planV, stateV)
	}

	// The revision is a computed attribute: known after apply, always. It is the
	// one returned by the write when there was one, otherwise the previous one.
	if corsWritten {
		plan.CorsRevision = corsRevision
	} else {
		plan.CorsRevision = state.CorsRevision
	}

	// Re-fetch and project onto state.
	fresh, err := r.client.GetObjectBucket(ctx, id)
	if err != nil {
		resp.Diagnostics.AddError(
			"Failed to read object bucket after update",
			fmt.Sprintf("Bucket %s was updated but the follow-up GET failed: %s",
				id, err.Error()),
		)
		return
	}

	diags := applyBucketToModel(ctx, fresh, &plan)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Carry forward credentials from prior state — they don't rotate on
	// update — but refresh opportunistically if the bucket is still active.
	plan.AccessKey = state.AccessKey
	plan.SecretKey = state.SecretKey
	if fresh.Status == client.BucketStatusActive {
		_ = r.refreshCredentials(ctx, &plan, fresh) // soft failure, ignore
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *objectBucketResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state objectBucketResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	id := state.ID.ValueString()

	if err := r.client.DeleteObjectBucket(ctx, id); err != nil {
		// Treat "already gone" as success.
		if client.IsNotFound(err) {
			return
		}
		if client.IsConflict(err) {
			resp.Diagnostics.AddError(
				"Object bucket deletion conflicts with current state",
				fmt.Sprintf("CETIC Cloud refused to delete bucket %s: %s", id, err.Error()),
			)
			return
		}
		resp.Diagnostics.AddError(
			"Failed to delete object bucket",
			fmt.Sprintf("CETIC Cloud API error for id %s: %s", id, err.Error()),
		)
		return
	}

	// Poll for 404. If we time out, warn but let Terraform drop the resource;
	// the backend is converging asynchronously.
	pollErr := client.Poll(ctx, pollInterval, deletePollTimeout, func(ctx context.Context) (bool, error) {
		_, err := r.client.GetObjectBucket(ctx, id)
		if err == nil {
			return false, nil
		}
		if client.IsNotFound(err) {
			return true, nil
		}
		return false, err
	})
	if pollErr != nil {
		resp.Diagnostics.AddWarning(
			"Object bucket deletion did not complete within the timeout",
			fmt.Sprintf("Bucket %s was scheduled for deletion but did not disappear "+
				"within %s: %s. Terraform will remove the resource from state; the "+
				"CETIC Cloud backend should finish the teardown asynchronously.",
				id, deletePollTimeout, pollErr.Error()),
		)
	}
}

// ImportState lets users adopt an existing bucket with `terraform import
// ccp_object_bucket.example <uuid>`. Read fills the rest, including
// credentials when the bucket is active.
func (r *objectBucketResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// refreshCredentials calls GET /v1/buckets/{id}/credentials and patches the
// `access_key` / `secret_key` fields of dst. Returns an error if the call
// fails so the caller can choose to surface a warning vs. abort. When src
// is non-active the call is skipped and the function returns nil — callers
// that care should pre-check src.Status.
// blankCredentials pins `access_key` / `secret_key` to NULL.
//
// ⚠️ **The whole point of #72.** These two attributes are Computed, so before
// apply Terraform holds them as *unknown*. When the credentials endpoint
// refuses, leaving them untouched keeps them unknown — and the protocol
// forbids that after apply:
//
//	Error: Provider returned invalid result object after apply
//	  […] still indicated an unknown value for […].access_key.
//	  All values must be known after apply, so this is always a bug in
//	  the provider […]
//
// Null is not a fallback here, it is the truth: this API key cannot read them.
// The bucket itself is fully usable — only two optional attributes are empty.
// credentialsWorthRefreshing reports whether re-reading `/credentials` can
// change anything.
//
// Both attributes null means the previous read was denied — a permanent IAM
// decision for `write`-scoped keys, not a transient failure. Skipping the call
// keeps the steady state silent and saves a request that is known to fail. A
// key that gains the permission repopulates them on the next create, import or
// replacement; a key that loses it still gets the warning, since state then
// holds values and this returns true.
func credentialsWorthRefreshing(m *objectBucketResourceModel) bool {
	return !(m.AccessKey.IsNull() && m.SecretKey.IsNull())
}

func blankCredentials(dst *objectBucketResourceModel) {
	dst.AccessKey = types.StringNull()
	dst.SecretKey = types.StringNull()
}

// credentialsUnavailableDetail explains why credentials are missing, telling a
// permanent refusal apart from a transient one.
//
// ⚠️ 403 is deliberate and no `write`-scoped key can escape it:
// `GET /v1/buckets/{id}/credentials` hands out the tenant's S3 **master key**,
// so `bucket:GetCredentials` sits in the platform's
// READ_ONLY_ALL_SENSITIVE_DISCLOSURE_DENY list. A `write` key inherits both
// `Member` and `ReadOnlyAll`, and an explicit Deny beats any Allow — attaching
// another role changes nothing.
//
// Telling the user to "re-run once provisioning settles" on that path sends
// them chasing a latency that does not exist.
func credentialsUnavailableDetail(id string, err error) string {
	if client.IsForbidden(err) {
		return fmt.Sprintf(
			"Bucket %s is active, but this API key is not allowed to read its "+
				"S3 credentials: %s\n\n"+
				"This is a permanent IAM decision, not a transient failure — the "+
				"credentials endpoint hands out the tenant's master key, so it is "+
				"denied to `write`-scoped keys and re-running apply will not help. "+
				"`access_key` and `secret_key` are therefore null; the bucket "+
				"itself is fully usable. Read them with an admin-scoped key, or "+
				"from the console.", id, err.Error())
	}
	return fmt.Sprintf(
		"Bucket %s is active but the credentials endpoint returned: %s. "+
			"Re-run `terraform apply` once provisioning settles to populate "+
			"`access_key` and `secret_key`.", id, err.Error())
}

func (r *objectBucketResource) refreshCredentials(ctx context.Context, dst *objectBucketResourceModel, src *client.ObjectBucket) error {
	if src.Status != client.BucketStatusActive {
		return nil
	}
	creds, err := r.client.GetObjectBucketCredentials(ctx, src.ID)
	if err != nil {
		return err
	}
	dst.AccessKey = types.StringValue(creds.AccessKey)
	dst.SecretKey = types.StringValue(creds.SecretKey)
	// The credentials response carries a definitive endpoint URL — prefer
	// it over the bucket record's nullable one when populated.
	if creds.EndpointURL != "" {
		dst.EndpointURL = types.StringValue(creds.EndpointURL)
	}
	return nil
}

// pollForActive polls GetObjectBucket every pollInterval up to timeout,
// stopping when the bucket reaches `active`. Reaching `error` is treated as
// a hard failure and surfaces error_message. The 404 case is also a hard
// failure here — the caller should not be polling for a deleted bucket.
func pollForActive(ctx context.Context, c *client.Client, id string, timeout time.Duration) error {
	return client.Poll(ctx, pollInterval, timeout, func(ctx context.Context) (bool, error) {
		cur, err := c.GetObjectBucket(ctx, id)
		if err != nil {
			return false, err
		}
		switch cur.Status {
		case client.BucketStatusActive:
			return true, nil
		case client.BucketStatusError:
			msg := ""
			if cur.ErrorMessage != nil {
				msg = *cur.ErrorMessage
			}
			return false, fmt.Errorf("bucket %s entered error state: %s", cur.ID, msg)
		default:
			return false, nil
		}
	})
}

// applyBucketToModel populates the framework model from the API
// representation. Always called after a successful Create/Read/Update so
// state reflects the authoritative server view. Tags are normalised so a
// `nil` API response and an empty list both produce an empty list in state
// (avoids spurious diffs against an Optional+Computed list attribute).
//
// `access_key` / `secret_key` are deliberately NOT touched here — they are
// fetched from a separate endpoint by refreshCredentials.
func applyBucketToModel(ctx context.Context, src *client.ObjectBucket, dst *objectBucketResourceModel) diag.Diagnostics {
	dst.ID = types.StringValue(src.ID)
	dst.Name = types.StringValue(src.Name)
	dst.Region = types.StringValue(src.Region)
	dst.IsPublic = types.BoolValue(src.IsPublic)
	dst.SizeBytes = types.Int64Value(src.SizeBytes)
	// An older platform does not return the field: that means "none".
	if src.EncryptionMode == "" {
		dst.EncryptionMode = types.StringValue("none")
	} else {
		dst.EncryptionMode = types.StringValue(src.EncryptionMode)
	}
	dst.Status = types.StringValue(src.Status)
	dst.EndpointURL = stringPtrToValue(src.EndpointURL)
	dst.ErrorMessage = stringPtrToValue(src.ErrorMessage)
	dst.CreatedAt = types.StringValue(src.CreatedAt.Format(time.RFC3339))
	dst.UpdatedAt = types.StringValue(src.UpdatedAt.Format(time.RFC3339))

	tagValues := make([]string, 0, len(src.Tags))
	tagValues = append(tagValues, src.Tags...)
	tagsList, diags := types.ListValueFrom(ctx, types.StringType, tagValues)
	if diags.HasError() {
		return diags
	}
	dst.Tags = tagsList
	return diags
}

// stringPtrToValue collapses a *string into a framework String value: nil →
// Null, otherwise the underlying string.
func stringPtrToValue(p *string) types.String {
	if p == nil {
		return types.StringNull()
	}
	return types.StringValue(*p)
}

// stringsFromList converts the framework List representation into a Go
// slice. Null and unknown both collapse to nil so callers can hand the
// result straight to the API client.
func stringsFromList(ctx context.Context, list types.List) ([]string, diag.Diagnostics) {
	if list.IsNull() || list.IsUnknown() {
		return nil, nil
	}
	out := make([]string, 0, len(list.Elements()))
	diags := list.ElementsAs(ctx, &out, false)
	if diags.HasError() {
		return nil, diags
	}
	return out, diags
}

// int64UseStateForUnknown is a tiny helper that returns a planmodifier.Int64
// equivalent to stringplanmodifier.UseStateForUnknown — the framework does
// not expose one for Int64 in older versions of the helpers, so we wrap the
// modifier inline. With v1.13+ the dedicated helper is available; using a
// thin shim keeps this file self-contained and compatible across the
// minimum supported framework versions.
func int64UseStateForUnknown() planmodifier.Int64 {
	return useStateForUnknownInt64Modifier{}
}

type useStateForUnknownInt64Modifier struct{}

func (m useStateForUnknownInt64Modifier) Description(_ context.Context) string {
	return "Once set, the value of this attribute in state will not change."
}

func (m useStateForUnknownInt64Modifier) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (m useStateForUnknownInt64Modifier) PlanModifyInt64(_ context.Context, req planmodifier.Int64Request, resp *planmodifier.Int64Response) {
	// Do nothing if there is no state value (resource being created).
	if req.StateValue.IsNull() {
		return
	}
	// Do nothing if the plan value is known (already set by config or other
	// modifier).
	if !req.PlanValue.IsUnknown() {
		return
	}
	// Do nothing if there is a known config value.
	if !req.ConfigValue.IsNull() {
		return
	}
	resp.PlanValue = req.StateValue
}

// ModifyPlan reports at plan time what the platform would refuse or what has a
// consequence the plan alone does not show (versioning, see versioning.go).
func (r *objectBucketResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return // destroy
	}
	p := path.Root("versioning")
	var planObj types.Object
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, p, &planObj)...)
	planV, d := versioningFromObject(ctx, planObj)
	resp.Diagnostics.Append(d...)
	var stateV *versioningModel
	creating := req.State.Raw.IsNull()
	if !creating {
		var stateObj types.Object
		resp.Diagnostics.Append(req.State.GetAttribute(ctx, p, &stateObj)...)
		stateV, d = versioningFromObject(ctx, stateObj)
		resp.Diagnostics.Append(d...)
	}
	if resp.Diagnostics.HasError() {
		return
	}

	// A retention absent from the configuration is not sent (see Update): the
	// platform answers the one in place, which may differ from the state value
	// UseStateForUnknown put in the plan (changed in the console, saved plan or
	// `-refresh=false`). When a write is planned, the plan must therefore not
	// promise that value — Terraform would reject the apply as an inconsistent
	// result. Without a write, the state value stands.
	if planV != nil && (stateV == nil || !planV.Status.Equal(stateV.Status)) {
		daysPath := p.AtName("noncurrent_version_expiration_days")
		var cfgDays types.Int64
		resp.Diagnostics.Append(req.Config.GetAttribute(ctx, daysPath, &cfgDays)...)
		if resp.Diagnostics.HasError() {
			return
		}
		if cfgDays.IsNull() {
			resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, daysPath, types.Int64Unknown())...)
		}
	}

	switch {
	case planV != nil && creating && planV.Status.ValueString() == "Suspended":
		resp.Diagnostics.AddAttributeError(p.AtName("status"), "A new bucket cannot be created with suspended versioning",
			"A bucket that was never versioned has nothing to suspend. Use `status = \"Enabled\"`, or omit the "+
				"`versioning` block.")
	case planV == nil && stateV != nil:
		resp.Diagnostics.AddAttributeWarning(p, "Removing `versioning` does not disable it",
			fmt.Sprintf("Versioning cannot be disabled, only suspended. The bucket keeps its versioning (%s); "+
				"this resource simply stops managing it. To stop creating versions, set `status = \"Suspended\"` "+
				"instead.", stateV.Status.ValueString()))
	case planV != nil && stateV != nil:
		warnShorterRetention(resp, p, planV.NoncurrentVersionExpirationDays, stateV.NoncurrentVersionExpirationDays)
	case planV != nil && !creating:
		// Block added to an existing bucket, or bucket imported: the state knows
		// nothing of the versioning in place, so read it before the first write.
		r.warnOnTakeOver(ctx, req, resp, p, planV)
	}
}

// warnShorterRetention warns when the planned retention is shorter than the one in place.
func warnShorterRetention(resp *resource.ModifyPlanResponse, p path.Path, planned, current types.Int64) {
	if planned.IsNull() || planned.IsUnknown() || current.IsNull() || current.IsUnknown() || planned.ValueInt64() >= current.ValueInt64() {
		return
	}
	resp.Diagnostics.AddAttributeWarning(p.AtName("noncurrent_version_expiration_days"),
		"Shorter retention deletes previous versions sooner",
		fmt.Sprintf("Retention goes from %d to %d days: previous versions older than %d days will be deleted.",
			current.ValueInt64(), planned.ValueInt64(), planned.ValueInt64()))
}

// warnOnTakeOver reads the versioning of an existing bucket the state does not
// manage yet. Versioning set outside the platform usually has no expiration: its
// previous versions are kept forever, and the first write sets a retention that
// deletes the older ones. The platform refuses a shorter retention only when one
// of the client's own lifecycle rules sets one.
func (r *objectBucketResource) warnOnTakeOver(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse, p path.Path, planV *versioningModel) {
	if r.client == nil {
		return // provider not configured (validate-only run)
	}
	var id types.String
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("id"), &id)...)
	if resp.Diagnostics.HasError() || id.IsNull() || id.IsUnknown() {
		return
	}
	cur, err := r.client.GetBucketVersioning(ctx, id.ValueString())
	if err != nil {
		resp.Diagnostics.AddAttributeWarning(p, "Could not read the current versioning",
			fmt.Sprintf("Bucket %s: %s. If versioning was set outside the platform, the apply sets a retention "+
				"and deletes previous versions older than it.", id.ValueString(), err.Error()))
		return
	}
	if cur.SyncStatus == "unmanaged" {
		set := int64(versioningDefaultDays)
		if d := planV.NoncurrentVersionExpirationDays; !d.IsNull() && !d.IsUnknown() {
			set = d.ValueInt64()
		}
		resp.Diagnostics.AddAttributeWarning(p, "Taking over versioning set outside the platform deletes older versions",
			fmt.Sprintf("Bucket %s has versioning set outside the platform, whose previous versions may be kept "+
				"forever. The apply sets a retention of %d days: previous versions older than %d days will be "+
				"deleted. Set `noncurrent_version_expiration_days` to keep them longer.", id.ValueString(), set, set))
		return
	}
	if cur.NoncurrentVersionExpirationDays != nil {
		warnShorterRetention(resp, p, planV.NoncurrentVersionExpirationDays, types.Int64Value(*cur.NoncurrentVersionExpirationDays))
	}
}
