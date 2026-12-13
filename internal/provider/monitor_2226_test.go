package provider

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cetic-group/terraform-provider-ccp/internal/resources/monitorworkspace"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// cetic-cloud-platform#2226 — `ccp_monitor_workspace` et
// `ccp_monitor_diagnostic_setting` à travers le vrai serveur du provider
// (plan, apply, refresh, plan, import) contre une API simulée qui suit le code
// de la plateforme (app/api/v1/monitor_workspaces.py) :
//
//   - POST espace → 202 `creating`, puis `provisioning`, puis `active` (ou
//     `error`) au fil des GET ; 503 `monitor_region_unavailable` ;
//   - PATCH : champ absent = inchangé, `null` explicite retire le plafond, la
//     description ou le seuil ; rétention nulle ignorée ;
//   - DELETE espace → 202 `deleting` (lu ensuite comme supprimé), 409 si déjà
//     en cours ;
//   - sources : POST liste → 201, pas de GET unitaire (liste des candidats,
//     `source` posée quand connectée), DELETE → 204 ou 404.

type fakeMonitorAPI struct {
	mu sync.Mutex
	ws map[string]map[string]any
	// progress : statuts rendus par les GET successifs après la création.
	progress []string
	n        int
	posts    []map[string]any
	patches  []map[string]any
	deletes  int
	// sources connectées, par espace ; candidates : ressources de l'org.
	sources    map[string][]map[string]any
	candidates []map[string]any
	srcPosts   []map[string]any
	srcDeletes int
	// refusConnexion : réponse d'erreur forcée au POST des sources.
	refusConnexion *struct {
		code int
		body any
	}
	regionIndispo bool
	// resources : réponse des GET d'une ressource connectable (chemin →
	// code HTTP et statut rendu) ; un chemin absent répond 404.
	resources map[string]resourceReply
}

type resourceReply struct {
	code   int
	status string
}

func newFakeMonitorAPI() *fakeMonitorAPI {
	return &fakeMonitorAPI{
		ws:      map[string]map[string]any{},
		sources: map[string][]map[string]any{},
		candidates: []map[string]any{
			{"type": "vm", "id": "11111111-1111-1111-1111-111111111111", "name": "app"},
			{"type": "database", "id": "22222222-2222-2222-2222-222222222222", "name": "pg-main"},
		},
	}
}

func (f *fakeMonitorAPI) reply(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	if body != nil {
		_ = json.NewEncoder(w).Encode(body)
	}
}

