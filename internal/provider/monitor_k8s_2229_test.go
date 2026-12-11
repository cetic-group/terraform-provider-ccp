package provider

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cetic-group/terraform-provider-ccp/internal/resources/monitork8scollector"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// cetic-cloud-platform#2229 — `ccp_monitor_k8s_collector` à travers le vrai
// serveur du provider, contre une API simulée qui suit
// app/api/v1/monitor_ccks.py.

const (
	k8sType    = "ccp_monitor_k8s_collector"
	k8sCluster = "dddddddd-0000-0000-0000-000000000001"
	k8sWS      = "aaaaaaaa-0000-0000-0000-000000000001"
	k8sWS2     = "aaaaaaaa-0000-0000-0000-000000000002"
)

type fakeK8sAPI struct {
	mu     sync.Mutex
	module map[string]any // nil : cluster non connecté
	puts   []map[string]any
	dels   int
	// retraits : nombre de PUT refusés, retrait en cours.
	retraits int
	refus    func(method string) (int, any)
}

func (f *fakeK8sAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	reply := func(code int, body any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(body)
	}
	if !strings.EqualFold(r.URL.Path, "/v1/monitor/ccks-clusters/"+k8sCluster) {
		reply(404, map[string]any{"detail": "Cluster introuvable."})
		return
	}
	if f.refus != nil {
		if code, body := f.refus(r.Method); code != 0 {
			reply(code, map[string]any{"detail": body})
			return
		}
	}
	if r.Method != http.MethodPut && f.module == nil {
		reply(404, map[string]any{"detail": map[string]any{
			"code": "monitor_ccks_non_connecte", "message": "Ce cluster n'est connecté à aucun espace."}})
		return
	}
	switch r.Method {
	case http.MethodGet:
		reply(200, f.module)
	case http.MethodDelete:
		f.dels++
		f.module["status"] = "removing"
		reply(202, map[string]any{"status": "removing"})
	case http.MethodPut:
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		f.puts = append(f.puts, req)
		if f.retraits > 0 {
			f.retraits--
			reply(409, map[string]any{"detail": map[string]any{"code": "monitor_ccks_retrait_en_cours",
				"message": "Le module est en cours de retrait de ce cluster."}})
			return
		}
		// Rendus dans l'ordre de la plateforme, pas celui de la requête.
		vus := map[string]bool{}
		for _, s := range req["signals"].([]any) {
			vus[s.(string)] = true
		}
		signals := []string{}
		for _, s := range []string{"metrics", "logs", "traces"} {
			if vus[s] {
				signals = append(signals, s)
			}
		}
		f.module = map[string]any{"cluster_id": k8sCluster, "cluster_name": "demo",
			"workspace_id": strings.ToLower(req["workspace_id"].(string)), "workspace_name": "obs",
			"signals": signals, "status": "installing", "error_code": nil, "error_message": nil,
			"key_prefix": "ccp_mon_x", "created_at": "2026-12-11T10:00:00Z",
			"in_cluster_endpoint_grpc": "ccp-monitor-gateway.ccp-monitor.svc:4317",
			"in_cluster_endpoint_http": "http://ccp-monitor-gateway.ccp-monitor.svc:4318"}
		reply(200, f.module)
	}
}

func (f *fakeK8sAPI) set(k string, v any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.module[k] = v
}

func newK8sTest(t *testing.T) (*fakeK8sAPI, *monHarness, tftypes.Value) {
	t.Helper()
	i, d := monitork8scollector.RetryInterval, monitork8scollector.RetryTimeout
	monitork8scollector.RetryInterval, monitork8scollector.RetryTimeout = time.Millisecond, 5*time.Second
	t.Cleanup(func() { monitork8scollector.RetryInterval, monitork8scollector.RetryTimeout = i, d })
	api := &fakeK8sAPI{}
	ts := httptest.NewServer(api)
	t.Cleanup(ts.Close)
	h := newMonHarness(t, ts.URL, k8sType, "id", "status", "error_code", "error_message",
		"in_cluster_endpoint_grpc", "in_cluster_endpoint_http", "created_at")
	return api, h, tftypes.NewValue(h.typ, nil)
}

func k8sCfg(h *monHarness, cluster, ws string, signals ...string) tftypes.Value {
	vals := []tftypes.Value{}
	for _, s := range signals {
		vals = append(vals, tftypes.NewValue(tftypes.String, s))
	}
	return h.cfg(map[string]any{"cluster_id": cluster, "workspace_id": ws, "signals": vals})
}

