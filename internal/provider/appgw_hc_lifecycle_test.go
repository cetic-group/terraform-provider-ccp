package provider

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// The platform answers hc_enabled=false for a bucket target group. These tests
// run the real provider server against a simulated API: creation, refresh and
// the next plan of a bucket target must neither fail nor propose a change.

const tgListPath = "/v1/app-gateways/gw/target-groups"

func tgAPIBody(kind string, hc any) map[string]any {
	body := map[string]any{
		"id": "tg-1", "appgw_id": "gw", "name": "assets", "algorithm": "roundrobin",
		"hc_protocol": "http", "hc_method": "GET", "hc_path": "/", "hc_expect_status": 200,
		"hc_interval_sec": 5, "hc_timeout_sec": 3, "hc_healthy_threshold": 2, "hc_unhealthy_threshold": 3,
		"sticky_enabled": false, "kind": kind, "bucket_prefix": "",
	}
	if kind == "bucket" {
		body["bucket_id"] = tgBucketUUID
		body["origin_status"] = "ok"
	}
	if hc != nil {
		body["hc_enabled"] = hc
	}
	return body
}

func newTGFakeAPI(body map[string]any) *fakeAPI {
	api := newFakeAPI()
	api.objs["/created"] = body
	api.lists[tgListPath] = []map[string]any{body}
	api.writes["POST "+tgListPath] = func(map[string]any) (string, int) { return "/created", http.StatusCreated }
	return api
}

func (h *harness117) tgConfig(set map[string]tftypes.Value) tftypes.Value {
	m := map[string]tftypes.Value{}
	for k, at := range h.typ.AttributeTypes {
		m[k] = tftypes.NewValue(at, nil)
	}
	for k, v := range set {
		m[k] = v
	}
	return tftypes.NewValue(h.typ, m)
}

func TestBucketTargetGroupCreateRefreshPlanWithHCDisabled(t *testing.T) {
	api := newTGFakeAPI(tgAPIBody("bucket", false))
	ts := httptest.NewServer(api)
	defer ts.Close()
	h := newHarness117(t, ts.URL, "ccp_appgw_target_group")
	cfg := h.tgConfig(map[string]tftypes.Value{"appgw_id": tfs("gw"), "name": tfs("assets"),
		"kind": tfs("bucket"), "bucket_id": tfs(tgBucketUUID)})
	null := tftypes.NewValue(h.typ, nil)

	planned := h.plan(null, cfg)
	created := h.apply(null, planned, cfg)
	if diffs := inconsistencies("", planned, created); len(diffs) != 0 {
		t.Fatalf("create: inconsistent result after apply: %v", diffs)
	}
	if !attrsOf(created)["hc_enabled"].Equal(tfb(false)) {
		t.Fatalf("create: hc_enabled must be false for a bucket, got %v", attrsOf(created)["hc_enabled"])
	}
	refreshed := h.read(created)
	if !refreshed.Equal(created) {
		t.Fatalf("refresh changed the state:\n%v\n%v", created, refreshed)
	}
	if next := h.plan(refreshed, cfg); !next.Equal(refreshed) {
		t.Fatalf("plan after refresh must be empty, got %v", next)
	}
}

// A bucket target group created by a provider that predates hc_enabled has
// no value for it in the state: the first refresh records false, then the
// plan is empty.
func TestExistingBucketTargetGroupRefreshPlanWithHCDisabled(t *testing.T) {
	api := newTGFakeAPI(tgAPIBody("bucket", false))
	ts := httptest.NewServer(api)
	defer ts.Close()
	h := newHarness117(t, ts.URL, "ccp_appgw_target_group")
	old := existingBucketState()
	old["hc_enabled"] = tfnull(tftypes.Bool)
	old["bucket_prefix"] = tfs("")
	old["origin_error"] = tfnull(tftypes.String)
	old["sticky_cookie_name"] = tfnull(tftypes.String)
	state := h.tgConfig(old)
	refreshed := h.read(state)
	if !attrsOf(refreshed)["hc_enabled"].Equal(tfb(false)) {
		t.Fatalf("refresh must record hc_enabled=false, got %v", attrsOf(refreshed)["hc_enabled"])
	}
	cfg := h.tgConfig(map[string]tftypes.Value{"appgw_id": tfs("gw"), "name": tfs("assets"),
		"kind": tfs("bucket"), "bucket_id": tfs(tgBucketUUID)})
	if next := h.plan(refreshed, cfg); !next.Equal(refreshed) {
		t.Fatalf("plan after refresh must be empty, got %v", next)
	}
	for _, c := range api.calls {
		if c != "GET "+tgListPath {
			t.Fatalf("refresh and plan must only read, got %v", api.calls)
		}
	}
}

// When the API does not confirm hc_enabled at creation, the group exists on
// the platform: the provider keeps it in the state with its id before
// returning the error, so Terraform marks it tainted and replaces it.
func TestCreateUnconfirmedHealthCheckKeepsTheGroupInState(t *testing.T) {
	api := newTGFakeAPI(tgAPIBody("upstream", true))
	ts := httptest.NewServer(api)
	defer ts.Close()
	h := newHarness117(t, ts.URL, "ccp_appgw_target_group")
	cfg := h.tgConfig(map[string]tftypes.Value{"appgw_id": tfs("gw"), "name": tfs("assets"), "hc_enabled": tfb(false)})
	null := tftypes.NewValue(h.typ, nil)
	planned := h.plan(null, cfg)
	r, err := h.srv.ApplyResourceChange(h.ctx, &tfprotov6.ApplyResourceChangeRequest{TypeName: h.typeName,
		PriorState: h.enc(null), PlannedState: h.enc(planned), Config: h.enc(cfg)})
	if err != nil {
		t.Fatal(err)
	}
	var summaries []string
	for _, d := range r.Diagnostics {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			summaries = append(summaries, d.Summary)
		}
	}
	if len(summaries) != 1 || summaries[0] != "Health check state not confirmed" {
		t.Fatalf("expected the unconfirmed health check error, got %v", summaries)
	}
	got := h.dec(r.NewState)
	if got.IsNull() {
		t.Fatal("the created group must stay in the state")
	}
	a := attrsOf(got)
	if !a["id"].Equal(tfs("tg-1")) || !a["appgw_id"].Equal(tfs("gw")) {
		t.Fatalf("id and appgw_id must be recorded for the replacement: %v", got)
	}
	if !got.IsFullyKnown() {
		t.Fatalf("the state returned with the error must be fully known: %v", got)
	}
}
