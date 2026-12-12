package provider

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/cetic-group/terraform-provider-ccp/internal/datasources/monitoralerttemplates"
	"github.com/cetic-group/terraform-provider-ccp/internal/resources/monitordiagnosticsetting"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// Plateforme v4.48.0 (#2307 à #2310) — les sources « services » de CCP
// Monitor : passerelle VPN, registry, load balancer, application gateway et
// bastion se connectent comme une VM, sans agent. Contrat : `SourceType` de
// app/schemas/monitor.py et CHECK `ck_monitor_sources_resource_type`.

// Liste recopiée de l'API (même ordre) : un type ajouté côté plateforme doit
// l'être ici en connaissance de cause, pas par accident.
var sourceTypesAPI = []string{
	"vm", "vm_scale_set", "container", "container_scale_set", "database",
	"vpn_gateway", "registry", "load_balancer", "application_gateway", "bastion",
}

// Types du catalogue des modèles d'alerte (app/services/monitor_alertes_modeles.py,
// v4.48.0), dans l'ordre du catalogue.
var alertTemplateTypesAPI = []string{
	"vm", "container", "vm_scale_set", "container_scale_set", "database",
	"vpn_gateway", "registry", "load_balancer", "application_gateway",
	"ccks_cluster", "probe", "bastion", "application",
}

// srvURL démarre une API simulée, fermée en fin de test.
func srvURL(t *testing.T, h http.Handler) string {
	t.Helper()
	ts := httptest.NewServer(h)
	t.Cleanup(ts.Close)
	return ts.URL
}

func TestMonitorSourceTypesMatchAPI(t *testing.T) {
	if !reflect.DeepEqual(monitordiagnosticsetting.ResourceTypes, sourceTypesAPI) {
		t.Errorf("ccp_monitor_diagnostic_setting.resource_type : %v, l'API accepte %v",
			monitordiagnosticsetting.ResourceTypes, sourceTypesAPI)
	}
	if !reflect.DeepEqual(monitoralerttemplates.ResourceTypes, alertTemplateTypesAPI) {
		t.Errorf("ccp_monitor_alert_templates.resource_type : %v, le catalogue porte %v",
			monitoralerttemplates.ResourceTypes, alertTemplateTypesAPI)
	}
}

// Chaque nouveau type : validate, POST `{type, id}`, refresh et plan sans
// diff, import relu depuis la liste des candidats, destroy.
func TestMonitorDiagnosticSettingServiceTypes(t *testing.T) {
	ids := map[string]string{
		"vpn_gateway":         "33333333-3333-3333-3333-333333333333",
		"registry":            "44444444-4444-4444-4444-444444444444",
		"load_balancer":       "55555555-5555-5555-5555-555555555555",
		"application_gateway": "66666666-6666-6666-6666-666666666666",
		"bastion":             "77777777-7777-7777-7777-777777777777",
	}
	// Un code d'échec que la collecte de CE type pose réellement
	// (app/services/monitor_sources_*.py) ; `audit_rejected` est propre au
	// bastion.
	codes := map[string]string{
		"vpn_gateway":         "key_unavailable",
		"registry":            "write_failed",
		"load_balancer":       "read_failed",
		"application_gateway": "not_found",
		"bastion":             "audit_rejected",
	}
	for _, typ := range []string{"vpn_gateway", "registry", "load_balancer", "application_gateway", "bastion"} {
		t.Run(typ, func(t *testing.T) {
			api := newFakeMonitorAPI()
			api.candidates = append(api.candidates, map[string]any{"type": typ, "id": ids[typ], "name": typ + "-1"})
			ts := srvURL(t, api)
			wsID := api.activeWorkspace()
			h := newMonHarness(t, ts, dsType, dsComputed...)
			null := tftypes.NewValue(h.typ, nil)
			str := func(s string) tftypes.Value { return tftypes.NewValue(tftypes.String, s) }

			set := map[string]any{"workspace_id": wsID, "resource_type": typ, "resource_id": ids[typ]}
			cfg := h.cfg(set)
			v, _ := h.srv.ValidateResourceConfig(h.ctx, &tfprotov6.ValidateResourceConfigRequest{TypeName: dsType, Config: h.enc(cfg)})
			h.fail("validate", v.Diagnostics)

			planned, _ := h.plan(null, cfg)
			state := h.apply(null, planned, cfg)
			if len(api.srcPosts) != 1 {
				t.Fatalf("1 POST de sources attendu, reçu %v", api.srcPosts)
			}
			ref := api.srcPosts[0]["resources"].([]any)[0].(map[string]any)
			if ref["type"] != typ || ref["id"] != ids[typ] {
				t.Errorf("POST : {type: %s, id: %s} attendu, reçu %v", typ, ids[typ], ref)
			}
			if !vpcAttr(state, "resource_type").Equal(str(typ)) || !vpcAttr(state, "status").Equal(str("activating")) {
				t.Errorf("état après création : %v", state)
			}
			state = h.assertNoDiff("connexion", state, cfg)

			// Échec de collecte : suivi au refresh, sans diff.
			api.mu.Lock()
			api.sources[wsID][0]["status"] = "error"
			api.sources[wsID][0]["error_code"] = codes[typ]
			api.mu.Unlock()
			state = h.assertNoDiff("erreur de collecte", state, cfg)
			if !vpcAttr(state, "status").Equal(str("error")) || !vpcAttr(state, "error_code").Equal(str(codes[typ])) {
				t.Errorf("error_code non suivi : %v", vpcAttr(state, "error_code"))
			}

			var srcID string
			_ = vpcAttr(state, "id").As(&srcID)
			ir, err := h.srv.ImportResourceState(h.ctx, &tfprotov6.ImportResourceStateRequest{TypeName: dsType,
				ID: wsID + "/" + srcID})
			if err != nil {
				t.Fatal(err)
			}
			h.fail("import", ir.Diagnostics)
			imported := h.read(h.dec(ir.ImportedResources[0].State))
			if !vpcAttr(imported, "resource_type").Equal(str(typ)) || !vpcAttr(imported, "resource_id").Equal(str(ids[typ])) {
				t.Errorf("import : resource_type/resource_id lus depuis la source, reçu %v", imported)
			}
			h.assertNoDiff("import", imported, cfg)

			dr := h.applyResp(state, null, null)
			h.fail("destroy", dr.Diagnostics)
			if api.srcDeletes != 1 || len(api.sources[wsID]) != 0 {
				t.Errorf("destroy : source non déconnectée (%d DELETE)", api.srcDeletes)
			}
		})
	}
}

