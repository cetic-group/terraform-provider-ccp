package provider

import (
	"encoding/json"
	"fmt"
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
	// perdue : le PUT est enregistré, mais la réponse se perd (502).
	perdue bool
	// avantRefus : appelé à chaque PUT refusé pour retrait en cours.
	avantRefus func()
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
			if f.avantRefus != nil {
				f.avantRefus()
			}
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
			"key_prefix": "ccp_mon_x", "created_at": fmt.Sprintf("2026-12-11T10:00:%02dZ", len(f.puts)%60),
			"in_cluster_endpoint_grpc": "ccp-monitor-gateway.ccp-monitor.svc:4317",
			"in_cluster_endpoint_http": "http://ccp-monitor-gateway.ccp-monitor.svc:4318"}
		if f.perdue {
			reply(502, map[string]any{"detail": "Bad Gateway"})
			return
		}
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
	for k, v := range map[string]string{"error_message": "pods pas prêts",
		"in_cluster_endpoint_grpc": "ccp-monitor-gateway.ccp-monitor.svc:4317",
		"in_cluster_endpoint_http": "http://ccp-monitor-gateway.ccp-monitor.svc:4318"} {
		if !vpcAttr(state, k).Equal(k8sStr(v)) {
			t.Errorf("%s : %q attendu, reçu %v", k, v, vpcAttr(state, k))
		}
	}

	// Seule la casse change : pas de remplacement.
	if _, r := h.plan(state, k8sCfg(h, k8sCluster, strings.ToUpper(k8sWS), "traces", "metrics")); len(r.RequiresReplace) != 0 {
		t.Errorf("casse : remplacement planifié %v", r.RequiresReplace)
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
	if id := vpcAttr(h.dec(ir.ImportedResources[0].State), "id"); !id.Equal(k8sStr(k8sCluster)) {
		t.Errorf("import : id non normalisé : %v", id)
	}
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
	for _, c := range []struct {
		msg string
		cfg tftypes.Value
	}{
		{"must be a UUID", k8sCfg(h, "demo", k8sWS, "metrics")},
		{"must be a UUID", k8sCfg(h, k8sCluster, "demo", "metrics")},
		{"at least 1", k8sCfg(h, k8sCluster, k8sWS)},
		{"one of", k8sCfg(h, k8sCluster, k8sWS, "profiles")},
	} {
		msg, cfg := c.msg, c.cfg
		v, err := h.srv.ValidateResourceConfig(h.ctx, &tfprotov6.ValidateResourceConfigRequest{TypeName: k8sType, Config: h.enc(cfg)})
		if err != nil {
			t.Fatal(err)
		}
		if !diagContains(v.Diagnostics, msg) {
			t.Errorf("%q attendu, reçu %v", msg, v.Diagnostics)
		}
	}
}

// Deux ressources du même cluster, créées en parallèle : une seule passe.
func TestMonitorK8sCollectorDeuxRessources(t *testing.T) {
	for range 10 {
		api, h, null := newK8sTest(t)
		cfgs := []tftypes.Value{k8sCfg(h, k8sCluster, k8sWS, "metrics"), k8sCfg(h, strings.ToUpper(k8sCluster), k8sWS2, "metrics")}
		refus := make([]bool, len(cfgs))
		var wg sync.WaitGroup
		for i, cfg := range cfgs {
			planned, _ := h.plan(null, cfg)
			wg.Add(1)
			go func() {
				defer wg.Done()
				refus[i] = diagContains(h.applyResp(null, planned, cfg).Diagnostics, "already connected")
			}()
		}
		wg.Wait()
		if refus[0] == refus[1] || len(api.puts) != 1 {
			t.Fatalf("une création et un refus attendus : %v (%d PUT)", refus, len(api.puts))
		}
	}
}

// Connecté ailleurs pendant l'attente du retrait : jamais repris.
func TestMonitorK8sCollectorRepriseAilleurs(t *testing.T) {
	api, h, null := newK8sTest(t)
	cfg := k8sCfg(h, k8sCluster, k8sWS, "metrics")
	planned, _ := h.plan(null, cfg)
	state := h.apply(null, planned, cfg)
	modif := k8sCfg(h, k8sCluster, k8sWS, "logs")
	planModif, _ := h.plan(state, modif)
	api.avantRefus = func() { api.module["workspace_id"], api.module["status"] = k8sWS2, "active" }
	for nom, essai := range map[string]func() *tfprotov6.ApplyResourceChangeResponse{
		"création":     func() *tfprotov6.ApplyResourceChangeResponse { return h.applyResp(null, planned, cfg) },
		"modification": func() *tfprotov6.ApplyResourceChangeResponse { return h.applyResp(state, planModif, modif) },
	} {
		api.set("status", "removing")
		api.retraits = 1
		if r := essai(); !diagContains(r.Diagnostics, "already connected") || api.module["workspace_id"] != k8sWS2 {
			t.Errorf("%s : refus attendu, reçu %v", nom, r.Diagnostics)
		}
	}
}

// Réponse du PUT perdue : la connexion faite entre dans l'état ; sinon
// l'erreur sort.
func TestMonitorK8sCollectorReponsePerdue(t *testing.T) {
	api, h, null := newK8sTest(t)
	api.perdue = true
	cfg := k8sCfg(h, k8sCluster, k8sWS, "traces", "metrics")
	planned, _ := h.plan(null, cfg)
	state := h.apply(null, planned, cfg)
	h.assertNoDiff("réponse perdue", state, cfg)

	for _, champ := range []map[string]any{{"workspace_id": k8sWS2}, {"signals": []string{"metrics", "logs"}}, {"signals": []string{"metrics", "logs", "traces"}}, {"status": "removing"}} {
		api2, h, null := newK8sTest(t)
		n := 0
		api2.refus = func(m string) (int, any) {
			if m != http.MethodPut {
				return 0, nil
			}
			n++
			api2.module = map[string]any{"cluster_id": k8sCluster, "workspace_id": k8sWS, "signals": []string{"metrics", "traces"},
				"status": "installing", "created_at": "x"}
			for k, v := range champ {
				api2.module[k] = v
			}
			return 502, "Bad Gateway"
		}
		planned, _ := h.plan(null, cfg)
		if r := h.applyResp(null, planned, cfg); !diagContains(r.Diagnostics, "Bad Gateway") || n != 1 {
			t.Errorf("%v : erreur attendue, reçu %v", champ, r.Diagnostics)
		}
	}
}

// Une erreur de lecture ou de suppression ne vide jamais l'état.
func TestMonitorK8sCollectorErreursGardentLEtat(t *testing.T) {
	api, h, null := newK8sTest(t)
	cfg := k8sCfg(h, k8sCluster, k8sWS, "metrics")
	planned, _ := h.plan(null, cfg)
	state := h.apply(null, planned, cfg)
	for _, code := range []int{403, 500} {
		api.refus = func(string) (int, any) { return code, "refusé" }
		r, err := h.srv.ReadResource(h.ctx, &tfprotov6.ReadResourceRequest{TypeName: k8sType, CurrentState: h.enc(state)})
		if err != nil {
			t.Fatal(err)
		}
		if !diagContains(r.Diagnostics, "refusé") || h.dec(r.NewState).IsNull() {
			t.Errorf("lecture en %d : erreur et état gardé attendus, reçu %v", code, r.Diagnostics)
		}
		d := h.applyResp(state, null, null)
		if !diagContains(d.Diagnostics, "refusé") || h.dec(d.NewState).IsNull() {
			t.Errorf("suppression en %d : erreur et état gardé attendus, reçu %v", code, d.Diagnostics)
		}
	}
}
