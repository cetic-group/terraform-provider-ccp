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

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// cetic-cloud-platform#2291 — `ccp_monitor_probe` à travers le vrai serveur du
// provider, contre une API simulée qui suit app/api/v1/monitor_sondes.py :
// champ inconnu refusé (422), adresse normalisée, PATCH sans null, pas de GET
// unitaire, testeur créé après coup.

const (
	probeType = "ccp_monitor_probe"
	probeWS   = "aaaaaaaa-0000-0000-0000-000000000001"
	probeVPC  = "cccccccc-0000-0000-0000-000000000001"
)

var probeComputed = []string{"id", "kind", "interval_seconds", "enabled", "scope", "normalized_target",
	"tester_status", "tester_ips", "created_at"}

type fakeProbeAPI struct {
	mu      sync.Mutex
	t       *testing.T
	probes  []map[string]any
	posts   []map[string]any
	patches []map[string]any
	n       int
	wsGone  bool
	// ancienne : API d'avant #2291, qui ne connaît ni ne rend les champs privés.
	ancienne    bool
	refus       func(method string) (int, any)
	testeurPret bool
}

func normaliseCible(kind, s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if kind == "http" {
		s = strings.Replace(s, ":443", "", 1)
		if strings.Count(s, "/") == 2 {
			s += "/"
		}
	}
	return s
}

func (f *fakeProbeAPI) rendu(p map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range p {
		out[k] = v
	}
	if f.ancienne {
		for _, k := range []string{"scope", "vpc_id"} {
			delete(out, k)
		}
		return out
	}
	out["tester_status"], out["tester_ips"] = nil, []string{}
	if p["scope"] == "private" {
		out["tester_status"] = "creating"
		if f.testeurPret {
			out["tester_status"], out["tester_ips"] = "active", []string{"10.0.1.250", "10.0.2.250"}
		}
	}
	return out
}

func (f *fakeProbeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	reply := func(code int, body any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		if body != nil {
			_ = json.NewEncoder(w).Encode(body)
		}
	}
	base := "/v1/monitor/workspaces/" + probeWS + "/probes"
	if f.wsGone || !strings.HasPrefix(r.URL.Path, base) {
		reply(404, map[string]any{"detail": "Espace introuvable."})
		return
	}
	if f.refus != nil {
		if code, body := f.refus(r.Method); code != 0 {
			reply(code, body)
			return
		}
	}
	var req map[string]any
	_ = json.NewDecoder(r.Body).Decode(&req)
	permis := map[string][]string{
		http.MethodPost:  {"name", "kind", "target", "interval_seconds"},
		http.MethodPatch: {"name", "target", "interval_seconds", "enabled"},
	}[r.Method]
	if r.Method == http.MethodPost && !f.ancienne {
		permis = append(permis, "scope", "vpc_id")
	}
	for k, v := range req {
		if v == nil || !strings.Contains(" "+strings.Join(permis, " ")+" ", " "+k+" ") {
			f.t.Errorf("%s : champ %s=%v refusé par l'API", r.Method, k, v)
			reply(422, map[string]any{"detail": "champ refusé"})
			return
		}
	}
	id := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, base), "/")
	switch r.Method {
	case http.MethodGet:
		out := []map[string]any{}
		for _, p := range f.probes {
			out = append(out, f.rendu(p))
		}
		reply(200, out)
		return
	case http.MethodPost:
		f.posts = append(f.posts, req)
		f.n++
		p := map[string]any{"id": fmt.Sprintf("bbbbbbbb-0000-0000-0000-%012d", f.n),
			"name": strings.TrimSpace(req["name"].(string)), "kind": req["kind"],
			"target":           normaliseCible(req["kind"].(string), req["target"].(string)),
			"interval_seconds": req["interval_seconds"], "enabled": true, "last_ok": nil, "last_error": nil,
			"created_at": "2026-12-10T10:00:00Z", "scope": "public", "vpc_id": nil}
		if req["scope"] == "private" {
			p["scope"], p["vpc_id"] = "private", strings.ToLower(req["vpc_id"].(string))
		}
		f.probes = append(f.probes, p)
		reply(201, f.rendu(p))
		return
	}
	for i, p := range f.probes {
		if p["id"] != id {
			continue
		}
		if r.Method == http.MethodDelete {
			f.probes = append(f.probes[:i], f.probes[i+1:]...)
			reply(204, nil)
			return
		}
		f.patches = append(f.patches, req)
		for k, v := range req {
			if k == "target" {
				v = normaliseCible(p["kind"].(string), v.(string))
			}
			if k == "name" {
				v = strings.TrimSpace(v.(string))
			}
			p[k] = v
		}
		reply(200, f.rendu(p))
		return
	}
	reply(404, map[string]any{"detail": "Adresse surveillée introuvable."})
}