func (f *fakeMonitorAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	raw, _ := io.ReadAll(r.Body)
	const base = "/v1/monitor/workspaces"
	var req map[string]any
	_ = json.Unmarshal(raw, &req)

	if !strings.HasPrefix(r.URL.Path, base) {
		if rr, ok := f.resources[r.URL.Path]; ok && r.Method == http.MethodGet {
			if rr.code != http.StatusOK {
				f.reply(w, rr.code, map[string]any{"detail": "refus simulé"})
				return
			}
			f.reply(w, http.StatusOK, map[string]any{"id": r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:], "status": rr.status})
			return
		}
		f.reply(w, http.StatusNotFound, map[string]any{"detail": "not found"})
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == base {
		f.posts = append(f.posts, req)
		if f.regionIndispo {
			f.reply(w, http.StatusServiceUnavailable, map[string]any{"detail": map[string]any{
				"code": "monitor_region_unavailable", "message": "CCP Monitor n'est pas encore disponible dans la région PAR."}})
			return
		}
		f.n++
		id := fmt.Sprintf("aaaaaaaa-0000-0000-0000-%012d", f.n)
		ws := map[string]any{
			"id": id, "name": strings.TrimSpace(req["name"].(string)), "description": req["description"],
			"region": strings.ToUpper(req["region"].(string)), "status": "creating", "error_message": nil,
			"metrics_retention_days": 30, "logs_retention_days": 30, "traces_retention_days": 30,
			"daily_cap_cents": req["daily_cap_cents"], "daily_cap_alert_pct": 80, "daily_cap_reached_on": nil,
			"daily_cap_reached": false, "created_at": "2026-12-09T10:00:00Z", "updated_at": "2026-12-09T10:00:00Z",
		}
		for _, k := range []string{"metrics_retention_days", "logs_retention_days", "traces_retention_days", "daily_cap_alert_pct"} {
			if v, ok := req[k]; ok {
				ws[k] = v
			}
		}
		f.ws[id] = ws
		f.reply(w, http.StatusAccepted, ws)
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, base+"/")
	parts := strings.Split(rest, "/")
	ws, ok := f.ws[parts[0]]
	if !ok || ws["status"] == "deleted" {
		f.reply(w, http.StatusNotFound, map[string]any{"detail": "Espace introuvable."})
		return
	}
	id := parts[0]
	switch {
	case len(parts) == 1 && r.Method == http.MethodGet:
		if ws["status"] != "active" && ws["status"] != "deleting" && len(f.progress) > 0 {
			ws["status"], f.progress = f.progress[0], f.progress[1:]
			if ws["status"] == "error" {
				ws["error_message"] = "Le tenant Mimir n'a pas pu être créé."
			}
		}
		f.reply(w, http.StatusOK, ws)
	case len(parts) == 1 && r.Method == http.MethodPatch:
		f.patches = append(f.patches, req)
		for k, v := range req {
			if strings.HasSuffix(k, "_retention_days") && v == nil {
				continue
			}
			if k == "name" {
				v = strings.TrimSpace(v.(string))
			}
			ws[k] = v
		}
		ws["updated_at"] = "2026-12-09T11:00:00Z"
		f.reply(w, http.StatusOK, ws)
	case len(parts) == 1 && r.Method == http.MethodDelete:
		f.deletes++
		if ws["status"] == "deleting" {
			f.reply(w, http.StatusConflict, map[string]any{"detail": "La suppression de cet espace est déjà en cours."})
			return
		}
		ws["status"] = "deleting"
		delete(f.sources, id)
		f.reply(w, http.StatusAccepted, map[string]any{"id": id, "status": "deleting"})
	case len(parts) == 2 && parts[1] == "sources" && r.Method == http.MethodGet:
		out := []map[string]any{}
		for _, c := range f.candidates {
			el := map[string]any{"type": c["type"], "id": c["id"], "name": c["name"], "region": "RNN",
				"eligible": true, "reason": nil, "source": nil, "estimated_samples_per_min": 40}
			for _, s := range f.sources[id] {
				if s["resource_id"] == c["id"] {
					el["source"] = s
				}
			}
			out = append(out, el)
		}
		f.reply(w, http.StatusOK, out)
	case len(parts) == 2 && parts[1] == "sources" && r.Method == http.MethodPost:
		f.srcPosts = append(f.srcPosts, req)
		if f.refusConnexion != nil {
			f.reply(w, f.refusConnexion.code, f.refusConnexion.body)
			return
		}
		out := []map[string]any{}
		for _, x := range req["resources"].([]any) {
			ref := x.(map[string]any)
			f.n++
			s := map[string]any{
				"id": fmt.Sprintf("bbbbbbbb-0000-0000-0000-%012d", f.n), "resource_type": ref["type"],
				"resource_id": strings.ToLower(ref["id"].(string)), "status": "activating", "error_message": nil,
				"error_code": nil, "last_collected_at": nil, "created_at": "2026-12-09T10:05:00Z",
				"stale": false, "stale_reason": nil, "logs_enabled": false, "logs": nil,
			}
			f.sources[id] = append(f.sources[id], s)
			out = append(out, s)
		}
		f.reply(w, http.StatusCreated, out)
	case len(parts) == 3 && parts[1] == "sources" && r.Method == http.MethodDelete:
		f.srcDeletes++
		for i, s := range f.sources[id] {
			if s["id"] == parts[2] {
				f.sources[id] = append(f.sources[id][:i], f.sources[id][i+1:]...)
				f.reply(w, http.StatusNoContent, nil)
				return
			}
		}
		f.reply(w, http.StatusNotFound, map[string]any{"detail": map[string]any{
			"code": "monitor_source_introuvable", "message": "Source introuvable."}})
	default:
		f.reply(w, http.StatusNotFound, map[string]any{"detail": "not found"})
	}
}

// monHarness pilote une ressource Monitor par le serveur du provider.
type monHarness struct {
	*vpcHarness
	typeName string
	// computed : attributs Computed (ou Optional+Computed), qui reprennent
	// l'état antérieur quand la configuration les laisse null — comme le
	// ProposedNewState de Terraform core.
	computed map[string]bool
}

