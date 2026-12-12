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

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// cetic-cloud-platform#2223 — `ccp_monitor_ingestion_key` à travers le vrai
// serveur du provider, contre une API simulée qui suit
// app/api/v1/monitor_workspaces.py : liste seule (révoquées comprises), jeton
// rendu à la création et au renouvellement seulement, révocation idempotente.

const (
	keyType = "ccp_monitor_ingestion_key"
	keyWS   = "aaaaaaaa-0000-0000-0000-00000000000a"
	keyID1  = "bbbbbbbb-0000-0000-0000-000000000001"
)

var keyComputed = []string{"id", "kind", "token", "prefix", "created_at", "rotated_at"}

type fakeKeyAPI struct {
	mu                sync.Mutex
	t                 *testing.T
	keys              []map[string]any
	posts             []map[string]any
	rotations, n, seq int
	// refus : réponse d'erreur forcée pour une méthode (code 0 : aucune).
	refus func(method string) (int, any)
}

func (f *fakeKeyAPI) set(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn()
}

// jeton pose un nouveau jeton sur k et le rend.
func (f *fakeKeyAPI) jeton(k map[string]any) string {
	f.seq++
	p := map[any]string{"ingest": "ccp_mon_", "read": "ccpq_"}[k["kind"]]
	tok := fmt.Sprintf("%s%08d%s", p, f.seq, strings.Repeat("x", 35))
	k["prefix"] = tok[:16]
	return tok
}

// renouveler est aussi le renouvellement fait hors de Terraform.
func (f *fakeKeyAPI) renouveler(k map[string]any) string {
	tok := f.jeton(k)
	k["rotated_at"] = fmt.Sprintf("2026-12-11T11:00:%02d.5Z", f.seq)
	return tok
}

func (f *fakeKeyAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	reply := func(code int, body any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		if body != nil {
			_ = json.NewEncoder(w).Encode(body)
		}
	}
	rendu := func(k map[string]any, token string) map[string]any {
		out := map[string]any{}
		for c, v := range k {
			out[c] = v
		}
		if token != "" {
			out["token"] = token
		}
		return out
	}
	if f.refus != nil {
		if code, body := f.refus(r.Method); code != 0 {
			reply(code, map[string]any{"detail": body})
			return
		}
	}
	base := "/v1/monitor/workspaces/" + keyWS + "/keys"
	// uuid.UUID() accepte la casse.
	p := strings.ToLower(r.URL.Path)
	if !strings.HasPrefix(p, base) {
		reply(404, map[string]any{"detail": "Espace introuvable."})
		return
	}
	id, action, _ := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(p, base), "/"), "/")
	switch {
	case id == "" && r.Method == http.MethodGet:
		out := []map[string]any{}
		for _, k := range f.keys {
			out = append(out, rendu(k, ""))
		}
		reply(200, out)
		return
	case id == "" && r.Method == http.MethodPost:
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		f.posts = append(f.posts, req)
		f.n++
		k := map[string]any{"id": fmt.Sprintf("bbbbbbbb-0000-0000-0000-%012d", f.n), "workspace_id": keyWS,
			"name": req["name"], "signals": req["signals"], "kind": req["kind"], "managed_by_ccp": false,
			"created_at": "2026-12-11T10:00:00.5Z", "rotated_at": nil, "revoked_at": nil, "last_used_at": nil}
		f.keys = append(f.keys, k)
		reply(201, rendu(k, f.jeton(k)))
		return
	}
	for _, k := range f.keys {
		if k["id"] != id {
			continue
		}
		switch {
		case r.Method == http.MethodPost && action == "rotate":
			if k["revoked_at"] != nil {
				reply(409, map[string]any{"detail": "Cette clé ne peut plus être renouvelée."})
				return
			}
			f.rotations++
			reply(200, rendu(k, f.renouveler(k)))
			return
		case r.Method == http.MethodDelete && action == "":
			k["revoked_at"] = "2026-12-11T12:00:00Z"
			reply(204, nil)
			return
		}
		f.t.Errorf("appel inattendu : %s %s", r.Method, r.URL.Path)
		reply(405, nil)
		return
	}
	reply(404, map[string]any{"detail": "Clé introuvable."})
}

