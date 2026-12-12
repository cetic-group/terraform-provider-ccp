package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cetic-group/terraform-provider-ccp/internal/resources/monitoralertrule"
	"github.com/cetic-group/terraform-provider-ccp/internal/trimmedstring"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// cetic-cloud-platform#2227 — ccp_monitor_action_group, ccp_monitor_alert_rule
// et ccp_monitor_alert_templates contre une API simulée qui suit le contrat
// (docs/superpowers/specs/2026-12-09-2227-monitor-alertes-design.md) : URL de
// récepteur jamais rendue (url_hint seul), signing_secret rendu à la seule
// création, règle `pending` puis `synced` (ou `error`) après synchronisation.
//
// Chaque cas passe par le vrai serveur du provider (plan → apply → contrôle de
// cohérence de Terraform core → refresh → plan sans diff).

const ws2227 = "ws-1"

type monitorAPI struct {
	mu      sync.Mutex
	groups  map[string]map[string]any // id → objet stocké (URL en clair)
	rules   map[string]map[string]any
	reads   map[string]int // lectures d'une règle depuis la dernière écriture
	calls   []string
	bodies  map[string][]byte // dernier corps par « METHODE chemin »
	seq     int
	inUse   map[string]bool
	ruleErr string // sync_error rendu quand la requête contient « BAD »
}

func newMonitorAPI() *monitorAPI {
	return &monitorAPI{groups: map[string]map[string]any{}, rules: map[string]map[string]any{},
		reads: map[string]int{}, bodies: map[string][]byte{}, inUse: map[string]bool{},
		ruleErr: "parse error at char 5: unexpected identifier"}
}

func hint2227(u string) string {
	p, err := url.Parse(u)
	if err != nil {
		return ""
	}
	return p.Scheme + "://" + p.Host + "/…"
}

// groupView rend un groupe comme l'API : url remplacée par url_hint.
func groupView(g map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range g {
		if k != "receivers" && k != "signing_secret" {
			out[k] = v
		}
	}
	var recs []map[string]any
	for _, r := range g["receivers"].([]any) {
		rm := r.(map[string]any)
		v := map[string]any{"type": rm["type"]}
		if rm["type"] == "email" {
			v["address"] = rm["address"]
			v["url_hint"] = nil
		} else {
			v["address"] = nil
			v["url_hint"] = hint2227(rm["url"].(string))
		}
		recs = append(recs, v)
	}
	out["receivers"] = recs
	return out
}

func (a *monitorAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	raw, _ := io.ReadAll(r.Body)
	key := r.Method + " " + r.URL.Path
	a.calls = append(a.calls, key)
	a.bodies[key] = raw
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	normalize2227(body)
	w.Header().Set("Content-Type", "application/json")
	reply := func(status int, v any) {
		w.WriteHeader(status)
		if v != nil {
			_ = json.NewEncoder(w).Encode(v)
		}
	}
	base := "/v1/monitor/workspaces/" + ws2227
	rest := strings.TrimPrefix(r.URL.Path, base)
	if rest == r.URL.Path {
		reply(404, map[string]any{"detail": "workspace not found"})
		return
	}
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	switch {
	case parts[0] == "alert-templates" && r.Method == http.MethodGet:
		reply(200, []map[string]any{
			{"id": "vm_cpu_high", "resource_type": "vm", "signal": "metrics", "query": "q1", "operator": ">", "threshold": 0.9, "for_seconds": 300, "severity": "warning"},
			{"id": "app_error_logs", "resource_type": "application", "signal": "logs", "query": "q2", "operator": ">", "threshold": 10, "for_seconds": 0, "severity": "critical"},
			{"id": "database_down", "resource_type": "database", "signal": "metrics", "query": "q3", "operator": "<", "threshold": 1, "for_seconds": 300, "severity": "critical"},
			{"id": "bastion_refusals_repeated", "resource_type": "bastion", "signal": "logs", "query": "q4", "operator": ">", "threshold": 5, "for_seconds": 0, "severity": "warning"},
		})
	case parts[0] == "action-groups" && len(parts) == 1 && r.Method == http.MethodPost:
		a.seq++
		id := fmt.Sprintf("ag-%d", a.seq)
		g := map[string]any{"id": id, "workspace_id": ws2227, "name": body["name"], "description": body["description"],
			"receivers": body["receivers"], "rule_count": 0,
			"created_at": "2026-12-09T10:00:00Z", "updated_at": "2026-12-09T10:00:00Z"}
		a.groups[id] = g
		v := groupView(g)
		v["signing_secret"] = "ccpwh_secret_" + id
		reply(201, v)
	case parts[0] == "action-groups" && len(parts) == 2:
		g, ok := a.groups[parts[1]]
		if !ok {
			reply(404, map[string]any{"detail": "not found"})
			return
		}
		switch r.Method {
		case http.MethodGet:
			reply(200, groupView(g))
		case http.MethodPatch:
			for _, k := range []string{"name", "description", "receivers"} {
				if v, ok := body[k]; ok {
					g[k] = v
				}
			}
			g["updated_at"] = "2026-12-09T11:00:00Z"
			reply(200, groupView(g))
		case http.MethodDelete:
			if a.inUse[parts[1]] {
				reply(409, map[string]any{"detail": map[string]any{"code": "monitor_action_group_in_use", "message": "action group in use"}})
				return
			}
			delete(a.groups, parts[1])
			reply(204, nil)
		}
	case parts[0] == "alert-rules" && len(parts) == 1 && r.Method == http.MethodPost:
		a.seq++
		id := fmt.Sprintf("rule-%d", a.seq)
		rule := map[string]any{"id": id, "workspace_id": ws2227, "created_at": "2026-12-09T10:00:00Z"}
		a.writeRule(rule, body)
		a.rules[id] = rule
		reply(201, rule)
	case parts[0] == "alert-rules" && len(parts) == 2:
		rule, ok := a.rules[parts[1]]
		if !ok {
			reply(404, map[string]any{"detail": "not found"})
			return
		}
		switch r.Method {
		case http.MethodGet:
			a.reads[parts[1]]++
			if a.reads[parts[1]] >= 2 && rule["sync_status"] == "pending" {
				if strings.Contains(rule["query"].(string), "BAD") {
					rule["sync_status"], rule["sync_error"] = "error", a.ruleErr
				} else {
					rule["sync_status"], rule["synced_at"] = "synced", "2026-12-09T10:00:05Z"
				}
			}
			reply(200, rule)
		case http.MethodPatch:
			a.writeRule(rule, body)
			a.reads[parts[1]] = 0
			reply(200, rule)
		case http.MethodDelete:
			delete(a.rules, parts[1])
			reply(204, nil)
		}
	default:
		reply(404, map[string]any{"detail": "no route " + key})
	}
}