func newMonHarness(t *testing.T, url, typeName string, computed ...string) *monHarness {
	t.Helper()
	old := monitorworkspace.PollInterval
	monitorworkspace.PollInterval = time.Millisecond
	t.Cleanup(func() { monitorworkspace.PollInterval = old })
	h := newVPCHarness(t, url)
	sch, err := h.srv.GetProviderSchema(h.ctx, &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	rs, ok := sch.ResourceSchemas[typeName]
	if !ok {
		t.Fatalf("%s absent du provider", typeName)
	}
	h.typ = rs.ValueType().(tftypes.Object)
	c := map[string]bool{}
	for _, k := range computed {
		c[k] = true
	}
	return &monHarness{vpcHarness: h, typeName: typeName, computed: c}
}

func (h *monHarness) cfg(base map[string]any) tftypes.Value {
	m := map[string]tftypes.Value{}
	for k, at := range h.typ.AttributeTypes {
		m[k] = tftypes.NewValue(at, nil)
	}
	for k, v := range base {
		at, ok := h.typ.AttributeTypes[k]
		if !ok {
			h.t.Fatalf("attribut %s absent du schéma", k)
		}
		m[k] = tftypes.NewValue(at, v)
	}
	return tftypes.NewValue(h.typ, m)
}

func (h *monHarness) proposed(prior, cfg tftypes.Value) tftypes.Value {
	if prior.IsNull() {
		return cfg
	}
	var c, p map[string]tftypes.Value
	_ = cfg.As(&c)
	_ = prior.As(&p)
	out := map[string]tftypes.Value{}
	for k, v := range c {
		if v.IsNull() && h.computed[k] {
			out[k] = p[k]
		} else {
			out[k] = v
		}
	}
	return tftypes.NewValue(h.typ, out)
}

func (h *monHarness) plan(prior, cfg tftypes.Value) (tftypes.Value, *tfprotov6.PlanResourceChangeResponse) {
	h.t.Helper()
	v, err := h.srv.ValidateResourceConfig(h.ctx, &tfprotov6.ValidateResourceConfigRequest{TypeName: h.typeName, Config: h.enc(cfg)})
	if err != nil {
		h.t.Fatal(err)
	}
	h.fail("validate", v.Diagnostics)
	r, err := h.srv.PlanResourceChange(h.ctx, &tfprotov6.PlanResourceChangeRequest{TypeName: h.typeName,
		PriorState: h.enc(prior), ProposedNewState: h.enc(h.proposed(prior, cfg)), Config: h.enc(cfg)})
	if err != nil {
		h.t.Fatal(err)
	}
	h.fail("plan", r.Diagnostics)
	return h.dec(r.PlannedState), r
}

func (h *monHarness) applyResp(prior, planned, cfg tftypes.Value) *tfprotov6.ApplyResourceChangeResponse {
	h.t.Helper()
	r, err := h.srv.ApplyResourceChange(h.ctx, &tfprotov6.ApplyResourceChangeRequest{TypeName: h.typeName,
		PriorState: h.enc(prior), PlannedState: h.enc(planned), Config: h.enc(cfg)})
	if err != nil {
		h.t.Fatal(err)
	}
	return r
}

// apply vérifie aussi ce que vérifie Terraform core : toute valeur connue au
// plan revient inchangée, et plus rien n'est inconnu.
func (h *monHarness) apply(prior, planned, cfg tftypes.Value) tftypes.Value {
	h.t.Helper()
	r := h.applyResp(prior, planned, cfg)
	h.fail("apply", r.Diagnostics)
	state := h.dec(r.NewState)
	var p, s map[string]tftypes.Value
	_ = planned.As(&p)
	_ = state.As(&s)
	for k, v := range p {
		if v.IsFullyKnown() && !v.Equal(s[k]) {
			h.t.Errorf("inconsistent result after apply : %s planifié %v, rendu %v", k, v, s[k])
		}
		if !s[k].IsFullyKnown() {
			h.t.Errorf("%s inconnu après apply", k)
		}
	}
	return state
}

func (h *monHarness) read(state tftypes.Value) tftypes.Value {
	h.t.Helper()
	r, err := h.srv.ReadResource(h.ctx, &tfprotov6.ReadResourceRequest{TypeName: h.typeName, CurrentState: h.enc(state)})
	if err != nil {
		h.t.Fatal(err)
	}
	h.fail("read", r.Diagnostics)
	return h.dec(r.NewState)
}

func (h *monHarness) assertNoDiff(step string, state, cfg tftypes.Value) tftypes.Value {
	h.t.Helper()
	refreshed := h.read(state)
	planned, r := h.plan(refreshed, cfg)
	if !planned.Equal(refreshed) {
		diff, _ := planned.Diff(refreshed)
		h.t.Errorf("%s : diff après refresh : %v", step, diff)
	}
	if len(r.RequiresReplace) != 0 {
		h.t.Errorf("%s : remplacement planifié %v", step, r.RequiresReplace)
	}
	return refreshed
}

const (
	wsType  = "ccp_monitor_workspace"
	dsType  = "ccp_monitor_diagnostic_setting"
	vmUUID  = "11111111-1111-1111-1111-111111111111"
	pgUUID  = "22222222-2222-2222-2222-222222222222"
	errDiag = tfprotov6.DiagnosticSeverityError
)

var wsComputed = []string{"id", "metrics_retention_days", "logs_retention_days", "traces_retention_days",
	"daily_cap_alert_pct", "status", "error_message", "daily_cap_reached", "daily_cap_reached_on",
	"created_at", "updated_at"}

var dsComputed = []string{"id", "status", "error_code", "error_message", "last_collected_at", "created_at"}

func diagContains(d []*tfprotov6.Diagnostic, want string) bool {
	for _, x := range d {
		if x.Severity == errDiag && strings.Contains(x.Summary+" "+x.Detail, want) {
			return true
		}
	}
	return false
}

func TestMonitorWorkspaceLifecycle(t *testing.T) {
	api := newFakeMonitorAPI()
	api.progress = []string{"creating", "provisioning", "active"}
	ts := httptest.NewServer(api)
	defer ts.Close()
	h := newMonHarness(t, ts.URL, wsType, wsComputed...)
	null := tftypes.NewValue(h.typ, nil)
	str := func(s string) tftypes.Value { return tftypes.NewValue(tftypes.String, s) }
	num := func(n int) tftypes.Value { return tftypes.NewValue(tftypes.Number, n) }

	// 1. Création : nom non normalisé, région en minuscules, plafond posé.
	base := map[string]any{"name": " observabilite ", "region": "rnn", "daily_cap_cents": 500}
	cfg := h.cfg(base)
	planned, _ := h.plan(null, cfg)
	if !vpcAttr(planned, "daily_cap_alert_pct").Equal(num(80)) {
		t.Errorf("daily_cap_alert_pct : défaut 80 attendu au plan, reçu %v", vpcAttr(planned, "daily_cap_alert_pct"))
	}
	state := h.apply(null, planned, cfg)
	post := api.posts[0]
	for _, k := range []string{"metrics_retention_days", "logs_retention_days", "traces_retention_days", "description"} {
		if _, ok := post[k]; ok {
			t.Errorf("POST : %s non configuré ne doit pas partir (défaut serveur), reçu %v", k, post)
		}
	}
	if post["daily_cap_cents"] != float64(500) || post["daily_cap_alert_pct"] != float64(80) {
		t.Errorf("POST : plafond/seuil attendus, reçu %v", post)
	}
	if !vpcAttr(state, "status").Equal(str("active")) {
		t.Fatalf("la création doit attendre active, statut %v", vpcAttr(state, "status"))
	}
	if len(api.progress) != 0 {
		t.Errorf("attente interrompue avant active : reste %v", api.progress)
	}
	if !vpcAttr(state, "metrics_retention_days").Equal(num(30)) {
		t.Errorf("rétention par défaut 30 attendue, reçu %v", vpcAttr(state, "metrics_retention_days"))
	}
	if !vpcAttr(state, "name").Equal(str(" observabilite ")) || !vpcAttr(state, "region").Equal(str("rnn")) {
		t.Errorf("l'état garde l'écriture de l'utilisateur : %v %v", vpcAttr(state, "name"), vpcAttr(state, "region"))
	}
	state = h.assertNoDiff("création", state, cfg)

	// 2. Retrait du plafond : PATCH `{"daily_cap_cents": null}` et rien d'autre.
	cfg = h.cfg(map[string]any{"name": " observabilite ", "region": "rnn"})
	planned, r := h.plan(state, cfg)
	if len(r.RequiresReplace) != 0 {
		t.Fatalf("retrait du plafond : remplacement planifié %v", r.RequiresReplace)
	}
	state = h.apply(state, planned, cfg)
	if len(api.patches) != 1 {
		t.Fatalf("1 PATCH attendu, reçu %v", api.patches)
	}
	if v, ok := api.patches[0]["daily_cap_cents"]; !ok || v != nil || len(api.patches[0]) != 1 {
		t.Fatalf("PATCH : {\"daily_cap_cents\": null} explicite attendu, reçu %v", api.patches[0])
	}
	if !vpcAttr(state, "daily_cap_cents").IsNull() {
		t.Errorf("plafond retiré : null attendu dans l'état")
	}
	state = h.assertNoDiff("retrait du plafond", state, cfg)

	// 3. Rétention et description : seuls les champs changés partent.
	cfg = h.cfg(map[string]any{"name": "observabilite", "region": "RNN", "metrics_retention_days": 90, "description": "prod"})
	planned, r = h.plan(state, cfg)
	if len(r.RequiresReplace) != 0 {
		t.Fatalf("région à la casse près : aucun remplacement attendu, reçu %v", r.RequiresReplace)
	}
	state = h.apply(state, planned, cfg)
	p := api.patches[1]
	if p["metrics_retention_days"] != float64(90) || p["description"] != "prod" || len(p) != 3 {
		t.Errorf("PATCH : rétention + description + nom attendus, reçu %v", p)
	}
	state = h.assertNoDiff("rétention", state, cfg)

	// 4. Description retirée : null explicite.
	cfg = h.cfg(map[string]any{"name": "observabilite", "region": "RNN", "metrics_retention_days": 90})
	planned, _ = h.plan(state, cfg)
	state = h.apply(state, planned, cfg)
	if v, ok := api.patches[2]["description"]; !ok || v != nil || len(api.patches[2]) != 1 {
		t.Errorf("PATCH : {\"description\": null} attendu, reçu %v", api.patches[2])
	}
	state = h.assertNoDiff("description retirée", state, cfg)

	// 5. Région changée : remplacement.
	_, r = h.plan(state, h.cfg(map[string]any{"name": "observabilite", "region": "PAR", "metrics_retention_days": 90}))
	if len(r.RequiresReplace) == 0 {
		t.Errorf("changement de région : remplacement attendu")
	}

	// 6. Import par l'id, puis plan sans diff avec la configuration normalisée.
	id := vpcAttr(state, "id")
	var idS string
	_ = id.As(&idS)
	ir, err := h.srv.ImportResourceState(h.ctx, &tfprotov6.ImportResourceStateRequest{TypeName: wsType, ID: strings.ToUpper(idS)})
	if err != nil {
		t.Fatal(err)
	}
	h.fail("import", ir.Diagnostics)
	imported := h.read(h.dec(ir.ImportedResources[0].State))
	if imported.IsNull() || !vpcAttr(imported, "id").Equal(str(idS)) {
		t.Fatalf("import : espace introuvable ou id non normalisé : %v", imported)
	}
	h.assertNoDiff("import", imported, cfg)

	// 7. Destroy : DELETE 202, sans attendre la fin ; un second DELETE (409
	// « déjà en cours ») est un succès.
	dr := h.applyResp(state, null, null)
	h.fail("destroy", dr.Diagnostics)
	dr = h.applyResp(state, null, null)
	h.fail("destroy (409 déjà en cours)", dr.Diagnostics)
	if api.deletes != 2 {
		t.Errorf("2 DELETE attendus, reçu %d", api.deletes)
	}

	// 8. Un espace en `deleting` est retiré de l'état au refresh ; un 404 aussi.
	if got := h.read(state); !got.IsNull() {
		t.Errorf("espace deleting : état null attendu, reçu %v", got)
	}
	api.mu.Lock()
	api.ws[idS]["status"] = "deleted"
	api.mu.Unlock()
	if got := h.read(state); !got.IsNull() {
		t.Errorf("espace supprimé (404) : état null attendu, reçu %v", got)
	}
}

// Provisionnement en erreur : diagnostic avec le message de la plateforme,
// et l'espace reste dans l'état (il existe côté plateforme).
func TestMonitorWorkspaceCreateError(t *testing.T) {
	api := newFakeMonitorAPI()
	api.progress = []string{"provisioning", "error"}
	ts := httptest.NewServer(api)
	defer ts.Close()
	h := newMonHarness(t, ts.URL, wsType, wsComputed...)
	null := tftypes.NewValue(h.typ, nil)
	cfg := h.cfg(map[string]any{"name": "obs", "region": "RNN"})
	planned, _ := h.plan(null, cfg)
	r := h.applyResp(null, planned, cfg)
	if !diagContains(r.Diagnostics, "Le tenant Mimir n'a pas pu être créé.") {
		t.Errorf("error_message de la plateforme attendu dans le diagnostic, reçu %v", r.Diagnostics)
	}
	st := h.dec(r.NewState)
	if st.IsNull() || !vpcAttr(st, "status").Equal(tftypes.NewValue(tftypes.String, "error")) {
		t.Errorf("l'espace en erreur doit rester dans l'état, reçu %v", st)
	}
}

// Région sans Monitor : le message structuré du 503 est rendu.
func TestMonitorWorkspaceRegionUnavailable(t *testing.T) {
	api := newFakeMonitorAPI()
	api.regionIndispo = true
	ts := httptest.NewServer(api)
	defer ts.Close()
	h := newMonHarness(t, ts.URL, wsType, wsComputed...)
	null := tftypes.NewValue(h.typ, nil)
	cfg := h.cfg(map[string]any{"name": "obs", "region": "PAR"})
	planned, _ := h.plan(null, cfg)
	r := h.applyResp(null, planned, cfg)
	if !diagContains(r.Diagnostics, "pas encore disponible dans la région PAR") {
		t.Errorf("message du 503 attendu, reçu %v", r.Diagnostics)
	}
}

func (f *fakeMonitorAPI) activeWorkspace() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.n++
	id := fmt.Sprintf("aaaaaaaa-0000-0000-0000-%012d", f.n)
	f.ws[id] = map[string]any{"id": id, "name": "obs", "region": "RNN", "status": "active"}
	return id
}