func newProbeTest(t *testing.T) (*fakeProbeAPI, *monHarness, tftypes.Value) {
	t.Helper()
	api := &fakeProbeAPI{t: t}
	ts := httptest.NewServer(api)
	t.Cleanup(ts.Close)
	h := newMonHarness(t, ts.URL, probeType, probeComputed...)
	return api, h, tftypes.NewValue(h.typ, nil)
}

func probeStr(s string) tftypes.Value { return tftypes.NewValue(tftypes.String, s) }

// cfg ci-dessous : les valeurs par défaut sont posées par le provider.
func probePrivee(extra map[string]any) map[string]any {
	m := map[string]any{"workspace_id": probeWS, "name": "base", "kind": "tcp", "target": "10.0.1.12:5432",
		"scope": "private", "vpc_id": probeVPC}
	for k, v := range extra {
		if v == nil {
			delete(m, k)
		} else {
			m[k] = v
		}
	}
	return m
}

// Sans `scope`, la requête est celle d'avant #2291 — y compris face à une API
// qui ne connaît pas encore les adresses privées.
func TestMonitorProbePublique(t *testing.T) {
	for _, ancienne := range []bool{true, false} {
		api, h, null := newProbeTest(t)
		api.ancienne = ancienne
		cfg := h.cfg(map[string]any{"workspace_id": probeWS, "name": " site ", "target": "https://WWW.exemple.fr:443"})
		planned, _ := h.plan(null, cfg)
		state := h.apply(null, planned, cfg)
		want := map[string]any{"name": " site ", "kind": "http", "target": "https://WWW.exemple.fr:443", "interval_seconds": float64(60)}
		if len(api.posts) != 1 || !reflect.DeepEqual(api.posts[0], want) {
			t.Fatalf("POST : %v attendu, reçu %v", want, api.posts)
		}
		state = h.assertNoDiff("création", state, cfg)
		for k, v := range map[string]string{"scope": "public", "target": "https://WWW.exemple.fr:443", "normalized_target": "https://www.exemple.fr/"} {
			if !vpcAttr(state, k).Equal(probeStr(v)) {
				t.Errorf("%s : %q attendu, reçu %v", k, v, vpcAttr(state, k))
			}
		}
		if !vpcAttr(state, "vpc_id").IsNull() || !vpcAttr(state, "tester_status").IsNull() {
			t.Errorf("adresse publique : vpc_id et tester_status nuls attendus, reçu %v", state)
		}
	}
}