// normalize2227 nettoie le corps comme l'API : nom et requête sans espaces
// en bord (`_nom_strict`, `_requete`), adresse e-mail nettoyée et en
// minuscules (`email_validator`).
func normalize2227(body map[string]any) {
	for _, k := range []string{"name", "query"} {
		if v, ok := body[k].(string); ok {
			body[k] = strings.TrimSpace(v)
		}
	}
	if recs, ok := body["receivers"].([]any); ok {
		for _, r := range recs {
			rm, _ := r.(map[string]any)
			if a, ok := rm["address"].(string); ok {
				rm["address"] = strings.ToLower(strings.TrimSpace(a))
			}
		}
	}
}

func (a *monitorAPI) writeRule(rule, body map[string]any) {
	for k, v := range body {
		rule[k] = v
	}
	if _, ok := rule["description"]; !ok {
		rule["description"] = nil
	}
	if _, ok := rule["template"]; !ok {
		rule["template"] = nil
	}
	rule["expression"] = fmt.Sprintf("(%v) %v %v", rule["query"], rule["operator"], rule["threshold"])
	rule["sync_status"], rule["sync_error"], rule["synced_at"] = "pending", nil, nil
	rule["updated_at"] = fmt.Sprintf("2026-12-09T10:%02d:00Z", len(a.calls)%60)
}

// ── harnais : proposition de Terraform core avec attributs imbriqués ─────────

// proposed2227 suit Terraform core, y compris dans une liste d'objets
// imbriqués (receivers) : un attribut calculé laissé nul dans la configuration
// reprend la valeur antérieure de l'élément de même rang.
func proposed2227(attrs []*tfprotov6.SchemaAttribute, typ tftypes.Object, prior, cfg tftypes.Value) tftypes.Value {
	if prior.IsNull() || cfg.IsNull() || !prior.IsKnown() {
		return cfg
	}
	p, c := attrsOf(prior), attrsOf(cfg)
	out := map[string]tftypes.Value{}
	for _, a := range attrs {
		switch {
		case a.Computed && c[a.Name].IsNull():
			out[a.Name] = p[a.Name]
		case a.NestedType != nil && a.NestedType.Nesting == tfprotov6.SchemaObjectNestingModeList && !c[a.Name].IsNull() && !p[a.Name].IsNull():
			var pl, cl []tftypes.Value
			_ = p[a.Name].As(&pl)
			_ = c[a.Name].As(&cl)
			lt := typ.AttributeTypes[a.Name].(tftypes.List)
			ot := lt.ElementType.(tftypes.Object)
			elems := make([]tftypes.Value, len(cl))
			for i := range cl {
				if i < len(pl) {
					elems[i] = proposed2227(a.NestedType.Attributes, ot, pl[i], cl[i])
				} else {
					elems[i] = cl[i]
				}
			}
			out[a.Name] = tftypes.NewValue(lt, elems)
		default:
			out[a.Name] = c[a.Name]
		}
	}
	return tftypes.NewValue(typ, out)
}

type plan2227 struct {
	planned tftypes.Value
	replace bool
}

func (h *harness117) plan2227(prior, cfg tftypes.Value) plan2227 {
	h.t.Helper()
	r, err := h.srv.PlanResourceChange(h.ctx, &tfprotov6.PlanResourceChangeRequest{TypeName: h.typeName,
		PriorState: h.enc(prior), ProposedNewState: h.enc(proposed2227(h.block.Attributes, h.typ, prior, cfg)), Config: h.enc(cfg)})
	if err != nil {
		h.t.Fatal(err)
	}
	h.fail("plan", r.Diagnostics)
	return plan2227{planned: h.dec(r.PlannedState), replace: len(r.RequiresReplace) > 0}
}

func (h *harness117) applyDiags(prior, planned, cfg tftypes.Value) (tftypes.Value, []*tfprotov6.Diagnostic) {
	h.t.Helper()
	r, err := h.srv.ApplyResourceChange(h.ctx, &tfprotov6.ApplyResourceChangeRequest{TypeName: h.typeName,
		PriorState: h.enc(prior), PlannedState: h.enc(planned), Config: h.enc(cfg)})
	if err != nil {
		h.t.Fatal(err)
	}
	return h.dec(r.NewState), r.Diagnostics
}

// cycle : plan → apply → contrôle de core → refresh → plan sans diff.
func (h *harness117) cycle(prior, cfg tftypes.Value) tftypes.Value {
	h.t.Helper()
	p := h.plan2227(prior, cfg)
	if p.replace {
		h.t.Fatalf("remplacement planifié, mise à jour en place attendue")
	}
	got, diags := h.applyDiags(prior, p.planned, cfg)
	h.fail("apply", diags)
	for _, e := range inconsistencies(h.typeName, p.planned, got) {
		h.t.Errorf("Provider produced inconsistent result after apply — %s", e)
	}
	refreshed := h.read(got)
	h.noDiff(refreshed, cfg)
	return refreshed
}