func newKeyTest(t *testing.T) (*fakeKeyAPI, *monHarness, tftypes.Value) {
	t.Helper()
	api := &fakeKeyAPI{t: t}
	ts := httptest.NewServer(api)
	t.Cleanup(ts.Close)
	h := newMonHarness(t, ts.URL, keyType, keyComputed...)
	return api, h, tftypes.NewValue(h.typ, nil)
}

func keySignals(s ...string) []tftypes.Value {
	out := []tftypes.Value{}
	for _, v := range s {
		out = append(out, probeStr(v))
	}
	return out
}

func keyArgs(extra map[string]any) map[string]any {
	m := map[string]any{"workspace_id": keyWS, "name": "app", "signals": keySignals("traces", "logs")}
	for k, v := range extra {
		m[k] = v
	}
	return m
}

func keyGet(t *testing.T, v tftypes.Value, k string) string {
	t.Helper()
	var s *string
	if err := vpcAttr(v, k).As(&s); err != nil {
		t.Fatalf("%s : %v", k, err)
	}
	if s == nil {
		return "<null>"
	}
	return *s
}

// keyCreate applique une création et rend l'état.
func keyCreate(h *monHarness, null, cfg tftypes.Value) tftypes.Value {
	h.t.Helper()
	planned, _ := h.plan(null, cfg)
	return h.apply(null, planned, cfg)
}