func TestMonitorProbePrivee(t *testing.T) {
	api, h, null := newProbeTest(t)
	cfg := h.cfg(probePrivee(map[string]any{"vpc_id": strings.ToUpper(probeVPC)}))
	planned, _ := h.plan(null, cfg)
	state := h.apply(null, planned, cfg)
	if api.posts[0]["scope"] != "private" || !strings.EqualFold(api.posts[0]["vpc_id"].(string), probeVPC) {
		t.Fatalf("POST privé : scope et vpc_id attendus, reçu %v", api.posts[0])
	}
	if !vpcAttr(state, "tester_status").Equal(probeStr("creating")) {
		t.Errorf("tester_status : %v", vpcAttr(state, "tester_status"))
	}
	// Le testeur arrive après coup : le refresh suit, sans diff.
	api.mu.Lock()
	api.testeurPret = true
	api.mu.Unlock()
	state = h.assertNoDiff("testeur prêt", state, cfg)
	var ips []tftypes.Value
	_ = vpcAttr(state, "tester_ips").As(&ips)
	if len(ips) != 2 || !ips[0].Equal(probeStr("10.0.1.250")) {
		t.Errorf("tester_ips : %v", ips)
	}

	// Renommer, changer d'adresse, de fréquence, mettre en pause : seuls les
	// champs changés partent.
	for _, tc := range []struct {
		champ string
		val   any
		want  any
	}{{"name", "pg", "pg"}, {"target", "10.0.1.13:5432", "10.0.1.13:5432"},
		{"interval_seconds", int64(300), float64(300)}, {"enabled", false, false}, {"enabled", true, true}} {
		m := probePrivee(map[string]any{"vpc_id": strings.ToUpper(probeVPC)})
		m[tc.champ] = tc.val
		// Les autres champs reprennent l'état courant.
		for _, k := range []string{"name", "target"} {
			if k != tc.champ {
				var s string
				_ = vpcAttr(state, k).As(&s)
				m[k] = s
			}
		}
		if tc.champ != "interval_seconds" && vpcAttr(state, "interval_seconds").Equal(tftypes.NewValue(tftypes.Number, 300)) {
			m["interval_seconds"] = int64(300)
		}
		cfg = h.cfg(m)
		planned, r := h.plan(state, cfg)
		if len(r.RequiresReplace) != 0 {
			t.Fatalf("%s : modification en place attendue", tc.champ)
		}
		state = h.apply(state, planned, cfg)
		if got := api.patches[len(api.patches)-1]; !reflect.DeepEqual(got, map[string]any{tc.champ: tc.want}) {
			t.Errorf("PATCH %s : reçu %v", tc.champ, got)
		}
		state = h.assertNoDiff(tc.champ, state, cfg)
	}
	// Retirer un champ facultatif revient à son défaut.
	m := probePrivee(map[string]any{"name": "pg", "target": "10.0.1.13:5432"})
	cfg = h.cfg(m)
	planned, _ = h.plan(state, cfg)
	state = h.apply(state, planned, cfg)
	if got := api.patches[len(api.patches)-1]; !reflect.DeepEqual(got, map[string]any{"interval_seconds": float64(60)}) {
		t.Errorf("retour au défaut : reçu %v", got)
	}

	// Ce que l'API ne sait pas changer remplace ; l'espace aussi.
	for _, extra := range []map[string]any{
		{"vpc_id": "cccccccc-0000-0000-0000-000000000002"}, {"scope": "public", "vpc_id": nil},
		{"kind": "http"}, {"workspace_id": "aaaaaaaa-0000-0000-0000-000000000002"},
	} {
		// Chaque champ changé, seul, suffit : `scope` ne compte pas sur `vpc_id`.
		_, r := h.plan(state, h.cfg(probePrivee(extra)))
		for k := range extra {
			if !strings.Contains(fmt.Sprint(r.RequiresReplace), `"`+k+`"`) {
				t.Errorf("%v : remplacement dû à %s attendu, reçu %v", extra, k, r.RequiresReplace)
			}
		}
	}

	h.fail("destroy", h.applyResp(state, null, null).Diagnostics)
	h.fail("destroy (404)", h.applyResp(state, null, null).Diagnostics)
	if len(api.probes) != 0 {
		t.Errorf("destroy : reste %v", api.probes)
	}
}

func TestMonitorProbeCreeeEnPause(t *testing.T) {
	api, h, null := newProbeTest(t)
	cfg := h.cfg(probePrivee(map[string]any{"enabled": false}))
	planned, _ := h.plan(null, cfg)
	state := h.apply(null, planned, cfg)
	if len(api.patches) != 1 || api.patches[0]["enabled"] != false {
		t.Errorf("pause attendue après la création, reçu %v", api.patches)
	}
	h.assertNoDiff("pause", state, cfg)

	// Pause refusée : l'adresse créée reste dans l'état.
	api.refus = func(m string) (int, any) {
		if m == http.MethodPatch {
			return 500, map[string]any{"detail": "erreur"}
		}
		return 0, nil
	}
	r := h.applyResp(null, planned, cfg)
	if !diagContains(r.Diagnostics, "could not be paused") || h.dec(r.NewState).IsNull() {
		t.Errorf("erreur et état attendus, reçu %v", r.Diagnostics)
	}
}

