// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package constraints

import (
	"fmt"
	"sort"
	"strings"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/types"

	operatorpb "github.com/segmentrouting/ddte/api/gen/go/ddte/operator/v1alpha1"
)

// CheckIntentTemplate compiles the intent template's CEL expressions against the registry and
// returns warnings, or an error if an expression does not compile, names an
// unregistered attribute, or has the wrong result type.
//
// A warning is returned for a fail-open attribute that an expression reads
// without testing has() on it. When the value is missing or stale the element
// is then excluded by an evaluation error instead of being treated as
// "no information", which is rarely what the operator meant.
func (e *Env) CheckIntentTemplate(p *operatorpb.IntentTemplate) (warnings []string, err error) {
	checks := []struct {
		field, expr string
		env         *cel.Env
		want        func(*types.Type) bool
		wantName    string
	}{
		{"node_filter", p.GetNodeFilter(), e.node, isBool, "bool"},
		{"link_filter", p.GetLinkFilter(), e.link, isBool, "bool"},
		{"cost", p.GetCost(), e.link, isNumeric, "int, uint or double"},
	}
	for _, c := range checks {
		if strings.TrimSpace(c.expr) == "" {
			continue
		}
		checked, iss := c.env.Compile(c.expr)
		if iss.Err() != nil {
			return nil, fmt.Errorf("%s: %w", c.field, iss.Err())
		}
		if !c.want(checked.OutputType()) {
			return nil, fmt.Errorf("%s: expression has type %s, want %s", c.field, checked.OutputType(), c.wantName)
		}
		warnings = append(warnings, e.failOpenWarnings(c.field, checked.NativeRep().Expr())...)
	}
	return warnings, nil
}

func isBool(t *types.Type) bool { return t.IsExactType(types.BoolType) }

func isNumeric(t *types.Type) bool {
	return t.IsExactType(types.IntType) || t.IsExactType(types.UintType) || t.IsExactType(types.DoubleType)
}

// builtinPrefix marks a built-in field among the names attrRefs returns.
const builtinPrefix = "builtin."

// attrRefs finds the attributes an expression reads, and those it tests with
// has().
func attrRefs(root ast.Expr) (read, guarded map[string]bool) {
	read, guarded = map[string]bool{}, map[string]bool{}
	ast.PostOrderVisit(root, ast.NewExprVisitor(func(x ast.Expr) {
		if x.Kind() != ast.SelectKind {
			return
		}
		sel := x.AsSelect()
		op := sel.Operand()
		name := ""
		switch {
		case op.Kind() == ast.SelectKind && op.AsSelect().FieldName() == "attributes":
			name = sel.FieldName()
		case op.Kind() == ast.IdentKind && (op.AsIdent() == "node" || op.AsIdent() == "link"):
			// A built-in field, which may be unreported (optional).
			name = builtinPrefix + sel.FieldName()
		default:
			return
		}
		if sel.IsTestOnly() {
			guarded[name] = true
		} else {
			read[name] = true
		}
	}))
	return read, guarded
}

// failOpenWarnings finds reads of fail-open attributes that no has() guards.
func (e *Env) failOpenWarnings(field string, root ast.Expr) []string {
	read, guarded := attrRefs(root)
	var out []string
	for name := range read {
		if e.failOpen[name] && !guarded[name] {
			out = append(out, fmt.Sprintf("%s: reads fail-open attribute %q without has(); a missing or stale value excludes the element", field, name))
		}
	}
	sort.Strings(out)
	return out
}