func keyImport(t *testing.T, h *monHarness, id string) *tfprotov6.ImportResourceStateResponse {
	t.Helper()
	r, err := h.srv.ImportResourceState(h.ctx, &tfprotov6.ImportResourceStateRequest{TypeName: keyType, ID: id})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func keyRead(t *testing.T, h *monHarness, state tftypes.Value) *tfprotov6.ReadResourceResponse {
	t.Helper()
	r, err := h.srv.ReadResource(h.ctx, &tfprotov6.ReadResourceRequest{TypeName: keyType, CurrentState: h.enc(state)})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestMonitorKeyCycle(t *testing.T) {
	for kind, prefix := range map[string]string{"": "ccp_mon_", "ingest": "ccp_mon_", "read": "ccpq_"} {
		api, h, null := newKeyTest(t)
		extra := map[string]any{}
		if kind != "" {
			extra["kind"] = kind
		}
		cfg := h.cfg(keyArgs(extra))
		planned, _ := h.plan(null, cfg)
		if vpcAttr(planned, "token").IsKnown() {
			t.Error("création : jeton inconnu attendu au plan")
		}
		state := h.apply(null, planned, cfg)
		want := map[string]any{"name": "app", "kind": strings.TrimSpace(keyGet(t, state, "kind")), "signals": api.posts[0]["signals"]}
		if !reflect.DeepEqual(api.posts[0], want) || len(want["signals"].([]any)) != 2 {
			t.Errorf("POST : reçu %v", api.posts[0])
		}
		if kind != "" && api.posts[0]["kind"] != kind || kind == "" && api.posts[0]["kind"] != "ingest" {
			t.Errorf("kind %q : reçu %v", kind, api.posts[0]["kind"])
		}
		tok := keyGet(t, state, "token")
		if !strings.HasPrefix(tok, prefix) || tok[:16] != keyGet(t, state, "prefix") {
			t.Errorf("jeton %q, préfixe %q", tok, keyGet(t, state, "prefix"))
		}
		// La liste ne rend jamais le jeton : l'état le garde.
		state = h.assertNoDiff("création", state, cfg)
		if keyGet(t, state, "token") != tok {
			t.Error("le jeton doit rester dans l'état après un refresh")
		}

		h.fail("destroy", h.applyResp(state, null, null).Diagnostics)
		if api.keys[0]["revoked_at"] == nil {
			t.Error("destroy : révocation attendue")
		}
		h.fail("destroy (déjà révoquée)", h.applyResp(state, null, null).Diagnostics)
		api.set(func() { api.keys = nil })
		h.fail("destroy (404)", h.applyResp(state, null, null).Diagnostics)
	}
}

func TestMonitorKeyTokenSensible(t *testing.T) {
	_, h, _ := newKeyTest(t)
	sch, err := h.srv.GetProviderSchema(h.ctx, &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range sch.ResourceSchemas[keyType].Block.Attributes {
		if (a.Name == "token") != a.Sensitive {
			t.Errorf("%s : sensitive=%v", a.Name, a.Sensitive)
		}
	}
}

// Rien de ce qui n'est pas le jeton ne se change en place.
func TestMonitorKeyRemplacements(t *testing.T) {
	_, h, null := newKeyTest(t)
	state := keyCreate(h, null, h.cfg(keyArgs(nil)))
	for champ, v := range map[string]any{"name": "autre", "kind": "read",
		"signals": keySignals("logs"), "workspace_id": "aaaaaaaa-0000-0000-0000-00000000000b"} {
		_, r := h.plan(state, h.cfg(keyArgs(map[string]any{champ: v})))
		if len(r.RequiresReplace) != 1 || !strings.Contains(fmt.Sprint(r.RequiresReplace), `"`+champ+`"`) {
			t.Errorf("%s : remplacement attendu, reçu %v", champ, r.RequiresReplace)
		}
	}
	// L'ordre des signaux ne compte pas.
	h.assertNoDiff("ordre", state, h.cfg(keyArgs(map[string]any{"signals": keySignals("logs", "traces")})))
}

func TestMonitorKeyRenouvellement(t *testing.T) {
	api, h, null := newKeyTest(t)
	state := keyCreate(h, null, h.cfg(keyArgs(nil)))

	// Poser puis changer le déclencheur renouvelle en place.
	for i, v := range []string{"1", "2"} {
		cfg := h.cfg(keyArgs(map[string]any{"rotation_trigger": v}))
		planned, r := h.plan(state, cfg)
		if len(r.RequiresReplace) != 0 {
			t.Fatalf("renouvellement en place attendu, reçu %v", r.RequiresReplace)
		}
		for k, connu := range map[string]bool{"token": false, "prefix": false, "rotated_at": false,
			"id": true, "created_at": true, "kind": true} {
			if vpcAttr(planned, k).IsKnown() != connu {
				t.Errorf("plan du renouvellement : %s connu=%v attendu", k, connu)
			}
		}
		avant := keyGet(t, state, "token")
		state = h.apply(state, planned, cfg)
		if api.rotations != i+1 || keyGet(t, state, "token") == avant || keyGet(t, state, "id") != keyID1 {
			t.Errorf("renouvellement %s : %d appels, jeton %s", v, api.rotations, keyGet(t, state, "token"))
		}
		if keyGet(t, state, "token")[:16] != keyGet(t, state, "prefix") || keyGet(t, state, "rotated_at") == "<null>" {
			t.Error("préfixe et date du nouveau jeton attendus")
		}
		state = h.assertNoDiff("renouvellement "+v, state, cfg)
	}
	tok := keyGet(t, state, "token")

	// Déclencheur inconnu au plan qui retombe sur la même valeur : rien.
	cfg := h.cfg(keyArgs(map[string]any{"rotation_trigger": "2"}))
	planned, _ := h.plan(state, h.cfg(keyArgs(map[string]any{"rotation_trigger": tftypes.UnknownValue})))
	if vpcAttr(planned, "token").IsKnown() {
		t.Error("déclencheur inconnu : jeton inconnu attendu au plan")
	}
	var m map[string]tftypes.Value
	_ = planned.As(&m)
	m["rotation_trigger"] = probeStr("2")
	state = h.apply(state, tftypes.NewValue(h.typ, m), cfg)
	if api.rotations != 2 || keyGet(t, state, "token") != tok {
		t.Error("même valeur : pas de renouvellement attendu")
	}

	// Le retirer ne fait rien.
	cfg = h.cfg(keyArgs(nil))
	planned, _ = h.plan(state, cfg)
	if keyGet(t, planned, "token") != tok {
		t.Error("retrait : jeton inchangé attendu au plan")
	}
	state = h.assertNoDiff("retrait", h.apply(state, planned, cfg), cfg)
	if api.rotations != 2 || keyGet(t, state, "token") != tok {
		t.Error("retrait : pas de renouvellement attendu")
	}

	// Renouvellement refusé : erreur, jeton et déclencheur d'avant gardés ; un
	// nouvel apply réessaie.
	api.set(func() { api.refus = func(m string) (int, any) { return 503, "indisponible" } })
	cfg = h.cfg(keyArgs(map[string]any{"rotation_trigger": "3"}))
	planned, _ = h.plan(state, cfg)
	r := h.applyResp(state, planned, cfg)
	if !diagContains(r.Diagnostics, "indisponible") || !h.dec(r.NewState).Equal(state) {
		t.Errorf("erreur et état inchangé attendus, reçu %v", r.Diagnostics)
	}
	api.set(func() { api.refus = nil })
	planned, _ = h.plan(state, cfg)
	h.apply(state, planned, cfg)
	if api.rotations != 3 {
		t.Error("un nouvel apply doit réessayer")
	}
}

func TestMonitorKeyDerive(t *testing.T) {
	api, h, null := newKeyTest(t)
	cfg := h.cfg(keyArgs(nil))
	state := keyCreate(h, null, cfg)
	vivante := api.keys

	for nom, derive := range map[string]func(){
		"révoquée":  func() { api.keys[0]["revoked_at"] = "2026-12-11T12:00:00Z" },
		"supprimée": func() { api.keys = nil },
		"espace supprimé": func() {
			api.refus = func(string) (int, any) { return 404, "Espace introuvable." }
		},
	} {
		api.set(derive)
		if !h.read(state).IsNull() {
			t.Errorf("%s : état nul attendu", nom)
		}
		api.set(func() { api.keys, api.refus = vivante, nil; vivante[0]["revoked_at"] = nil })
	}
	h.assertNoDiff("clé de nouveau là", state, cfg)

	// Un champ immuable différent côté API remplace.
	api.set(func() { api.keys[0]["signals"] = []string{"logs"} })
	if _, r := h.plan(h.read(state), cfg); len(r.RequiresReplace) == 0 {
		t.Error("signaux changés : remplacement attendu")
	}
}

// Une clé que la liste ne montre pas encore (lecture en retard) reste dans
// l'état : son jeton ne se relit pas. Passé 5 min, ou révoquée, elle en sort.
func TestMonitorKeyCreationRecente(t *testing.T) {
	api, h, null := newKeyTest(t)
	state := keyCreate(h, null, h.cfg(keyArgs(nil)))
	cle := api.keys[0]
	for _, c := range []struct {
		nom    string
		age    time.Duration
		derive func()
		garde  bool
	}{
		{"absente, récente", time.Minute, func() { api.keys = nil }, true},
		{"espace 404, récente", time.Minute, func() { api.refus = func(string) (int, any) { return 404, "Espace introuvable." } }, true},
		{"absente, horloge en retard", -time.Minute, func() { api.keys = nil }, true},
		{"absente, ancienne", 6 * time.Minute, func() { api.keys = nil }, false},
		{"révoquée, récente", time.Minute, func() { cle["revoked_at"] = "2026-12-11T12:00:00Z" }, false},
	} {
		api.set(func() {
			cle["created_at"] = time.Now().Add(-c.age).UTC().Format(time.RFC3339Nano)
			cle["revoked_at"] = nil
			api.refus, api.keys = nil, []map[string]any{cle}
		})
		recente := h.read(state)
		api.set(c.derive)
		r := keyRead(t, h, recente)
		got := h.dec(r.NewState)
		if got.IsNull() == c.garde {
			t.Errorf("%s : gardée attendu %v", c.nom, c.garde)
			continue
		}
		if c.garde && (len(r.Diagnostics) != 1 || keyGet(t, got, "token") != keyGet(t, state, "token")) {
			t.Errorf("%s : jeton gardé et un avertissement attendus, reçu %v", c.nom, r.Diagnostics)
		}
	}
}

// La fenêtre de création récente se mesure sur l'horloge du poste (heure
// gardée dans l'état privé à la création), pas sur created_at du serveur : un
// écart d'horloge de 10 min ne doit pas faire perdre le jeton.
func TestMonitorKeyCreationRecenteHorlogeDecalee(t *testing.T) {
	api, h, null := newKeyTest(t)
	cfg := h.cfg(keyArgs(nil))
	planned, _ := h.plan(null, cfg)
	cree := h.applyResp(null, planned, cfg)
	h.fail("apply", cree.Diagnostics)
	if len(cree.Private) == 0 {
		t.Fatal("heure locale de création absente de l'état privé")
	}
	// L'horloge du serveur a 10 min de retard sur le poste : l'état reçoit ce created_at à la lecture.
	api.set(func() { api.keys[0]["created_at"] = time.Now().Add(-10 * time.Minute).UTC().Format(time.RFC3339Nano) })
	lu, err := h.srv.ReadResource(h.ctx, &tfprotov6.ReadResourceRequest{TypeName: keyType,
		CurrentState: cree.NewState, Private: cree.Private})
	if err != nil {
		t.Fatal(err)
	}
	h.fail("read", lu.Diagnostics)
	if keyGet(t, h.dec(lu.NewState), "created_at") == keyGet(t, h.dec(cree.NewState), "created_at") {
		t.Fatal("created_at décalé non repris par l'état")
	}
	api.set(func() { api.keys = nil }) // lecture en retard : la clé n'est pas encore listée
	for _, c := range []struct {
		nom   string
		priv  []byte
		garde bool
	}{
		{"créée par ce poste, serveur décalé", lu.Private, true},
		{"état sans heure locale (avant la correction)", nil, false},
	} {
		r, err := h.srv.ReadResource(h.ctx, &tfprotov6.ReadResourceRequest{TypeName: keyType,
			CurrentState: lu.NewState, Private: c.priv})
		if err != nil {
			t.Fatal(err)
		}
		if got := h.dec(r.NewState); got.IsNull() == c.garde {
			t.Errorf("%s : gardée attendu %v, diagnostics %v", c.nom, c.garde, r.Diagnostics)
		}
		if c.garde && string(r.Private) != string(lu.Private) {
			t.Errorf("%s : état privé perdu à la lecture", c.nom)
		}
	}
}

func TestMonitorKeyRenouveleeHorsTerraform(t *testing.T) {
	api, h, null := newKeyTest(t)
	cfg := h.cfg(keyArgs(map[string]any{"rotation_trigger": "1"}))
	state := keyCreate(h, null, cfg)
	api.set(func() { api.renouveler(api.keys[0]) })

	r := keyRead(t, h, state)
	if len(r.Diagnostics) != 1 || r.Diagnostics[0].Severity != tfprotov6.DiagnosticSeverityWarning {
		t.Errorf("avertissement attendu, reçu %v", r.Diagnostics)
	}
	got := h.dec(r.NewState)
	if keyGet(t, got, "token") != "<null>" || keyGet(t, got, "prefix") != api.keys[0]["prefix"] {
		t.Error("jeton mort : null attendu, avec le nouveau préfixe")
	}
	// Ni diff, ni nouvel avertissement, ni coupure de la clé en service.
	if r := keyRead(t, h, got); len(r.Diagnostics) != 0 {
		t.Errorf("second refresh : reçu %v", r.Diagnostics)
	}
	got = h.assertNoDiff("renouvelée ailleurs", got, cfg)
	cfg = h.cfg(keyArgs(map[string]any{"rotation_trigger": "2"}))
	planned, _ := h.plan(got, cfg)
	if state = h.apply(got, planned, cfg); keyGet(t, state, "token") == "<null>" {
		t.Error("nouveau jeton attendu")
	}

	// Lecture en retard sur un renouvellement de Terraform : le jeton, qu'on
	// ne reverra plus, n'est pas perdu.
	for _, vieux := range []any{nil, "2026-12-11T10:30:00Z"} {
		api.set(func() { api.keys[0]["rotated_at"], api.keys[0]["prefix"] = vieux, "ccp_mon_00000001" })
		if !h.read(state).Equal(state) {
			t.Errorf("lecture en retard (%v) : état inchangé attendu", vieux)
		}
	}
}

// Une panne ou un refus ne fait jamais sortir la clé de l'état.
func TestMonitorKeyPannes(t *testing.T) {
	api, h, null := newKeyTest(t)
	cfg := h.cfg(keyArgs(nil))
	state := keyCreate(h, null, cfg)
	for _, tc := range []struct {
		code   int
		detail any
	}{
		{500, "erreur"}, {502, "erreur"}, {503, "erreur"}, {403, "erreur"}, {401, "erreur"}, {429, "erreur"},
		// Service coupé sur la plateforme : un 404 qui ne dit rien de la clé.
		{404, map[string]any{"code": "module_disabled", "module": "monitor"}},
	} {
		api.set(func() { api.refus = func(string) (int, any) { return tc.code, tc.detail } })
		if r := keyRead(t, h, state); !diagContains(r.Diagnostics, "") || !h.dec(r.NewState).Equal(state) {
			t.Errorf("%d : lecture : erreur et état gardé attendus", tc.code)
		}
		if r := h.applyResp(state, null, null); !diagContains(r.Diagnostics, "") || h.dec(r.NewState).IsNull() {
			t.Errorf("%d : destroy : erreur et état gardé attendus", tc.code)
		}
		if r := keyImport(t, h, keyWS+"/"+keyID1); !diagContains(r.Diagnostics, "") {
			t.Errorf("%d : import : erreur attendue", tc.code)
		}
	}
	// Création refusée : message de l'API, rien dans l'état.
	msg := "Un espace porte au plus 20 clés d'ingestion actives"
	api.set(func() { api.refus = func(string) (int, any) { return 409, msg } })
	planned, _ := h.plan(null, cfg)
	if r := h.applyResp(null, planned, cfg); !diagContains(r.Diagnostics, msg) || !h.dec(r.NewState).IsNull() {
		t.Errorf("création refusée : reçu %v", r.Diagnostics)
	}
}

func TestMonitorKeyImport(t *testing.T) {
	api, h, null := newKeyTest(t)
	keyCreate(h, null, h.cfg(keyArgs(map[string]any{"kind": "read"})))
	for i, champ := range []string{"managed_by_ccp", "revoked_at"} {
		k := map[string]any{}
		for c, v := range api.keys[0] {
			k[c] = v
		}
		k["id"], k[champ] = fmt.Sprintf("bbbbbbbb-0000-0000-0000-00000000009%d", i),
			[]any{true, "2026-12-11T12:00:00Z"}[i]
		api.keys = append(api.keys, k)
	}

	ir := keyImport(t, h, strings.ToUpper(keyWS+"/"+keyID1))
	h.fail("import", ir.Diagnostics)
	state := h.read(h.dec(ir.ImportedResources[0].State))
	if keyGet(t, state, "id") != keyID1 || keyGet(t, state, "token") != "<null>" {
		t.Errorf("import : reçu %v", state)
	}
	state = h.assertNoDiff("import", state, h.cfg(keyArgs(map[string]any{"kind": "read"})))
	// Un déclencheur donne le jeton qui manque.
	cfg := h.cfg(keyArgs(map[string]any{"kind": "read", "rotation_trigger": "1"}))
	planned, _ := h.plan(state, cfg)
	state = h.assertNoDiff("jeton après import", h.apply(state, planned, cfg), cfg)
	if !strings.HasPrefix(keyGet(t, state, "token"), "ccpq_") {
		t.Error("jeton attendu")
	}

	for id, msg := range map[string]string{
		keyWS + "/bbbbbbbb-0000-0000-0000-000000000090":  "managed by CCP",
		keyWS + "/bbbbbbbb-0000-0000-0000-000000000091":  "revoked",
		keyWS + "/bbbbbbbb-0000-0000-0000-000000000099":  "not found",
		"aaaaaaaa-0000-0000-0000-00000000000f/" + keyID1: "Espace introuvable.",
		"x": "Invalid import ID", "/" + keyID1: "Invalid import ID", keyWS + "/": "Invalid import ID",
		keyWS + "/" + keyID1 + "/x": "Invalid import ID",
	} {
		r := keyImport(t, h, id)
		if !diagContains(r.Diagnostics, msg) || len(r.ImportedResources) != 0 {
			t.Errorf("import %q : %q attendu, reçu %v", id, msg, r.Diagnostics)
		}
	}
}

func TestMonitorKeyCasse(t *testing.T) {
	api, h, null := newKeyTest(t)
	haut := h.cfg(keyArgs(map[string]any{"workspace_id": strings.ToUpper(keyWS)}))
	state := h.assertNoDiff("majuscules", keyCreate(h, null, haut), haut)
	// Changer la seule casse ne remplace ni ne renouvelle.
	bas := h.cfg(keyArgs(nil))
	planned, r := h.plan(state, bas)
	if len(r.RequiresReplace) != 0 {
		t.Errorf("casse : remplacement %v", r.RequiresReplace)
	}
	got := h.assertNoDiff("minuscules", h.apply(state, planned, bas), bas)
	if keyGet(t, got, "token") != keyGet(t, state, "token") || api.rotations != 0 || len(api.posts) != 1 {
		t.Error("casse : jeton inchangé attendu")
	}
}

func TestMonitorKeyValidation(t *testing.T) {
	_, h, _ := newKeyTest(t)
	for _, tc := range []struct {
		extra map[string]any
		champ string // vide : accepté
	}{
		{nil, ""},
		{map[string]any{"workspace_id": tftypes.UnknownValue, "rotation_trigger": tftypes.UnknownValue}, ""},
		{map[string]any{"name": strings.Repeat("é", 100)}, ""},
		{map[string]any{"name": strings.Repeat("n", 101)}, "name"},
		{map[string]any{"name": ""}, "name"},
		{map[string]any{"kind": "write"}, "kind"},
		{map[string]any{"signals": keySignals()}, "signals"},
		{map[string]any{"signals": keySignals("profiles")}, "signals"},
		{map[string]any{"workspace_id": "prod"}, "workspace_id"},
	} {
		v, err := h.srv.ValidateResourceConfig(h.ctx, &tfprotov6.ValidateResourceConfigRequest{TypeName: keyType,
			Config: h.enc(h.cfg(keyArgs(tc.extra)))})
		if err != nil {
			t.Fatal(err)
		}
		if tc.champ == "" && len(v.Diagnostics) != 0 || tc.champ != "" && !diagContains(v.Diagnostics, tc.champ) {
			t.Errorf("%v : reçu %v", tc.extra, v.Diagnostics)
		}
	}
}
