package apikey

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestLectureAvecAdmin(t *testing.T) {
	s := types.StringValue
	ctx := context.Background()
	liste := func(elems ...attr.Value) types.List {
		l, d := types.ListValue(types.StringType, elems)
		if d.HasError() {
			t.Fatalf("ListValue: %v", d)
		}
		return l
	}
	cas := []struct {
		l    types.List
		want string
	}{
		{liste(s("read"), s("admin")), "read"},
		{liste(s("admin"), s("write")), "write"},
		{liste(s("billing"), s("write"), s("read"), s("admin")), "write"},
		{liste(s("admin")), ""},
		{liste(s("admin"), s("billing")), ""},
		{liste(s("read"), s("write"), s("billing")), ""},
		{liste(s("admin"), types.StringUnknown()), ""},
		{types.ListUnknown(types.StringType), ""},
		{types.ListNull(types.StringType), ""},
	}
	for _, c := range cas {
		if got := lectureAvecAdmin(ctx, c.l); got != c.want {
			t.Errorf("%v : %q, attendu %q", c.l, got, c.want)
		}
	}
}