func (h *harness117) noDiff(state, cfg tftypes.Value) {
	h.t.Helper()
	if again := h.plan2227(state, cfg).planned; !again.Equal(state) {
		diff, _ := again.Diff(state)
		h.t.Errorf("diff sans changement : %v", diff)
	}
}

func (h *harness117) nullState() tftypes.Value { return tftypes.NewValue(h.typ, nil) }

// cfg2227 construit une configuration : attributs absents = nuls.
func (h *harness117) cfg2227(set map[string]tftypes.Value) tftypes.Value {
	m := map[string]tftypes.Value{}
	for k, at := range h.typ.AttributeTypes {
		m[k] = tftypes.NewValue(at, nil)
	}
	for k, v := range set {
		m[k] = v
	}
	return tftypes.NewValue(h.typ, m)
}

func (h *harness117) receivers(recs ...map[string]string) tftypes.Value {
	lt := h.typ.AttributeTypes["receivers"].(tftypes.List)
	ot := lt.ElementType.(tftypes.Object)
	var elems []tftypes.Value
	for _, r := range recs {
		m := map[string]tftypes.Value{}
		for k := range ot.AttributeTypes {
			if v, ok := r[k]; ok {
				m[k] = str117(v)
			} else {
				m[k] = tftypes.NewValue(tftypes.String, nil)
			}
		}
		elems = append(elems, tftypes.NewValue(ot, m))
	}
	return tftypes.NewValue(lt, elems)
}

func receiverAt(t *testing.T, state tftypes.Value, i int) map[string]tftypes.Value {
	t.Helper()
	var l []tftypes.Value
	_ = attrsOf(state)["receivers"].As(&l)
	if i >= len(l) {
		t.Fatalf("receivers[%d] absent (%d éléments)", i, len(l))
	}
	return attrsOf(l[i])
}

func strOf(v tftypes.Value) string {
	var s string
	if v.IsNull() || !v.IsKnown() {
		return "<null>"
	}
	_ = v.As(&s)
	return s
}

const agType = "ccp_monitor_action_group"

func agConfig(h *harness117, name, hook string) tftypes.Value {
	return h.cfg2227(map[string]tftypes.Value{
		"workspace_id": str117(ws2227),
		"name":         str117(name),
		"receivers": h.receivers(
			map[string]string{"type": "email", "address": "ops@exemple.fr"},
			map[string]string{"type": "webhook", "url": hook},
		),
	})
}

func createAG(t *testing.T, h *harness117, cfg tftypes.Value) tftypes.Value {
	t.Helper()
	p := h.plan2227(h.nullState(), cfg)
	got, diags := h.applyDiags(h.nullState(), p.planned, cfg)
	h.fail("apply create", diags)
	for _, e := range inconsistencies(agType, p.planned, got) {
		t.Errorf("Provider produced inconsistent result after apply — %s", e)
	}
	return got
}

// Création : URL envoyée et gardée, secret pris de la réponse, puis aucun
// diff ; une mise à jour garde le secret et renvoie toutes les URL.
func TestMonitorActionGroupLifecycle_2227(t *testing.T) {
	api := newMonitorAPI()
	ts := httptest.NewServer(api)
	defer ts.Close()
	h := newHarness117(t, ts.URL, agType)

	cfg := agConfig(h, "Astreinte", "https://hooks.exemple.fr/ccp/abc")
	st := createAG(t, h, cfg)
	var sent map[string]any
	_ = json.Unmarshal(api.bodies["POST /v1/monitor/workspaces/ws-1/action-groups"], &sent)
	if recs := sent["receivers"].([]any); recs[1].(map[string]any)["url"] != "https://hooks.exemple.fr/ccp/abc" {
		t.Fatalf("URL non envoyée à la création : %v", recs)
	}
	if s := strOf(attrsOf(st)["signing_secret"]); s != "ccpwh_secret_ag-1" {
		t.Fatalf("signing_secret = %s", s)
	}
	if u := strOf(receiverAt(t, st, 1)["url"]); u != "https://hooks.exemple.fr/ccp/abc" {
		t.Fatalf("url perdue après création : %s", u)
	}
	if hint := strOf(receiverAt(t, st, 1)["url_hint"]); hint != "https://hooks.exemple.fr/…" {
		t.Fatalf("url_hint = %s", hint)
	}
	refreshed := h.read(st)
	if s := strOf(attrsOf(refreshed)["signing_secret"]); s != "ccpwh_secret_ag-1" {
		t.Fatalf("signing_secret perdu au refresh : %s", s)
	}
	h.noDiff(refreshed, cfg)

	cfg2 := agConfig(h, "Astreinte N2", "https://hooks.exemple.fr/ccp/def")
	st2 := h.cycle(refreshed, cfg2)
	var patched map[string]any
	_ = json.Unmarshal(api.bodies["PATCH /v1/monitor/workspaces/ws-1/action-groups/ag-1"], &patched)
	if recs, _ := patched["receivers"].([]any); len(recs) != 2 || recs[1].(map[string]any)["url"] != "https://hooks.exemple.fr/ccp/def" {
		t.Fatalf("le PATCH doit renvoyer toute la liste avec les URL : %s", api.bodies["PATCH /v1/monitor/workspaces/ws-1/action-groups/ag-1"])
	}
	if _, ok := patched["description"]; ok {
		t.Errorf("description absente de la configuration : ne doit pas être envoyée (%v)", patched["description"])
	}
	if s := strOf(attrsOf(st2)["signing_secret"]); s != "ccpwh_secret_ag-1" {
		t.Fatalf("signing_secret perdu à la mise à jour : %s", s)
	}
}

