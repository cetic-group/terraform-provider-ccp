package apikey

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ resource.ResourceWithModifyPlan = &apiKeyResource{}

// lectureAvecAdmin rend le premier scope `read` ou `write` d'une liste qui
// porte aussi `admin` (vide sinon). Les valeurs inconnues au plan sont
// ignorées : l'API tranche alors à l'apply.
func lectureAvecAdmin(ctx context.Context, l types.List) string {
	if l.IsNull() || l.IsUnknown() {
		return ""
	}
	var scopes []types.String
	if d := l.ElementsAs(ctx, &scopes, false); d.HasError() {
		return ""
	}
	admin, lecture := false, ""
	for _, s := range scopes {
		if s.IsUnknown() || s.IsNull() {
			continue
		}
		switch v := s.ValueString(); v {
		case "admin":
			admin = true
		case "read", "write":
			if lecture == "" {
				lecture = v
			}
		}
	}
	if !admin {
		return ""
	}
	return lecture
}

// ModifyPlan refuse `admin` combiné à `read` ou `write` quand la clé va être
// créée ou remplacée (cetic-cloud-platform#2590).
//
// Côté plateforme, `read` et `write` ajoutent le rôle implicite ReadOnlyAll,
// dont le Deny des divulgations sensibles (secrets, kubeconfig, identifiants,
// configuration VPN) l'emporte sur l'Allow d'AdminAll ; l'API refuse donc
// cette combinaison à la création (422). `name` et `scopes` forçant le
// remplacement, l'erreur doit sortir au plan : sinon l'apply détruirait
// l'ancienne clé avant que la création échoue.
//
// Une clé déjà en service, que le plan ne touche pas, reçoit un simple
// avertissement : elle fonctionne avec ses droits actuels, et une erreur
// bloquerait tous les plans du workspace.
func (r *apiKeyResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return // destruction
	}
	var plan apiKeyResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	lecture := lectureAvecAdmin(ctx, plan.Scopes)
	if lecture == "" {
		return
	}
	detail := "The `admin` scope already grants every permission: remove `read` and `write`. " +
		"Combined with `admin`, they deny access to secrets, kubeconfigs, credentials and VPN " +
		"configurations, and the CETIC Cloud API rejects this combination at creation (422)."
	if !req.State.Raw.IsNull() {
		var state apiKeyResourceModel
		resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
		if resp.Diagnostics.HasError() {
			return
		}
		if plan.Name.Equal(state.Name) && plan.Scopes.Equal(state.Scopes) {
			resp.Diagnostics.AddAttributeWarning(scopesPath, "API key combines `admin` with `"+lecture+"`",
				detail+" This existing key keeps its current rights; recreate it with `admin` alone.")
			return
		}
	}
	resp.Diagnostics.AddAttributeError(scopesPath, "Invalid scopes combination", detail)
}