func TestMonitorDiagnosticSettingDatabase(t *testing.T) {
	api := newFakeMonitorAPI()
	ts := httptest.NewServer(api)
	defer ts.Close()
	wsID := api.activeWorkspace()
	h := newMonHarness(t, ts.URL, dsType, dsComputed...)
	null := tftypes.NewValue(h.typ, nil)
	str := func(s string) tftypes.Value { return tftypes.NewValue(tftypes.String, s) }

	// 1. Connexion d'une base (UUID écrit en majuscules par l'utilisateur).
	cfg := h.cfg(map[string]any{"workspace_id": wsID, "resource_type": "database", "resource_id": strings.ToUpper(pgUUID)})
	planned, _ := h.plan(null, cfg)
	state := h.apply(null, planned, cfg)
	if len(api.srcPosts) != 1 {
		t.Fatalf("1 POST de sources attendu, reçu %v", api.srcPosts)
	}
	res := api.srcPosts[0]["resources"].([]any)
	if len(res) != 1 || res[0].(map[string]any)["type"] != "database" {
		t.Errorf("POST : {resources: [{type: database, id}]} attendu, reçu %v", api.srcPosts[0])
	}
	if !vpcAttr(state, "status").Equal(str("activating")) {
		t.Errorf("la création n'attend pas active : activating attendu, reçu %v", vpcAttr(state, "status"))
	}
	if !vpcAttr(state, "last_collected_at").IsNull() {
		t.Errorf("last_collected_at null avant la première collecte")
	}
	state = h.assertNoDiff("connexion", state, cfg)

	// 2. La collecte démarre côté plateforme : le refresh suit, sans diff.
	api.mu.Lock()
	api.sources[wsID][0]["status"] = "active"
	api.sources[wsID][0]["last_collected_at"] = "2026-12-09T10:06:00Z"
	api.mu.Unlock()
	state = h.assertNoDiff("collecte active", state, cfg)
	if !vpcAttr(state, "status").Equal(str("active")) || !vpcAttr(state, "last_collected_at").Equal(str("2026-12-09T10:06:00Z")) {
		t.Errorf("refresh : status/last_collected_at non suivis : %v", state)
	}

	// 3. Changer de ressource remplace.
	_, r := h.plan(state, h.cfg(map[string]any{"workspace_id": wsID, "resource_type": "vm", "resource_id": vmUUID}))
	if len(r.RequiresReplace) == 0 {
		t.Errorf("changement de ressource : remplacement attendu")
	}

	// 4. Import `<workspace_id>/<source_id>` en majuscules.
	var srcID string
	_ = vpcAttr(state, "id").As(&srcID)
	ir, err := h.srv.ImportResourceState(h.ctx, &tfprotov6.ImportResourceStateRequest{TypeName: dsType,
		ID: strings.ToUpper(wsID) + "/" + strings.ToUpper(srcID)})
	if err != nil {
		t.Fatal(err)
	}
	h.fail("import", ir.Diagnostics)
	imported := h.read(h.dec(ir.ImportedResources[0].State))
	if imported.IsNull() {
		t.Fatal("import : source introuvable")
	}
	if !vpcAttr(imported, "resource_type").Equal(str("database")) || !vpcAttr(imported, "resource_id").Equal(str(pgUUID)) {
		t.Errorf("import : resource_type/resource_id lus depuis la source, reçu %v", imported)
	}
	h.assertNoDiff("import", imported, h.cfg(map[string]any{"workspace_id": wsID, "resource_type": "database", "resource_id": pgUUID}))
	if bad, _ := h.srv.ImportResourceState(h.ctx, &tfprotov6.ImportResourceStateRequest{TypeName: dsType, ID: srcID}); len(bad.Diagnostics) == 0 {
		t.Errorf("import sans workspace_id : erreur attendue")
	}

	// 5. Déconnectée hors Terraform : retirée de l'état ; espace disparu (404) aussi.
	api.mu.Lock()
	saved := api.sources[wsID]
	api.sources[wsID] = nil
	api.mu.Unlock()
	if got := h.read(state); !got.IsNull() {
		t.Errorf("source déconnectée : état null attendu, reçu %v", got)
	}
	api.mu.Lock()
	api.sources[wsID] = saved
	api.ws[wsID]["status"] = "deleted"
	api.mu.Unlock()
	if got := h.read(state); !got.IsNull() {
		t.Errorf("espace supprimé : état null attendu, reçu %v", got)
	}
	api.mu.Lock()
	api.ws[wsID]["status"] = "active"
	api.mu.Unlock()

	// 6. Destroy : DELETE 204 ; un second (404) est un succès.
	dr := h.applyResp(state, null, null)
	h.fail("destroy", dr.Diagnostics)
	dr = h.applyResp(state, null, null)
	h.fail("destroy (404)", dr.Diagnostics)
	if api.srcDeletes != 2 || len(api.sources[wsID]) != 0 {
		t.Errorf("destroy : source non déconnectée (%d DELETE, reste %v)", api.srcDeletes, api.sources[wsID])
	}
}