// Dérive : une URL changée hors Terraform vers un autre hôte (hint différent)
// est vue et replanifiée ; sur le même hôte le hint ne permet pas de la voir.
func TestMonitorActionGroupURLDrift_2227(t *testing.T) {
	api := newMonitorAPI()
	ts := httptest.NewServer(api)
	defer ts.Close()
	h := newHarness117(t, ts.URL, agType)
	cfg := agConfig(h, "Astreinte", "https://hooks.exemple.fr/ccp/abc")
	st := h.read(createAG(t, h, cfg))

	api.mu.Lock()
	api.groups["ag-1"]["receivers"].([]any)[1].(map[string]any)["url"] = "https://hooks.exemple.fr/autre"
	api.mu.Unlock()
	same := h.read(st)
	if u := strOf(receiverAt(t, same, 1)["url"]); u != "https://hooks.exemple.fr/ccp/abc" {
		t.Fatalf("même hôte : l'URL de l'état doit rester (hint identique), lu %s", u)
	}

	api.mu.Lock()
	api.groups["ag-1"]["receivers"].([]any)[1].(map[string]any)["url"] = "https://ailleurs.exemple.com/x"
	api.mu.Unlock()
	drifted := h.read(st)
	if u := strOf(receiverAt(t, drifted, 1)["url"]); u != "<null>" {
		t.Fatalf("autre hôte : dérive attendue (url nulle), lu %s", u)
	}
	if p := h.plan2227(drifted, cfg); p.planned.Equal(drifted) {
		t.Fatal("la dérive d'URL doit produire un plan de mise à jour")
	}
	h.cycle(drifted, cfg)
	if got := api.groups["ag-1"]["receivers"].([]any)[1].(map[string]any)["url"]; got != "https://hooks.exemple.fr/ccp/abc" {
		t.Fatalf("l'apply doit renvoyer l'URL configurée, stockée %v", got)
	}
}

// Import `<ws>/<id>` : URL et secret inconnus ; le premier apply renvoie les
// URL, le secret reste nul.
func TestMonitorActionGroupImport_2227(t *testing.T) {
	api := newMonitorAPI()
	ts := httptest.NewServer(api)
	defer ts.Close()
	h := newHarness117(t, ts.URL, agType)
	cfg := agConfig(h, "Astreinte", "https://hooks.exemple.fr/ccp/abc")
	createAG(t, h, cfg)

	ir, err := h.srv.ImportResourceState(h.ctx, &tfprotov6.ImportResourceStateRequest{TypeName: agType, ID: "ws-1/ag-1"})
	if err != nil {
		t.Fatal(err)
	}
	h.fail("import", ir.Diagnostics)
	st := h.read(h.dec(ir.ImportedResources[0].State))
	if ws := strOf(attrsOf(st)["workspace_id"]); ws != ws2227 {
		t.Fatalf("workspace_id = %s", ws)
	}
	if u := strOf(receiverAt(t, st, 1)["url"]); u != "<null>" {
		t.Fatalf("url après import = %s, nulle attendue", u)
	}
	if s := strOf(attrsOf(st)["signing_secret"]); s != "<null>" {
		t.Fatalf("signing_secret après import = %s", s)
	}
	h.cycle(st, cfg)

	if bad, _ := h.srv.ImportResourceState(h.ctx, &tfprotov6.ImportResourceStateRequest{TypeName: agType, ID: "ag-1"}); len(bad.Diagnostics) == 0 {
		t.Fatal("un ID sans espace doit être refusé")
	}
}

func validateDiags(h *harness117, cfg tftypes.Value) []string {
	h.t.Helper()
	r, err := h.srv.ValidateResourceConfig(h.ctx, &tfprotov6.ValidateResourceConfigRequest{TypeName: h.typeName, Config: h.enc(cfg)})
	if err != nil {
		h.t.Fatal(err)
	}
	var out []string
	for _, d := range r.Diagnostics {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			out = append(out, d.Summary)
		}
	}
	return out
}

func TestMonitorActionGroupValidate_2227(t *testing.T) {
	h := newHarness117(t, "http://127.0.0.1:1", agType)
	cases := []struct {
		name string
		rec  map[string]string
		want string
	}{
		{"email sans adresse", map[string]string{"type": "email"}, "Missing address"},
		{"email avec url", map[string]string{"type": "email", "address": "a@b.fr", "url": "https://x.fr/"}, "Unexpected url"},
		{"webhook sans url", map[string]string{"type": "webhook"}, "Missing url"},
		{"slack avec adresse", map[string]string{"type": "slack", "url": "https://hooks.slack.com/x", "address": "a@b.fr"}, "Unexpected address"},
		{"url http", map[string]string{"type": "webhook", "url": "http://x.fr/"}, "Invalid Attribute Value Match"},
		{"type inconnu", map[string]string{"type": "sms", "url": "https://x.fr/"}, "Invalid Attribute Value Match"},
	}
	for _, c := range cases {
		cfg := h.cfg2227(map[string]tftypes.Value{"workspace_id": str117(ws2227), "name": str117("n"), "receivers": h.receivers(c.rec)})
		got := strings.Join(validateDiags(h, cfg), " | ")
		if !strings.Contains(got, c.want) {
			t.Errorf("%s : %q attendu, reçu %q", c.name, c.want, got)
		}
	}
	ok := agConfig(h, "n", "https://hooks.exemple.fr/x")
	if d := validateDiags(h, ok); len(d) != 0 {
		t.Errorf("configuration valide refusée : %v", d)
	}
}

func TestMonitorActionGroupDeleteInUse_2227(t *testing.T) {
	api := newMonitorAPI()
	ts := httptest.NewServer(api)
	defer ts.Close()
	h := newHarness117(t, ts.URL, agType)
	st := createAG(t, h, agConfig(h, "n", "https://hooks.exemple.fr/x"))
	api.inUse["ag-1"] = true
	_, diags := h.applyDiags(st, h.nullState(), h.nullState())
	if len(diags) == 0 || !strings.Contains(diags[0].Detail, "action_group_ids") {
		t.Fatalf("409 : message d'aide attendu, reçu %v", diags)
	}
	api.inUse["ag-1"] = false
	_, diags = h.applyDiags(st, h.nullState(), h.nullState())
	h.fail("delete", diags)
	if _, ok := api.groups["ag-1"]; ok {
		t.Fatal("groupe non supprimé")
	}
}

