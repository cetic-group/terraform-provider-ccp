package objectbucket

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	rschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/cetic-group/terraform-provider-ccp/internal/client/testutil"
)

// Chiffrement à clé fournie par le client (cetic-cloud-platform#1995) : mode
// choisi à la création, non modifiable.

func encryptionAttr(t *testing.T) rschema.StringAttribute {
	t.Helper()
	var sc resource.SchemaResponse
	(&objectBucketResource{}).Schema(context.Background(), resource.SchemaRequest{}, &sc)
	a, ok := sc.Schema.Attributes["encryption_mode"].(rschema.StringAttribute)
	if !ok {
		t.Fatal("encryption_mode must be a string attribute")
	}
	return a
}

func TestSchema_EncryptionMode(t *testing.T) {
	a := encryptionAttr(t)
	if !a.Optional || !a.Computed || a.Default != nil {
		t.Fatal("encryption_mode must be optional and computed, without a default: omitting it keeps the existing mode")
	}
	if len(a.Validators) == 0 || len(a.PlanModifiers) == 0 {
		t.Fatal("encryption_mode needs a format validator and RequiresReplace")
	}
}

func TestEncryptionMode_FormatValidation(t *testing.T) {
	a := encryptionAttr(t)
	check := func(v string) bool {
		req := validator.StringRequest{Path: path.Root("encryption_mode"), ConfigValue: types.StringValue(v)}
		resp := &validator.StringResponse{}
		for _, val := range a.Validators {
			val.ValidateString(context.Background(), req, resp)
		}
		return !resp.Diagnostics.HasError()
	}
	for _, ok := range []string{"none", "sse_c", "future_mode2"} {
		if !check(ok) {
			t.Errorf("%q must be accepted", ok)
		}
	}
	for _, bad := range []string{"SSE-C", "", "1x", "sse c", "Sse_c"} {
		if check(bad) {
			t.Errorf("%q must be rejected", bad)
		}
	}
}

func replaceVerdict(t *testing.T, state, plan types.String) bool {
	t.Helper()
	a := encryptionAttr(t)
	req := planmodifier.StringRequest{
		Path: path.Root("encryption_mode"), PlanValue: plan, StateValue: state, ConfigValue: plan,
	}
	req.State.Raw = nonNullRaw(t)
	req.Plan.Raw = nonNullRaw(t)
	resp := &planmodifier.StringResponse{PlanValue: plan}
	for _, m := range a.PlanModifiers {
		m.PlanModifyString(context.Background(), req, resp)
	}
	return resp.RequiresReplace
}

// omittedPlan runs the real plan modifiers for an attribute left out of the
// configuration: the framework presents an unknown plan value and a null config.
func omittedPlan(t *testing.T, state types.String) (types.String, bool) {
	t.Helper()
	a := encryptionAttr(t)
	req := planmodifier.StringRequest{
		Path: path.Root("encryption_mode"), PlanValue: types.StringUnknown(), StateValue: state,
		ConfigValue: types.StringNull(),
	}
	req.State.Raw = nonNullRaw(t)
	req.Plan.Raw = nonNullRaw(t)
	resp := &planmodifier.StringResponse{PlanValue: types.StringUnknown()}
	for _, m := range a.PlanModifiers {
		req.PlanValue = resp.PlanValue
		m.PlanModifyString(context.Background(), req, resp)
	}
	return resp.PlanValue, resp.RequiresReplace
}

func TestEncryptionMode_OmittedKeepsExistingMode(t *testing.T) {
	plan, replace := omittedPlan(t, types.StringValue("sse_c"))
	if replace || plan.ValueString() != "sse_c" {
		t.Fatalf("omitted on an sse_c bucket: plan=%v replace=%v, want sse_c without replacement", plan, replace)
	}
	plan, replace = omittedPlan(t, types.StringValue("none"))
	if replace || plan.ValueString() != "none" {
		t.Fatalf("omitted on a none bucket: plan=%v replace=%v", plan, replace)
	}
	if _, replace = omittedPlan(t, types.StringNull()); replace {
		t.Fatal("omitted on a state without the attribute must not replace")
	}
}

