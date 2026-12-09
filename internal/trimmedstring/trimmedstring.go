// Package trimmedstring is a string attribute type for values the CCP API
// stores without their leading and trailing whitespace (alert rule `name`
// and `query`, action group `name`; cetic-cloud-platform#2227).
//
// Semantic equality: two values that only differ by leading or trailing
// whitespace are equal. The framework then keeps the value already held
// (plan after a write, state on a refresh) instead of the stripped value the
// API returns, so a heredoc `query` (ending with "\n") neither fails the
// apply ("Provider produced inconsistent result") nor shows a diff on the
// next refresh. Any other difference is real drift.
//
// Limit: Terraform requires the plan of a non-computed attribute to equal
// the configuration. Right after `terraform import`, the state holds the
// stripped value read from the API; a configuration that differs only by
// whitespace therefore plans one in-place update of that attribute. Applying
// it sends a PATCH with the same text (the API stores it stripped again):
// nothing changes, but the workspace `alerting_revision` is incremented and
// an identical synchronisation runs. Nothing is planned afterwards.
package trimmedstring

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

var (
	_ basetypes.StringTypable                    = Type{}
	_ basetypes.StringValuableWithSemanticEquals = Value{}
)

// Type is the schema `CustomType`.
type Type struct{ basetypes.StringType }

func (t Type) String() string { return "trimmedstring.Type" }

func (t Type) Equal(o attr.Type) bool {
	_, ok := o.(Type)
	return ok
}

func (t Type) ValueType(context.Context) attr.Value { return Value{} }

func (t Type) ValueFromString(_ context.Context, in basetypes.StringValue) (basetypes.StringValuable, diag.Diagnostics) {
	return Value{StringValue: in}, nil
}

func (t Type) ValueFromTerraform(ctx context.Context, in tftypes.Value) (attr.Value, error) {
	v, err := t.StringType.ValueFromTerraform(ctx, in)
	if err != nil {
		return nil, err
	}
	sv, ok := v.(basetypes.StringValue)
	if !ok {
		return nil, fmt.Errorf("unexpected value type %T", v)
	}
	return Value{StringValue: sv}, nil
}

// Value is the model field type.
type Value struct{ basetypes.StringValue }

// NewValue builds a known value.
func NewValue(s string) Value { return Value{StringValue: basetypes.NewStringValue(s)} }

// NewNull builds a null value.
func NewNull() Value { return Value{StringValue: basetypes.NewStringNull()} }

func (v Value) Type(context.Context) attr.Type { return Type{} }

func (v Value) Equal(o attr.Value) bool {
	ov, ok := o.(Value)
	return ok && v.StringValue.Equal(ov.StringValue)
}

// StringSemanticEquals: equal once leading and trailing whitespace is removed.
func (v Value) StringSemanticEquals(ctx context.Context, newValuable basetypes.StringValuable) (bool, diag.Diagnostics) {
	nv, diags := newValuable.ToStringValue(ctx)
	if diags.HasError() {
		return false, diags
	}
	return strings.TrimSpace(v.ValueString()) == strings.TrimSpace(nv.ValueString()), diags
}