func TestMonitorProbeDerive(t *testing.T) {
	api, h, null := newProbeTest(t)
	cfg := h.cfg(map[string]any{"workspace_id": probeWS, "name": "site", "target": "https://exemple.fr"})
	planned, _ := h.plan(null, cfg)
	state := h.apply(null, planned, cfg)
	api.mu.Lock()
	api.probes[0]["target"] = "https://autre.fr/"
	api.mu.Unlock()
	got := h.read(state)
	if !vpcAttr(got, "target").Equal(probeStr("https://autre.fr/")) {
		t.Errorf("adresse changée hors Terraform non vue : %v", vpcAttr(got, "target"))
	}
	planned, _ = h.plan(got, cfg)
	h.assertNoDiff("retour", h.apply(got, planned, cfg), cfg)

	api.mu.Lock()
	saved := api.probes
	api.probes = nil
	api.mu.Unlock()
	if !h.read(state).IsNull() {
		t.Error("adresse supprimée hors Terraform : état nul attendu")
	}
	api.mu.Lock()
	api.probes, api.wsGone = saved, true
	api.mu.Unlock()
	if !h.read(state).IsNull() {
		t.Error("espace supprimé : état nul attendu")
	}
}

func TestMonitorProbeImport(t *testing.T) {
	api, h, _ := newProbeTest(t)
	api.testeurPret = true
	api.probes = []map[string]any{{"id": "bbbbbbbb-0000-0000-0000-000000000009", "name": "base", "kind": "tcp",
		"target": "10.0.1.12:5432", "interval_seconds": 300, "enabled": false, "created_at": "2026-12-10T10:00:00Z",
		"scope": "private", "vpc_id": probeVPC}}
	ir, err := h.srv.ImportResourceState(h.ctx, &tfprotov6.ImportResourceStateRequest{TypeName: probeType,
		ID: strings.ToUpper(probeWS + "/bbbbbbbb-0000-0000-0000-000000000009")})
	if err != nil {
		t.Fatal(err)
	}
	h.fail("import", ir.Diagnostics)
	imported := h.read(h.dec(ir.ImportedResources[0].State))
	if imported.IsNull() {
		t.Fatal("import : adresse introuvable")
	}
	h.assertNoDiff("import", imported, h.cfg(probePrivee(map[string]any{"interval_seconds": int64(300), "enabled": false})))
	// API d'avant #2291 : une adresse importée sans portée est publique.
	api.mu.Lock()
	api.ancienne = true
	api.mu.Unlock()
	if got := h.read(h.dec(ir.ImportedResources[0].State)); !vpcAttr(got, "scope").Equal(probeStr("public")) {
		t.Errorf("import sans portée : public attendu, reçu %v", vpcAttr(got, "scope"))
	}
	for _, id := range []string{"x", "/x", "x/"} {
		bad, _ := h.srv.ImportResourceState(h.ctx, &tfprotov6.ImportResourceStateRequest{TypeName: probeType, ID: id})
		if len(bad.Diagnostics) == 0 {
			t.Errorf("import %q : erreur attendue", id)
		}
	}
}

func TestMonitorProbeMessagesAPI(t *testing.T) {
	for _, tc := range []struct {
		code   int
		detail any
		msg    string
	}{
		{404, "VPC introuvable.", "VPC introuvable."},
		{402, map[string]any{"code": "payment_method_required", "message": "Ajoutez une carte bancaire.", "action_url": "https://x"},
			"Ajoutez une carte bancaire."},
		{409, map[string]any{"code": "monitor_private_no_dns", "message": "Ce VPC n'a pas de DNS privé actif. Saisissez une adresse IP et un port."},
			"Ce VPC n'a pas de DNS privé actif. Saisissez une adresse IP et un port."},
		{422, map[string]any{"code": "monitor_private_outside_vpc", "message": "Cette adresse n'appartient à aucun VNet du VPC."},
			"Cette adresse n'appartient à aucun VNet du VPC."},
	} {
		api, h, null := newProbeTest(t)
		api.refus = func(string) (int, any) { return tc.code, map[string]any{"detail": tc.detail} }
		cfg := h.cfg(probePrivee(nil))
		planned, _ := h.plan(null, cfg)
		if r := h.applyResp(null, planned, cfg); !diagContains(r.Diagnostics, tc.msg) {
			t.Errorf("%d : %q attendu, reçu %v", tc.code, tc.msg, r.Diagnostics)
		}
	}
}