// ── ccp_monitor_alert_rule ──────────────────────────────────────────────────

const ruleType = "ccp_monitor_alert_rule"

func fastSync(t *testing.T) {
	old := monitoralertrule.SyncPollInterval
	monitoralertrule.SyncPollInterval = time.Millisecond
	t.Cleanup(func() { monitoralertrule.SyncPollInterval = old })
}

func ruleConfig(h *harness117, set map[string]tftypes.Value) tftypes.Value {
	base := map[string]tftypes.Value{
		"workspace_id": str117(ws2227),
		"name":         str117("CPU des VM"),
		"signal":       str117("metrics"),
		"query":        str117(`max by (ccp_resource_name) (ccp_resource_cpu_utilization{ccp_resource_type="vm"})`),
		"operator":     str117(">"),
		"threshold":    tftypes.NewValue(tftypes.Number, 0.9),
	}
	for k, v := range set {
		base[k] = v
	}
	return h.cfg2227(base)
}

func strSet(vals ...string) tftypes.Value {
	var e []tftypes.Value
	for _, v := range vals {
		e = append(e, str117(v))
	}
	return tftypes.NewValue(tftypes.Set{ElementType: tftypes.String}, e)
}

func strMap(kv map[string]string) tftypes.Value {
	m := map[string]tftypes.Value{}
	for k, v := range kv {
		m[k] = str117(v)
	}
	return tftypes.NewValue(tftypes.Map{ElementType: tftypes.String}, m)
}

func TestMonitorAlertRuleLifecycle_2227(t *testing.T) {
	fastSync(t)
	api := newMonitorAPI()
	ts := httptest.NewServer(api)
	defer ts.Close()
	h := newHarness117(t, ts.URL, ruleType)

	cfg := ruleConfig(h, map[string]tftypes.Value{
		"labels":           strMap(map[string]string{"equipe": "infra"}),
		"action_group_ids": strSet("ag-1", "ag-2"),
		"template":         str117("vm_cpu_high"),
	})
	p := h.plan2227(h.nullState(), cfg)
	st, diags := h.applyDiags(h.nullState(), p.planned, cfg)
	h.fail("apply create", diags)
	for _, e := range inconsistencies(ruleType, p.planned, st) {
		t.Errorf("Provider produced inconsistent result after apply — %s", e)
	}
	a := attrsOf(st)
	if s := strOf(a["sync_status"]); s != "synced" {
		t.Fatalf("sync_status = %s : l'apply doit attendre la synchronisation", s)
	}
	var sent map[string]any
	_ = json.Unmarshal(api.bodies["POST /v1/monitor/workspaces/ws-1/alert-rules"], &sent)
	if sent["for_seconds"] != float64(300) || sent["evaluation_interval_seconds"] != float64(60) ||
		sent["severity"] != "warning" || sent["enabled"] != true || sent["signal"] != "metrics" {
		t.Fatalf("défauts non envoyés à la création : %v", sent)
	}
	refreshed := h.read(st)
	h.noDiff(refreshed, cfg)

	// Mise à jour : seuil changé, labels et groupes retirés de la configuration
	// → envoyés vides (le PATCH remplace), signal jamais renvoyé.
	cfg2 := ruleConfig(h, map[string]tftypes.Value{"threshold": tftypes.NewValue(tftypes.Number, 0.8), "template": str117("vm_cpu_high")})
	st2 := h.cycle(refreshed, cfg2)
	var patched map[string]any
	_ = json.Unmarshal(api.bodies["PATCH /v1/monitor/workspaces/ws-1/alert-rules/rule-1"], &patched)
	if v, ok := patched["description"]; ok {
		t.Errorf("description absente de la configuration : ne doit pas être envoyée (%v)", v)
	}
	if patched["template"] != "vm_cpu_high" {
		t.Errorf("template configuré non envoyé : %v", patched["template"])
	}
	if _, ok := patched["signal"]; ok {
		t.Errorf("signal envoyé au PATCH : %v", patched)
	}
	if l, ok := patched["labels"].(map[string]any); !ok || len(l) != 0 {
		t.Errorf("labels doit être envoyé vide pour être effacé : %v", patched["labels"])
	}
	if g, ok := patched["action_group_ids"].([]any); !ok || len(g) != 0 {
		t.Errorf("action_group_ids doit être envoyé vide pour être effacé : %v", patched["action_group_ids"])
	}
	if e := strOf(attrsOf(st2)["expression"]); !strings.HasSuffix(e, "> 0.8") {
		t.Errorf("expression = %s", e)
	}

	// signal immuable → remplacement.
	if p := h.plan2227(st2, ruleConfig(h, map[string]tftypes.Value{"signal": str117("logs"), "threshold": tftypes.NewValue(tftypes.Number, 0.8), "template": str117("vm_cpu_high")})); !p.replace {
		t.Error("changer signal doit forcer le remplacement")
	}

	ir, err := h.srv.ImportResourceState(h.ctx, &tfprotov6.ImportResourceStateRequest{TypeName: ruleType, ID: "ws-1/rule-1"})
	if err != nil {
		t.Fatal(err)
	}
	h.fail("import", ir.Diagnostics)
	imported := h.read(h.dec(ir.ImportedResources[0].State))
	h.noDiff(imported, cfg2)
}