func TestEncryptionMode_ReplacementMatrix(t *testing.T) {
	s := types.StringValue
	for _, tc := range []struct {
		name        string
		state, plan types.String
		replace     bool
	}{
		{"none to sse_c", s("none"), s("sse_c"), true},
		{"sse_c to none", s("sse_c"), s("none"), true},
		{"same value", s("none"), s("none"), false},
		// ⚠️ State written before the attribute existed, no refresh: never replace.
		{"null prior, plan none", types.StringNull(), s("none"), false},
		{"null prior, plan sse_c", types.StringNull(), s("sse_c"), false},
		{"unknown plan", s("none"), types.StringUnknown(), false},
		{"unknown prior", types.StringUnknown(), s("none"), false},
	} {
		if got := replaceVerdict(t, tc.state, tc.plan); got != tc.replace {
			t.Errorf("%s: RequiresReplace = %v, want %v", tc.name, got, tc.replace)
		}
	}
}

// Realistic prior state: every other attribute set, encryption_mode null.
func TestEncryptionMode_ExistingStateWithoutAttributePlansNoReplace(t *testing.T) {
	ctx := context.Background()
	var sc resource.SchemaResponse
	(&objectBucketResource{}).Schema(ctx, resource.SchemaRequest{}, &sc)
	st := tfsdk.State{Schema: sc.Schema}
	prior := model(false, nullRules())
	prior.EncryptionMode = types.StringNull()
	if d := st.Set(ctx, &prior); d.HasError() {
		t.Fatal(d)
	}
	var stateVal types.String
	st.GetAttribute(ctx, path.Root("encryption_mode"), &stateVal)
	if !stateVal.IsNull() {
		t.Fatalf("setup: prior state must carry a null mode, got %v", stateVal)
	}
	a := encryptionAttr(t)
	req := planmodifier.StringRequest{
		Path: path.Root("encryption_mode"), PlanValue: types.StringValue("none"), StateValue: stateVal,
		ConfigValue: types.StringNull(),
	}
	req.State.Raw = st.Raw
	req.Plan.Raw = st.Raw
	resp := &planmodifier.StringResponse{PlanValue: req.PlanValue}
	for _, m := range a.PlanModifiers {
		m.PlanModifyString(ctx, req, resp)
	}
	if resp.RequiresReplace {
		t.Fatal("an existing bucket must not be replaced when the attribute first appears")
	}
}

func TestCreate_EncryptionModeOmittedSendsNothingAndEndsNone(t *testing.T) {
	var posted map[string]any
	routes := createRoutes()
	routes[0] = testutil.Route{Method: "POST", Path: "/v1/buckets", Status: 201,
		BodyFn: func(t *testing.T, body []byte) (int, any) {
			if err := json.Unmarshal(body, &posted); err != nil {
				t.Fatal(err)
			}
			return 201, bucketBody(false) // the API reports no mode or "none"
		}}
	srv := testutil.NewTestServer(t, routes)
	defer srv.Close()
	plan := model(false, nullRules())
	plan.ID, plan.CorsRevision = types.StringUnknown(), types.StringUnknown()
	plan.EncryptionMode = types.StringUnknown() // omitted on create
	resp := runCreate(t, srv, plan)
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	if _, has := posted["encryption_mode"]; has {
		t.Fatalf("encryption_mode must not be sent when omitted: %v", posted)
	}
	var got types.String
	resp.State.GetAttribute(context.Background(), path.Root("encryption_mode"), &got)
	if got.ValueString() != "none" {
		t.Fatalf("state = %v, want none", got)
	}
}

func TestCreate_EncryptionModeSentOnlyWhenNotNone(t *testing.T) {
	for _, tc := range []struct {
		mode string
		sent bool
	}{{"none", false}, {"sse_c", true}} {
		var posted map[string]any
		routes := createRoutes()
		routes[0] = testutil.Route{Method: "POST", Path: "/v1/buckets", Status: 201,
			BodyFn: func(t *testing.T, body []byte) (int, any) {
				if err := json.Unmarshal(body, &posted); err != nil {
					t.Fatal(err)
				}
				b := bucketBody(false)
				b["encryption_mode"] = tc.mode
				return 201, b
			}}
		fresh := bucketBody(false)
		fresh["encryption_mode"] = tc.mode
		routes[1].Body, routes[2].Body = fresh, fresh
		srv := testutil.NewTestServer(t, routes)
		plan := model(false, nullRules())
		plan.ID, plan.CorsRevision = types.StringUnknown(), types.StringUnknown()
		plan.EncryptionMode = types.StringValue(tc.mode)
		resp := runCreate(t, srv, plan)
		srv.Close()
		if resp.Diagnostics.HasError() {
			t.Fatal(resp.Diagnostics)
		}
		_, has := posted["encryption_mode"]
		if has != tc.sent {
			t.Fatalf("mode %q: encryption_mode in payload = %v, want %v (%v)", tc.mode, has, tc.sent, posted)
		}
		var got types.String
		resp.State.GetAttribute(context.Background(), path.Root("encryption_mode"), &got)
		if got.ValueString() != tc.mode {
			t.Fatalf("state = %q, want %q", got.ValueString(), tc.mode)
		}
	}
}