func TestMonitorProbeValidation(t *testing.T) {
	_, h, _ := newProbeTest(t)
	for _, tc := range []struct {
		extra map[string]any
		msg   string // vide : accepté
	}{
		{nil, ""},
		{map[string]any{"vpc_id": tftypes.UnknownValue}, ""},
		{map[string]any{"vpc_id": nil, "scope": tftypes.UnknownValue}, ""},
		{map[string]any{"scope": tftypes.UnknownValue}, ""},
		{map[string]any{"scope": nil, "vpc_id": nil}, ""},
		{map[string]any{"vpc_id": nil}, "set vpc_id"},
		{map[string]any{"scope": nil}, `set scope = "private"`},
		{map[string]any{"scope": "public"}, `set scope = "private"`},
		{map[string]any{"vpc_id": "prod"}, "must be a UUID"},
		{map[string]any{"interval_seconds": int64(120)}, "interval_seconds"},
		{map[string]any{"kind": "icmp"}, "kind"},
		{map[string]any{"name": ""}, "name"},
		{map[string]any{"name": strings.Repeat("n", 101)}, "name"},
		{map[string]any{"name": strings.Repeat("é", 100)}, ""},
		{map[string]any{"target": ""}, "target"},
		{map[string]any{"target": strings.Repeat("t", 501)}, "target"},
		{map[string]any{"target": strings.Repeat("t", 500)}, ""},
	} {
		v, err := h.srv.ValidateResourceConfig(h.ctx, &tfprotov6.ValidateResourceConfigRequest{TypeName: probeType,
			Config: h.enc(h.cfg(probePrivee(tc.extra)))})
		if err != nil {
			t.Fatal(err)
		}
		if tc.msg == "" && len(v.Diagnostics) != 0 {
			t.Errorf("%v : accepté attendu, reçu %v", tc.extra, v.Diagnostics[0])
		}
		if tc.msg != "" && !diagContains(v.Diagnostics, tc.msg) {
			t.Errorf("%v : %q attendu, reçu %v", tc.extra, tc.msg, v.Diagnostics)
		}
	}
}

// Revue du lot 4 (N1) : renommer ne rend inconnus ni les adresses du testeur
// (un `for_each` dessus casserait le plan), ni l'adresse normalisée ; et l'apply
// tient ce plan même si le testeur change d'état entre-temps.
func TestMonitorProbeModificationGardeLeTesteur(t *testing.T) {
	api, h, null := newProbeTest(t)
	api.testeurPret = true
	cfg := h.cfg(probePrivee(nil))
	planned, _ := h.plan(null, cfg)
	if vpcAttr(planned, "tester_ips").IsKnown() {
		t.Error("création : tester_ips inconnu attendu")
	}
	state := h.read(h.apply(null, planned, cfg))

	cfg = h.cfg(probePrivee(map[string]any{"name": "pg"}))
	planned, _ = h.plan(state, cfg)
	for _, k := range []string{"tester_status", "tester_ips", "normalized_target"} {
		if !vpcAttr(planned, k).Equal(vpcAttr(state, k)) {
			t.Errorf("renommage : %s inchangé au plan attendu, reçu %v", k, vpcAttr(planned, k))
		}
	}
	api.testeurPret = false // le testeur est recréé entre le plan et l'apply
	renommee := h.apply(state, planned, cfg)
	var ips []tftypes.Value
	_ = vpcAttr(h.read(renommee), "tester_ips").As(&ips)
	if len(ips) != 0 || !vpcAttr(h.read(renommee), "tester_status").Equal(probeStr("creating")) {
		t.Error("le refresh suit le testeur")
	}

	cfg = h.cfg(probePrivee(map[string]any{"name": "pg", "target": "10.0.1.99:5432"}))
	planned, _ = h.plan(renommee, cfg)
	if vpcAttr(planned, "normalized_target").IsKnown() || !vpcAttr(planned, "tester_ips").IsKnown() {
		t.Error("nouvelle adresse : normalized_target inconnu, tester_ips connu attendus")
	}
	state = h.apply(renommee, planned, cfg)
	if !vpcAttr(state, "normalized_target").Equal(probeStr("10.0.1.99:5432")) {
		t.Errorf("normalized_target : %v", vpcAttr(state, "normalized_target"))
	}

	// Remplacement : un autre VPC, un autre testeur. Terraform planifie la
	// création sans état antérieur.
	planned, _ = h.plan(null, h.cfg(probePrivee(map[string]any{"vpc_id": "cccccccc-0000-0000-0000-000000000002"})))
	if vpcAttr(planned, "tester_ips").IsKnown() {
		t.Error("remplacement : tester_ips inconnu attendu")
	}
}