func k8sStr(s string) tftypes.Value { return tftypes.NewValue(tftypes.String, s) }

func TestMonitorK8sCollectorCycle(t *testing.T) {
	api, h, null := newK8sTest(t)
	// UUID en majuscules, signaux dans un autre ordre que la plateforme.
	cfg := k8sCfg(h, strings.ToUpper(k8sCluster), strings.ToUpper(k8sWS), "traces", "metrics")
	planned, _ := h.plan(null, cfg)
	state := h.apply(null, planned, cfg)
	if !vpcAttr(state, "status").Equal(k8sStr("installing")) || !vpcAttr(state, "id").Equal(k8sStr(k8sCluster)) {
		t.Errorf("état après création : %v", state)
	}
	state = h.assertNoDiff("création", state, cfg)

	// La plateforme avance, puis échoue : lu au refresh, sans diff.
	api.set("status", "error")
	api.set("error_code", "not_ready")
	api.set("error_message", "pods pas prêts")
	state = h.assertNoDiff("erreur", state, cfg)
	if !vpcAttr(state, "error_code").Equal(k8sStr("not_ready")) {
		t.Errorf("error_code : %v", vpcAttr(state, "error_code"))
	}

	// Signaux puis espace : en place.
	for _, c := range []struct {
		ws      string
		signals []string
	}{{k8sWS, []string{"logs"}}, {k8sWS2, []string{"logs"}}} {
		cfg = k8sCfg(h, strings.ToUpper(k8sCluster), c.ws, c.signals...)
		planned, r := h.plan(state, cfg)
		if len(r.RequiresReplace) != 0 {
			t.Fatalf("modification en place attendue : %v", r.RequiresReplace)
		}
		state = h.apply(state, planned, cfg)
		want := map[string]any{"workspace_id": c.ws, "signals": []any{"logs"}}
		if got := api.puts[len(api.puts)-1]; !reflect.DeepEqual(got, want) {
			t.Errorf("PUT : %v attendu, reçu %v", want, got)
		}
		state = h.assertNoDiff("modification", state, cfg)
	}

	// Un autre cluster remplace.
	if _, r := h.plan(state, k8sCfg(h, "dddddddd-0000-0000-0000-000000000002", k8sWS2, "logs")); len(r.RequiresReplace) == 0 {
		t.Error("autre cluster : remplacement attendu")
	}

	h.fail("destroy", h.applyResp(state, null, null).Diagnostics)
	if api.dels != 1 {
		t.Errorf("DELETE attendu, reçu %d", api.dels)
	}
	// Retrait en cours : le cluster n'est plus connecté.
	if !h.read(state).IsNull() {
		t.Error("retrait en cours : état nul attendu")
	}
	api.mu.Lock()
	api.module = nil
	api.mu.Unlock()
	h.fail("destroy (404)", h.applyResp(state, null, null).Diagnostics)
	if !h.read(state).IsNull() {
		t.Error("déconnecté : état nul attendu")
	}
}

// Dérive : espace et signaux changés dans la console.
func TestMonitorK8sCollectorDerive(t *testing.T) {
	api, h, null := newK8sTest(t)
	cfg := k8sCfg(h, k8sCluster, k8sWS, "metrics")
	planned, _ := h.plan(null, cfg)
	state := h.apply(null, planned, cfg)
	api.set("workspace_id", k8sWS2)
	api.set("signals", []string{"metrics", "logs"})
	got := h.read(state)
	var sig []tftypes.Value
	_ = vpcAttr(got, "signals").As(&sig)
	if !vpcAttr(got, "workspace_id").Equal(k8sStr(k8sWS2)) || len(sig) != 2 {
		t.Errorf("dérive non vue : %v", got)
	}
	planned, _ = h.plan(got, cfg)
	h.assertNoDiff("retour", h.apply(got, planned, cfg), cfg)
}

// Un cluster déjà connecté n'est jamais déplacé en silence.
func TestMonitorK8sCollectorDejaConnecte(t *testing.T) {
	api, h, null := newK8sTest(t)
	cfg := k8sCfg(h, k8sCluster, k8sWS, "metrics")
	planned, _ := h.plan(null, cfg)
	h.apply(null, planned, cfg)
	autre := k8sCfg(h, k8sCluster, k8sWS2, "metrics")
	planned, _ = h.plan(null, autre)
	r := h.applyResp(null, planned, autre)
	if !diagContains(r.Diagnostics, "terraform import") || len(api.puts) != 1 {
		t.Errorf("refus sans PUT attendu, reçu %v (%d PUT)", r.Diagnostics, len(api.puts))
	}
}

