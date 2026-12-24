package apikey

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func liste(t *testing.T, elems ...attr.Value) types.List {
	t.Helper()
	l, d := types.ListValue(types.StringType, elems)
	if d.HasError() {
		t.Fatalf("ListValue: %v", d)
	}
	return l
}

func valider(v types.List) bool {
	resp := &validator.ListResponse{}
	adminExclusif{}.ValidateList(context.Background(), validator.ListRequest{Path: path.Root("scopes"), ConfigValue: v}, resp)
	return resp.Diagnostics.HasError()
}

func TestAdminExclusif(t *testing.T) {
	s := types.StringValue
	refus := [][]attr.Value{
		{s("read"), s("admin")},
		{s("admin"), s("write")},
		{s("read"), s("write"), s("billing"), s("admin")},
	}
	for _, c := range refus {
		if !valider(liste(t, c...)) {
			t.Errorf("%v devrait être refusé", c)
		}
	}
	accepte := [][]attr.Value{
		{s("admin")},
		{s("admin"), s("billing")},
		{s("read")},
		{s("read"), s("write"), s("billing")},
		{s("admin"), types.StringUnknown()},
	}
	for _, c := range accepte {
		if valider(liste(t, c...)) {
			t.Errorf("%v devrait être accepté", c)
		}
	}
	if valider(types.ListUnknown(types.StringType)) || valider(types.ListNull(types.StringType)) {
		t.Error("liste inconnue ou nulle : rien à valider au plan")
	}
}