// Un serveur plus ancien ne renvoie pas le champ, et un état antérieur au
// champ le porte nul : la lecture doit donner « none », sans dérive.
func TestRead_AbsentEncryptionModeReadsAsNone(t *testing.T) {
	srv := testutil.NewTestServer(t, bucketRoutes())
	defer srv.Close()
	state := model(false, nullRules()) // EncryptionMode null, as in a pre-feature state
	resp := runRead(t, srv, state)
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	var got types.String
	resp.State.GetAttribute(context.Background(), path.Root("encryption_mode"), &got)
	if got.ValueString() != "none" {
		t.Fatalf("absent field must read as none, got %v", got)
	}
}

func TestRead_EncryptionModeFollowsThePlatform(t *testing.T) {
	b := bucketBody(false)
	b["encryption_mode"] = "sse_c"
	srv := testutil.NewTestServer(t, testutil.Routes{
		{Method: "GET", Path: "/v1/buckets/" + bucketID, Status: 200, Body: b},
		credsRoute(),
	})
	defer srv.Close()
	resp := runRead(t, srv, model(false, nullRules()))
	var got types.String
	resp.State.GetAttribute(context.Background(), path.Root("encryption_mode"), &got)
	if got.ValueString() != "sse_c" {
		t.Fatalf("got %v", got)
	}
}

func nonNullRaw(t *testing.T) tftypes.Value {
	t.Helper()
	return tftypes.NewValue(tftypes.String, "x")
}

func validateCfg(t *testing.T, public types.Bool, mode types.String) resource.ValidateConfigResponse {
	t.Helper()
	ctx := context.Background()
	r := &objectBucketResource{}
	var sc resource.SchemaResponse
	r.Schema(ctx, resource.SchemaRequest{}, &sc)
	cfg := model(false, nullRules())
	cfg.IsPublic = public
	cfg.EncryptionMode = mode
	st := tfsdk.State{Schema: sc.Schema}
	if d := st.Set(ctx, &cfg); d.HasError() {
		t.Fatal(d)
	}
	var resp resource.ValidateConfigResponse
	r.ValidateConfig(ctx, resource.ValidateConfigRequest{Config: tfsdk.Config{Raw: st.Raw, Schema: sc.Schema}}, &resp)
	return resp
}

func TestValidateConfig_SseCPublicRefused(t *testing.T) {
	for _, tc := range []struct {
		name    string
		public  types.Bool
		mode    types.String
		refused bool
	}{
		{"sse_c + public", types.BoolValue(true), types.StringValue("sse_c"), true},
		{"none + public", types.BoolValue(true), types.StringValue("none"), false},
		{"sse_c + private", types.BoolValue(false), types.StringValue("sse_c"), false},
		{"mode unknown", types.BoolValue(true), types.StringUnknown(), false},
		{"is_public unknown", types.BoolUnknown(), types.StringValue("sse_c"), false},
	} {
		resp := validateCfg(t, tc.public, tc.mode)
		if got := resp.Diagnostics.HasError(); got != tc.refused {
			t.Fatalf("%s: erreur = %v, attendu %v (%v)", tc.name, got, tc.refused, resp.Diagnostics)
		}
	}
}

func TestCreate_EncryptionModeNotAppliedFailsButWritesState(t *testing.T) {
	for _, reported := range []string{"none", ""} {
		routes := createRoutes() // la plateforme ignore la demande : mode « none »
		if reported == "" {
			b := bucketBody(false)
			delete(b, "encryption_mode")
			routes[0].Body, routes[1].Body, routes[2].Body = b, b, b
		}
		srv := testutil.NewTestServer(t, routes)
		plan := model(false, nullRules())
		plan.ID, plan.CorsRevision = types.StringUnknown(), types.StringUnknown()
		plan.EncryptionMode = types.StringValue("sse_c")
		resp := runCreate(t, srv, plan)
		srv.Close()
		if !resp.Diagnostics.HasError() {
			t.Fatalf("reported %q: la création doit échouer", reported)
		}
		var id types.String
		resp.State.GetAttribute(context.Background(), path.Root("id"), &id)
		if id.IsNull() || id.ValueString() == "" {
			t.Fatalf("reported %q: l'état doit être écrit (ressource tainted), id = %v", reported, id)
		}
	}
}
