package apikey

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// adminExclusif refuse `admin` combiné à `read` ou `write`, dès le plan.
//
// Côté plateforme, `read` et `write` ajoutent le rôle implicite ReadOnlyAll,
// dont le Deny des divulgations sensibles (secrets, kubeconfig, identifiants,
// configuration VPN) l'emporte sur l'Allow d'AdminAll. L'API refuse donc cette
// combinaison à la création (422, cetic-cloud-platform#2590). Sans ce contrôle
// au plan, un remplacement (`scopes` et `name` forcent le replace) détruirait
// l'ancienne clé avant que la création échoue : l'apply s'arrêterait sans clé.
type adminExclusif struct{}

func (adminExclusif) Description(_ context.Context) string {
	return "`admin` ne se combine pas avec `read` ni `write`"
}

func (v adminExclusif) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (adminExclusif) ValidateList(ctx context.Context, req validator.ListRequest, resp *validator.ListResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	var scopes []types.String
	if d := req.ConfigValue.ElementsAs(ctx, &scopes, false); d.HasError() {
		return
	}
	admin, lecture := false, ""
	for _, s := range scopes {
		if s.IsUnknown() || s.IsNull() {
			continue
		}
		switch s.ValueString() {
		case "admin":
			admin = true
		case "read", "write":
			if lecture == "" {
				lecture = s.ValueString()
			}
		}
	}
	if admin && lecture != "" {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid scopes combination",
			"The `admin` scope already grants every permission: remove `"+lecture+"` (and `read`/`write`). "+
				"Combined with `admin`, they would deny access to secrets, kubeconfigs, credentials and VPN "+
				"configurations, and the CETIC Cloud API rejects this combination (422).")
	}
}