// Requête refusée par le ruler : l'apply échoue avec le message, la règle
// reste dans l'état (elle existe côté plateforme).
func TestMonitorAlertRuleSyncError_2227(t *testing.T) {
	fastSync(t)
	api := newMonitorAPI()
	ts := httptest.NewServer(api)
	defer ts.Close()
	h := newHarness117(t, ts.URL, ruleType)
	cfg := ruleConfig(h, map[string]tftypes.Value{"query": str117("BAD query")})
	p := h.plan2227(h.nullState(), cfg)
	st, diags := h.applyDiags(h.nullState(), p.planned, cfg)
	var msg string
	for _, d := range diags {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			msg = d.Detail
		}
	}
	if !strings.Contains(msg, api.ruleErr) {
		t.Fatalf("erreur du ruler attendue dans le diagnostic, reçu %v", diags)
	}
	if st.IsNull() || strOf(attrsOf(st)["id"]) != "rule-1" || strOf(attrsOf(st)["sync_status"]) != "error" {
		t.Fatalf("la règle créée doit rester dans l'état : %v", st)
	}
}

// Règle restée `pending` au-delà du délai : avertissement, pas d'échec.
func TestMonitorAlertRulePendingTimeout_2227(t *testing.T) {
	fastSync(t)
	old := monitoralertrule.SyncTimeout
	monitoralertrule.SyncTimeout = 0
	t.Cleanup(func() { monitoralertrule.SyncTimeout = old })
	api := newMonitorAPI()
	ts := httptest.NewServer(api)
	defer ts.Close()
	h := newHarness117(t, ts.URL, ruleType)
	cfg := ruleConfig(h, nil)
	p := h.plan2227(h.nullState(), cfg)
	st, diags := h.applyDiags(h.nullState(), p.planned, cfg)
	h.fail("apply", diags)
	if len(diags) == 0 || diags[0].Severity != tfprotov6.DiagnosticSeverityWarning {
		t.Fatalf("avertissement attendu, reçu %v", diags)
	}
	if s := strOf(attrsOf(st)["sync_status"]); s != "pending" {
		t.Fatalf("sync_status = %s", s)
	}
}

func TestMonitorAlertRuleValidate_2227(t *testing.T) {
	h := newHarness117(t, "http://127.0.0.1:1", ruleType)
	for _, k := range []string{"ccp_rule_id", "__name__", "alertname", "severity", "1abc", "a-b"} {
		cfg := ruleConfig(h, map[string]tftypes.Value{"labels": strMap(map[string]string{k: "v"})})
		if d := validateDiags(h, cfg); len(d) == 0 {
			t.Errorf("clé de label %q acceptée", k)
		}
	}
	for _, set := range []map[string]tftypes.Value{
		{"operator": str117("=~")},
		{"signal": str117("traces")},
		{"evaluation_interval_seconds": num117(30)},
		{"for_seconds": num117(86401)},
		{"severity": str117("page")},
		{"action_group_ids": strSet("a", "b", "c", "d", "e", "f")},
	} {
		if d := validateDiags(h, ruleConfig(h, set)); len(d) == 0 {
			t.Errorf("configuration invalide acceptée : %v", set)
		}
	}
	if d := validateDiags(h, ruleConfig(h, map[string]tftypes.Value{"labels": strMap(map[string]string{"equipe": "infra", "_x": "y"})})); len(d) != 0 {
		t.Errorf("configuration valide refusée : %v", d)
	}
}

// ── ccp_monitor_alert_templates ─────────────────────────────────────────────