// Ce que l'API n'accepte pas comme source est refusé dès le validate : NAT
// Gateway, stockage objet, cluster Kubernetes (ccp_monitor_k8s_collector),
// adresse surveillée (ccp_monitor_probe), et les orthographes approchées.
func TestMonitorDiagnosticSettingUnsupportedTypes(t *testing.T) {
	api := newFakeMonitorAPI()
	ts := srvURL(t, api)
	wsID := api.activeWorkspace()
	h := newMonHarness(t, ts, dsType, dsComputed...)
	for _, typ := range []string{"nat_gateway", "object_bucket", "ccks_cluster", "k8s_cluster", "probe",
		"application", "vpn", "appgw", "lb", "Bastion"} {
		cfg := h.cfg(map[string]any{"workspace_id": wsID, "resource_type": typ, "resource_id": vmUUID})
		v, _ := h.srv.ValidateResourceConfig(h.ctx, &tfprotov6.ValidateResourceConfigRequest{TypeName: dsType, Config: h.enc(cfg)})
		if len(v.Diagnostics) == 0 {
			t.Errorf("resource_type=%s : refus attendu au validate", typ)
		}
	}
	if len(api.srcPosts) != 0 {
		t.Errorf("aucun appel attendu, reçu %v", api.srcPosts)
	}
}

// Le filtre de ccp_monitor_alert_templates accepte tous les types du
// catalogue (dont ccks_cluster et probe, absents jusqu'ici) et filtre les
// modèles d'un bastion.
func TestMonitorAlertTemplatesServiceTypes(t *testing.T) {
	api := newMonitorAPI()
	ts := srvURL(t, api)
	h := newHarness117(t, ts, agType)
	sch, err := h.srv.GetProviderSchema(context.Background(), &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatal(err)
	}
	const tn = "ccp_monitor_alert_templates"
	typ := sch.DataSourceSchemas[tn].ValueType().(tftypes.Object)
	cfgFor := func(rt string) *tfprotov6.DynamicValue {
		cfg := map[string]tftypes.Value{}
		for k, at := range typ.AttributeTypes {
			cfg[k] = tftypes.NewValue(at, nil)
		}
		cfg["workspace_id"] = str117(ws2227)
		cfg["resource_type"] = str117(rt)
		dv, _ := tfprotov6.NewDynamicValue(typ, tftypes.NewValue(typ, cfg))
		return &dv
	}
	for _, rt := range alertTemplateTypesAPI {
		v, _ := h.srv.ValidateDataResourceConfig(context.Background(), &tfprotov6.ValidateDataResourceConfigRequest{TypeName: tn, Config: cfgFor(rt)})
		h.fail("validate "+rt, v.Diagnostics)
	}
	for _, rt := range []string{"nat_gateway", "vpn", "k8s"} {
		v, _ := h.srv.ValidateDataResourceConfig(context.Background(), &tfprotov6.ValidateDataResourceConfigRequest{TypeName: tn, Config: cfgFor(rt)})
		if len(v.Diagnostics) == 0 {
			t.Errorf("resource_type=%s : refus attendu au validate", rt)
		}
	}
	r, err := h.srv.ReadDataSource(context.Background(), &tfprotov6.ReadDataSourceRequest{TypeName: tn, Config: cfgFor("bastion")})
	if err != nil {
		t.Fatal(err)
	}
	h.fail("read", r.Diagnostics)
	v, _ := r.State.Unmarshal(typ)
	var l []tftypes.Value
	_ = attrsOf(v)["templates"].As(&l)
	if len(l) != 1 || !strings.HasPrefix(strOf(attrsOf(l[0])["id"]), "bastion_") {
		t.Fatalf("filtre resource_type=bastion : %v", l)
	}
}