// Reconnecter pendant le retrait attend sa fin.
func TestMonitorK8sCollectorRetraitEnCours(t *testing.T) {
	api, h, null := newK8sTest(t)
	cfg := k8sCfg(h, k8sCluster, k8sWS, "metrics")
	planned, _ := h.plan(null, cfg)
	h.apply(null, planned, cfg)
	api.set("status", "removing")
	api.retraits = 2
	h.apply(null, planned, cfg)
	if len(api.puts) != 4 {
		t.Errorf("3 nouveaux essais attendus, reçu %d PUT en tout", len(api.puts))
	}

	// Au-delà du délai, l'erreur de la plateforme sort.
	monitork8scollector.RetryTimeout = 0
	api.set("status", "removing")
	api.retraits = 1 << 20
	if r := h.applyResp(null, planned, cfg); !diagContains(r.Diagnostics, "en cours de retrait") {
		t.Errorf("délai dépassé : %v", r.Diagnostics)
	}
}

// Les autres refus sortent aussitôt, avec le message de la plateforme.
func TestMonitorK8sCollectorRefus(t *testing.T) {
	for _, c := range []struct {
		method string
		code   int
		detail any
		msg    string
	}{
		{http.MethodPut, 409, map[string]any{"code": "monitor_espace_inactif", "message": "espace actif"}, "espace actif"},
		{http.MethodPut, 422, map[string]any{"code": "monitor_ccks_autre_region", "message": "autre région"}, "autre région"},
		{http.MethodGet, 403, "Interdit", "Interdit"},
	} {
		api, h, null := newK8sTest(t)
		n := 0
		api.refus = func(m string) (int, any) {
			if m != c.method {
				return 0, nil
			}
			n++
			return c.code, c.detail
		}
		cfg := k8sCfg(h, k8sCluster, k8sWS, "metrics")
		planned, _ := h.plan(null, cfg)
		r := h.applyResp(null, planned, cfg)
		if !diagContains(r.Diagnostics, c.msg) || !h.dec(r.NewState).IsNull() || n != 1 {
			t.Errorf("%d : %q attendu en un essai, reçu %v (%d essais)", c.code, c.msg, r.Diagnostics, n)
		}
	}
}

func TestMonitorK8sCollectorImport(t *testing.T) {
	api, h, null := newK8sTest(t)
	cfg := k8sCfg(h, k8sCluster, k8sWS, "metrics", "logs")
	planned, _ := h.plan(null, cfg)
	h.apply(null, planned, cfg)
	ir, err := h.srv.ImportResourceState(h.ctx, &tfprotov6.ImportResourceStateRequest{TypeName: k8sType, ID: strings.ToUpper(k8sCluster)})
	if err != nil {
		t.Fatal(err)
	}
	h.fail("import", ir.Diagnostics)
	imported := h.read(h.dec(ir.ImportedResources[0].State))
	if imported.IsNull() {
		t.Fatal("import : cluster introuvable")
	}
	h.assertNoDiff("import", imported, cfg)
	if len(api.puts) != 1 {
		t.Errorf("l'import n'écrit rien : %d PUT", len(api.puts))
	}
	bad, _ := h.srv.ImportResourceState(h.ctx, &tfprotov6.ImportResourceStateRequest{TypeName: k8sType, ID: "demo"})
	if len(bad.Diagnostics) == 0 {
		t.Error("import d'un nom : erreur attendue")
	}
}

func TestMonitorK8sCollectorValidation(t *testing.T) {
	_, h, _ := newK8sTest(t)
	for msg, cfg := range map[string]tftypes.Value{
		"must be a UUID": k8sCfg(h, "demo", k8sWS, "metrics"),
		"at least 1":     k8sCfg(h, k8sCluster, k8sWS),
		"one of":         k8sCfg(h, k8sCluster, k8sWS, "profiles"),
	} {
		v, err := h.srv.ValidateResourceConfig(h.ctx, &tfprotov6.ValidateResourceConfigRequest{TypeName: k8sType, Config: h.enc(cfg)})
		if err != nil {
			t.Fatal(err)
		}
		if !diagContains(v.Diagnostics, msg) {
			t.Errorf("%q attendu, reçu %v", msg, v.Diagnostics)
		}
	}
}