// (M1) Adresse changée hors Terraform, puis autre champ appliqué sans
// rafraîchir : la dérive reste visible au refresh suivant.
func TestMonitorProbeDeriveNonMasquee(t *testing.T) {
	api, h, null := newProbeTest(t)
	cfg := h.cfg(probePrivee(nil))
	planned, _ := h.plan(null, cfg)
	state := h.apply(null, planned, cfg)
	api.mu.Lock()
	api.probes[0]["target"] = "10.0.1.99:5432"
	api.mu.Unlock()
	cfg = h.cfg(probePrivee(map[string]any{"name": "pg"}))
	planned, _ = h.plan(state, cfg)
	state = h.read(h.apply(state, planned, cfg))
	if !vpcAttr(state, "target").Equal(probeStr("10.0.1.99:5432")) {
		t.Errorf("dérive masquée : %v", vpcAttr(state, "target"))
	}
	planned, _ = h.plan(state, cfg)
	h.assertNoDiff("retour", h.apply(state, planned, cfg), cfg)
}

// (N3) Retour arrière de l'API : la réponse ne dit plus rien de la portée,
// une adresse privée n'est pas remplacée pour autant.
func TestMonitorProbeRetourArriereAPI(t *testing.T) {
	api, h, null := newProbeTest(t)
	cfg := h.cfg(probePrivee(nil))
	planned, _ := h.plan(null, cfg)
	state := h.apply(null, planned, cfg)
	api.mu.Lock()
	api.ancienne = true
	api.mu.Unlock()
	state = h.read(state)
	planned, r := h.plan(state, cfg)
	if len(r.RequiresReplace) != 0 || !planned.Equal(state) {
		t.Errorf("plan vide attendu, reçu remplacement %v", r.RequiresReplace)
	}
	if !vpcAttr(state, "scope").Equal(probeStr("private")) || !vpcAttr(state, "vpc_id").Equal(probeStr(probeVPC)) {
		t.Errorf("scope et vpc_id de l'état attendus, reçu %v", state)
	}
}

// (M5) Une panne de l'API n'est pas une disparition, et une suppression
// refusée n'est pas un succès. La casse d'un UUID ne remplace rien.
func TestMonitorProbePannes(t *testing.T) {
	api, h, null := newProbeTest(t)
	cfg := h.cfg(probePrivee(nil))
	planned, _ := h.plan(null, cfg)
	state := h.apply(null, planned, cfg)

	cfgMaj := h.cfg(probePrivee(map[string]any{"vpc_id": strings.ToUpper(probeVPC), "workspace_id": strings.ToUpper(probeWS)}))
	planned, r := h.plan(state, cfgMaj)
	if len(r.RequiresReplace) != 0 {
		t.Errorf("casse d'un UUID : remplacement planifié %v", r.RequiresReplace)
	}
	h.apply(state, planned, cfgMaj)

	for _, code := range []int{500, 403} {
		api.refus = func(string) (int, any) { return code, map[string]any{"detail": "panne"} }
		rr, err := h.srv.ReadResource(h.ctx, &tfprotov6.ReadResourceRequest{TypeName: probeType, CurrentState: h.enc(state)})
		if err != nil {
			t.Fatal(err)
		}
		if !diagContains(rr.Diagnostics, "panne") {
			t.Errorf("lecture en %d : erreur attendue", code)
		}
		if rr.NewState != nil && h.dec(rr.NewState).IsNull() {
			t.Errorf("lecture en %d : l'adresse sort de l'état", code)
		}
		dr := h.applyResp(state, null, null)
		if !diagContains(dr.Diagnostics, "panne") || h.dec(dr.NewState).IsNull() {
			t.Errorf("suppression en %d : erreur et état gardé attendus", code)
		}
	}
}