// Les refus de la plateforme (`{"detail": {"code", "message"}}`) sont rendus
// avec leur message ; resource_type et resource_id sont jugés au validate.
func TestMonitorDiagnosticSettingRefusals(t *testing.T) {
	api := newFakeMonitorAPI()
	ts := httptest.NewServer(api)
	defer ts.Close()
	wsID := api.activeWorkspace()
	h := newMonHarness(t, ts.URL, dsType, dsComputed...)
	null := tftypes.NewValue(h.typ, nil)
	for _, tc := range []struct {
		code int
		key  string
		msg  string
	}{
		{422, "monitor_source_autre_region", "La ressource n'est pas dans la région de l'espace."},
		{409, "monitor_source_deja_connectee", "La ressource est déjà connectée à un espace."},
		{403, "monitor_source_non_autorisee", "Connecter une ressource exige aussi le droit de la consulter."},
	} {
		api.refusConnexion = &struct {
			code int
			body any
		}{tc.code, map[string]any{"detail": map[string]any{"code": tc.key, "message": tc.msg}}}
		cfg := h.cfg(map[string]any{"workspace_id": wsID, "resource_type": "database", "resource_id": pgUUID})
		planned, _ := h.plan(null, cfg)
		r := h.applyResp(null, planned, cfg)
		if !diagContains(r.Diagnostics, tc.msg) {
			t.Errorf("%s : message attendu, reçu %v", tc.key, r.Diagnostics)
		}
	}
	for _, set := range []map[string]any{
		{"workspace_id": wsID, "resource_type": "bucket", "resource_id": pgUUID},
		{"workspace_id": wsID, "resource_type": "database", "resource_id": "pg-main"},
	} {
		v, _ := h.srv.ValidateResourceConfig(h.ctx, &tfprotov6.ValidateResourceConfigRequest{TypeName: dsType, Config: h.enc(h.cfg(set))})
		if len(v.Diagnostics) == 0 {
			t.Errorf("%v : refus attendu au validate", set)
		}
	}
}
