package provider

import (
	"net/http"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// Une ressource en suppression sort de la liste des candidats
// (`status != "deleting"` dans app/services/monitor_sources*.py), alors que sa
// connexion vit jusqu'à la disparition de la ressource : le refresh la garde
// dans l'état. Absente pour de bon, ou toujours là mais déconnectée, elle en
// sort.
func TestMonitorDiagnosticSettingResourceDeleting(t *testing.T) {
	cases := []struct {
		typ, id, path string
	}{
		{"vm", "11111111-1111-1111-1111-111111111111", "/v1/vm-instances/"},
		{"database", "22222222-2222-2222-2222-222222222222", "/v1/db/valkey/"},
		{"vpn_gateway", "33333333-3333-3333-3333-333333333333", "/v1/vpn/gateways/"},
		{"registry", "44444444-4444-4444-4444-444444444444", "/v1/registries/"},
		{"load_balancer", "55555555-5555-5555-5555-555555555555", "/v1/load-balancers/"},
		{"application_gateway", "66666666-6666-6666-6666-666666666666", "/v1/app-gateways/"},
		{"bastion", "77777777-7777-7777-7777-777777777777", "/v1/bastions/"},
	}
	for _, c := range cases {
		t.Run(c.typ, func(t *testing.T) {
			api := newFakeMonitorAPI()
			api.candidates = append(api.candidates, map[string]any{"type": c.typ, "id": c.id, "name": c.typ + "-1"})
			ts := srvURL(t, api)
			wsID := api.activeWorkspace()
			h := newMonHarness(t, ts, dsType, dsComputed...)
			null := tftypes.NewValue(h.typ, nil)
			cfg := h.cfg(map[string]any{"workspace_id": wsID, "resource_type": c.typ, "resource_id": c.id})
			planned, _ := h.plan(null, cfg)
			state := h.apply(null, planned, cfg)

			// La plateforme masque la ressource en suppression.
			api.mu.Lock()
			var cands []map[string]any
			for _, x := range api.candidates {
				if x["id"] != c.id {
					cands = append(cands, x)
				}
			}
			api.candidates = cands
			api.resources = map[string]resourceReply{c.path + c.id: {http.StatusOK, "deleting"}}
			api.mu.Unlock()
			if got := h.read(state); !got.Equal(state) {
				t.Errorf("ressource en suppression : connexion gardée attendue, reçu %v", got)
			}
			h.assertNoDiff("ressource en suppression", state, cfg)

			// Toujours là mais plus connectée : retirée.
			api.mu.Lock()
			api.resources[c.path+c.id] = resourceReply{http.StatusOK, "running"}
			api.mu.Unlock()
			if got := h.read(state); !got.IsNull() {
				t.Errorf("ressource déconnectée : état null attendu, reçu %v", got)
			}

			// Refus de lecture : comme avant, retirée.
			api.mu.Lock()
			api.resources[c.path+c.id] = resourceReply{code: http.StatusForbidden}
			api.mu.Unlock()
			if got := h.read(state); !got.IsNull() {
				t.Errorf("lecture refusée : état null attendu, reçu %v", got)
			}

			// Panne de l'API : erreur, l'état n'est pas touché.
			api.mu.Lock()
			api.resources[c.path+c.id] = resourceReply{code: http.StatusInternalServerError}
			api.mu.Unlock()
			r, err := h.srv.ReadResource(h.ctx, &tfprotov6.ReadResourceRequest{TypeName: dsType, CurrentState: h.enc(state)})
			if err != nil {
				t.Fatal(err)
			}
			if len(r.Diagnostics) == 0 {
				t.Errorf("panne de lecture de la ressource : erreur attendue")
			}

			// Ressource disparue (404, et 404 dans chaque moteur pour une base) : retirée.
			api.mu.Lock()
			api.resources = nil
			api.mu.Unlock()
			if got := h.read(state); !got.IsNull() {
				t.Errorf("ressource disparue : état null attendu, reçu %v", got)
			}
		})
	}
}
