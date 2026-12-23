package provider

import (
	"net/http"
	"net/http/httptest"
	"testing"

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