func TestMonitorAlertTemplatesDataSource_2227(t *testing.T) {
	api := newMonitorAPI()
	ts := httptest.NewServer(api)
	defer ts.Close()
	h := newHarness117(t, ts.URL, agType) // configure le provider
	sch, err := h.srv.GetProviderSchema(context.Background(), &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	typ := sch.DataSourceSchemas["ccp_monitor_alert_templates"].ValueType().(tftypes.Object)
	cfg := map[string]tftypes.Value{}
	for k, at := range typ.AttributeTypes {
		cfg[k] = tftypes.NewValue(at, nil)
	}
	cfg["workspace_id"] = str117(ws2227)
	// `database` : modèles des bases DBaaS connectées (revue #2269 n°6).
	for type_, attendu := range map[string]string{"vm": "vm_cpu_high", "database": "database_down"} {
		cfg["resource_type"] = str117(type_)
		dv, _ := tfprotov6.NewDynamicValue(typ, tftypes.NewValue(typ, cfg))
		r, err := h.srv.ReadDataSource(context.Background(), &tfprotov6.ReadDataSourceRequest{TypeName: "ccp_monitor_alert_templates", Config: &dv})
		if err != nil {
			t.Fatal(err)
		}
		h.fail("read data source", r.Diagnostics)
		v, _ := r.State.Unmarshal(typ)
		var l []tftypes.Value
		_ = attrsOf(v)["templates"].As(&l)
		if len(l) != 1 || strOf(attrsOf(l[0])["id"]) != attendu {
			t.Fatalf("filtre resource_type=%s : %v", type_, l)
		}
	}
}

// Seuil copié d'une valeur calculée (data source des modèles) : float64 en
// mémoire dans la configuration, décimal relu à haute précision dans l'état.
// Sans ModifyPlan, le framework y voit un changement et planifie une mise à
// jour perpétuelle (constaté avec terraform 1.10 contre une API simulée).
func TestMonitorAlertRuleThresholdPrecisionNoDiff_2227(t *testing.T) {
	fastSync(t)
	api := newMonitorAPI()
	ts := httptest.NewServer(api)
	defer ts.Close()
	h := newHarness117(t, ts.URL, ruleType)
	cfg := ruleConfig(h, map[string]tftypes.Value{"threshold": tftypes.NewValue(tftypes.Number, 0.05)})
	p := h.plan2227(h.nullState(), cfg)
	st, diags := h.applyDiags(h.nullState(), p.planned, cfg)
	h.fail("apply", diags)

	// L'état tel que relu du disque : « 0.05 » analysé en 512 bits.
	dec, _, _ := big.ParseFloat("0.05", 10, 512, big.ToNearestEven)
	m := attrsOf(h.read(st))
	m["threshold"] = tftypes.NewValue(tftypes.Number, dec)
	fromDisk := tftypes.NewValue(h.typ, m)

	if got := h.plan2227(fromDisk, cfg).planned; !attrsOf(got)["sync_status"].IsKnown() {
		t.Fatal("seuil égal en float64 : aucune mise à jour ne doit être planifiée")
	}
	// Un vrai changement de seuil reste planifié.
	cfg2 := ruleConfig(h, map[string]tftypes.Value{"threshold": tftypes.NewValue(tftypes.Number, 0.06)})
	if got := h.plan2227(fromDisk, cfg2).planned; attrsOf(got)["sync_status"].IsKnown() {
		t.Fatal("un seuil changé doit être planifié")
	}
}

// ── revue n°3 de #2269 ──────────────────────────────────────────────────────

// B1 : une requête en heredoc (`<<-EOT … EOT`) finit par un saut de ligne que
// l'API retire. L'apply ne doit pas échouer (« inconsistent result »), et
// aucun diff ne doit suivre ; un vrai changement de requête reste vu.
func TestMonitorAlertRuleHeredocQuery_2227(t *testing.T) {
	fastSync(t)
	api := newMonitorAPI()
	ts := httptest.NewServer(api)
	defer ts.Close()
	h := newHarness117(t, ts.URL, ruleType)
	q := "max by (ccp_resource_name) (\n  ccp_resource_cpu_utilization{ccp_resource_type=\"vm\"}\n)\n"
	cfg := ruleConfig(h, map[string]tftypes.Value{"name": str117("  CPU des VM\n"), "query": str117(q)})
	st := h.cycle(h.nullState(), cfg)
	if got := strOf(attrsOf(st)["query"]); got != q {
		t.Fatalf("la requête configurée doit rester dans l'état, lu %q", got)
	}
	if got := api.rules["rule-1"]["query"]; got != strings.TrimSpace(q) {
		t.Fatalf("l'API simulée doit nettoyer la requête, stockée %q", got)
	}
	// Mise à jour : même heredoc, autre seuil.
	h.cycle(st, ruleConfig(h, map[string]tftypes.Value{"name": str117("  CPU des VM\n"), "query": str117(q),
		"threshold": tftypes.NewValue(tftypes.Number, 0.8)}))
	// Requête changée hors Terraform : dérive vue.
	api.mu.Lock()
	api.rules["rule-1"]["query"] = "autre"
	api.mu.Unlock()
	if got := strOf(attrsOf(h.read(st))["query"]); got != "autre" {
		t.Fatalf("une requête changée hors Terraform doit être lue, lu %q", got)
	}
}

// B1 : nom du groupe et adresse e-mail avec espaces en bord (et majuscules).
func TestMonitorActionGroupTrimmedValues_2227(t *testing.T) {
	api := newMonitorAPI()
	ts := httptest.NewServer(api)
	defer ts.Close()
	h := newHarness117(t, ts.URL, agType)
	cfg := h.cfg2227(map[string]tftypes.Value{
		"workspace_id": str117(ws2227),
		"name":         str117(" Astreinte\n"),
		"receivers": h.receivers(
			map[string]string{"type": "email", "address": "  Ops@Exemple.fr\n"},
			map[string]string{"type": "webhook", "url": "https://hooks.exemple.fr/x"},
		),
	})
	st := h.cycle(h.nullState(), cfg)
	if got := strOf(attrsOf(st)["name"]); got != " Astreinte\n" {
		t.Fatalf("name = %q", got)
	}
	if got := strOf(receiverAt(t, st, 0)["address"]); got != "  Ops@Exemple.fr\n" {
		t.Fatalf("address = %q", got)
	}
	api.mu.Lock()
	api.groups["ag-1"]["name"] = "Autre"
	api.mu.Unlock()
	if got := strOf(attrsOf(h.read(st))["name"]); got != "Autre" {
		t.Fatalf("un nom changé hors Terraform doit être lu, lu %q", got)
	}
}

// NB2 : une ressource supprimée hors Terraform sort de l'état au refresh, et
// sa suppression tolère le 404.
func TestMonitorAlertsGoneOutsideTerraform_2227(t *testing.T) {
	fastSync(t)
	api := newMonitorAPI()
	ts := httptest.NewServer(api)
	defer ts.Close()

	hg := newHarness117(t, ts.URL, agType)
	gst := createAG(t, hg, agConfig(hg, "n", "https://hooks.exemple.fr/x"))
	hr := newHarness117(t, ts.URL, ruleType)
	rcfg := ruleConfig(hr, nil)
	p := hr.plan2227(hr.nullState(), rcfg)
	rst, diags := hr.applyDiags(hr.nullState(), p.planned, rcfg)
	hr.fail("apply", diags)

	api.mu.Lock()
	delete(api.groups, "ag-1")
	delete(api.rules, "rule-2")
	api.mu.Unlock()
	if got := hg.read(gst); !got.IsNull() {
		t.Errorf("groupe disparu : doit sortir de l'état au refresh, lu %v", got)
	}
	if got := hr.read(rst); !got.IsNull() {
		t.Errorf("règle disparue : doit sortir de l'état au refresh, lu %v", got)
	}
	_, diags = hg.applyDiags(gst, hg.nullState(), hg.nullState())
	hg.fail("delete groupe 404", diags)
	_, diags = hr.applyDiags(rst, hr.nullState(), hr.nullState())
	hr.fail("delete règle 404", diags)
}

// nit 6 : longueurs comptées en caractères, comme l'API (100 « é » = 200
// octets acceptés, 101 refusés).
func TestMonitorAlertsLengthInCharacters_2227(t *testing.T) {
	hg := newHarness117(t, "http://127.0.0.1:1", agType)
	hr := newHarness117(t, "http://127.0.0.1:1", ruleType)
	cent := strings.Repeat("é", 100)
	if d := validateDiags(hg, agConfig(hg, cent, "https://hooks.exemple.fr/x")); len(d) != 0 {
		t.Errorf("groupe : 100 caractères accentués refusés : %v", d)
	}
	if d := validateDiags(hg, agConfig(hg, cent+"é", "https://hooks.exemple.fr/x")); len(d) == 0 {
		t.Error("groupe : 101 caractères acceptés")
	}
	for _, c := range []struct {
		attr string
		n    int
	}{{"name", 100}, {"description", 1000}, {"query", 4096}} {
		v := strings.Repeat("é", c.n)
		if d := validateDiags(hr, ruleConfig(hr, map[string]tftypes.Value{c.attr: str117(v)})); len(d) != 0 {
			t.Errorf("règle : %s de %d caractères accentués refusé : %v", c.attr, c.n, d)
		}
		if d := validateDiags(hr, ruleConfig(hr, map[string]tftypes.Value{c.attr: str117(v + "é")})); len(d) == 0 {
			t.Errorf("règle : %s de %d caractères accepté", c.attr, c.n+1)
		}
	}
	if d := validateDiags(hr, ruleConfig(hr, map[string]tftypes.Value{"labels": strMap(map[string]string{"equipe": strings.Repeat("é", 256)})})); len(d) != 0 {
		t.Errorf("règle : valeur de label de 256 caractères accentués refusée : %v", d)
	}
}

// ── revue n°4 de #2269 ──────────────────────────────────────────────────────

// nit 5 : l'adresse changée hors Terraform (autre boîte, pas seulement la
// casse ou les espaces) apparaît au refresh.
func TestMonitorActionGroupAddressDrift_2227(t *testing.T) {
	api := newMonitorAPI()
	ts := httptest.NewServer(api)
	defer ts.Close()
	h := newHarness117(t, ts.URL, agType)
	cfg := agConfig(h, "Astreinte", "https://hooks.exemple.fr/x")
	st := h.read(createAG(t, h, cfg))
	if got := strOf(receiverAt(t, st, 0)["address"]); got != "ops@exemple.fr" {
		t.Fatalf("address = %q", got)
	}
	api.mu.Lock()
	api.groups["ag-1"]["receivers"].([]any)[0].(map[string]any)["address"] = "dev@exemple.fr"
	api.mu.Unlock()
	drifted := h.read(st)
	if got := strOf(receiverAt(t, drifted, 0)["address"]); got != "dev@exemple.fr" {
		t.Fatalf("adresse changée hors Terraform : dev@exemple.fr attendue au refresh, lu %q", got)
	}
	if p := h.plan2227(drifted, cfg); p.planned.Equal(drifted) {
		t.Fatal("la dérive d'adresse doit produire un plan de mise à jour")
	}
}

// nit 6 : import d'une règle dont la requête est en heredoc. Terraform
// impose qu'un attribut non calculé soit planifié égal à la configuration :
// juste après l'import, l'état tient la requête nettoyée lue de l'API, et
// une configuration qui n'en diffère que par les espaces planifie UNE mise à
// jour de `query` seule. L'apply renvoie le même texte, l'état garde la
// valeur configurée (égalité sémantique) et plus rien n'est planifié.
func TestMonitorAlertRuleImportHeredoc_2227(t *testing.T) {
	fastSync(t)
	api := newMonitorAPI()
	ts := httptest.NewServer(api)
	defer ts.Close()
	h := newHarness117(t, ts.URL, ruleType)
	q := "max by (ccp_resource_name) (\n  ccp_resource_cpu_utilization\n)\n"
	cfg := ruleConfig(h, map[string]tftypes.Value{"name": str117(" CPU des VM\n"), "query": str117(q)})
	h.cycle(h.nullState(), cfg)

	ir, err := h.srv.ImportResourceState(h.ctx, &tfprotov6.ImportResourceStateRequest{TypeName: ruleType, ID: "ws-1/rule-1"})
	if err != nil {
		t.Fatal(err)
	}
	h.fail("import", ir.Diagnostics)
	imported := h.read(h.dec(ir.ImportedResources[0].State))
	if got := strOf(attrsOf(imported)["query"]); got != strings.TrimSpace(q) {
		t.Fatalf("après import, l'état tient la requête de l'API : %q", got)
	}
	p := h.plan2227(imported, cfg)
	if p.replace {
		t.Fatal("aucun remplacement attendu après import")
	}
	// Valeurs connues qui changent : `query` et `name` seuls (les calculés
	// passent inconnus, comme à toute mise à jour).
	var changes []string
	pa, ia := attrsOf(p.planned), attrsOf(imported)
	for k, v := range pa {
		if v.IsKnown() && !v.Equal(ia[k]) {
			changes = append(changes, k)
		}
	}
	sort.Strings(changes)
	if strings.Join(changes, ",") != "name,query" {
		t.Errorf("seuls name et query doivent changer après import, vu %v", changes)
	}
	after := h.cycle(imported, cfg)
	if got := strOf(attrsOf(after)["query"]); got != q {
		t.Fatalf("après l'apply, la requête configurée doit être dans l'état : %q", got)
	}
	if got := api.rules["rule-1"]["query"]; got != strings.TrimSpace(q) {
		t.Fatalf("l'API garde la requête nettoyée : %q", got)
	}
}

// nit 6 : l'égalité sémantique ne porte QUE sur les espaces en bord.
func TestTrimmedStringSemanticEquals_2227(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		a, b string
		eq   bool
	}{
		{"q\n", "q", true}, {"  q ", "q", true}, {"q", "q\n", true},
		{"a  b", "a b", false}, {"q", "Q", false}, {"q", "r", false},
	} {
		got, d := trimmedstring.NewValue(c.a).StringSemanticEquals(ctx, trimmedstring.NewValue(c.b))
		if d.HasError() || got != c.eq {
			t.Errorf("%q ≈ %q : %v attendu, reçu %v", c.a, c.b, c.eq, got)
		}
	}
}
