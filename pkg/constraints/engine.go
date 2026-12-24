// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package constraints

import (
	"fmt"
	"math"
	"sync/atomic"
	"time"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/types"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	operatorpb "github.com/segmentrouting/ddte/api/gen/go/ddte/operator/v1alpha1"
	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
	"github.com/segmentrouting/ddte/pkg/graph"
)

// Compiled is an intent template ready to evaluate.
type Compiled struct {
	env              *Env
	node, link, cost *expr
}

type expr struct {
	src             string
	prog            cel.Program
	read, guarded   map[string]bool
	allAttributeUse map[string]bool // every attribute the expression mentions
}

// Compile checks the intent template (as CheckIntentTemplate does) and prepares its
// expressions for evaluation. It returns CheckIntentTemplate's warnings.
func (e *Env) Compile(p *registrypb.IntentTemplate) (*Compiled, []string, error) {
	warnings, err := e.CheckIntentTemplate(p)
	if err != nil {
		return nil, nil, err
	}
	c := &Compiled{env: e}
	for _, x := range []struct {
		dst  **expr
		src  string
		env  *cel.Env
		name string
	}{
		{&c.node, p.GetNodeFilter(), e.node, "node_filter"},
		{&c.link, p.GetLinkFilter(), e.link, "link_filter"},
		{&c.cost, p.GetCost(), e.link, "cost"},
	} {
		if x.src == "" {
			continue
		}
		ast, iss := x.env.Compile(x.src)
		if iss.Err() != nil {
			return nil, nil, fmt.Errorf("%s: %w", x.name, iss.Err())
		}
		prog, err := x.env.Program(ast)
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", x.name, err)
		}
		read, guarded := attrRefs(ast.NativeRep().Expr())
		use := map[string]bool{}
		for k := range read {
			use[k] = true
		}
		for k := range guarded {
			use[k] = true
		}
		*x.dst = &expr{src: x.src, prog: prog, read: read, guarded: guarded, allAttributeUse: use}
	}
	return c, warnings, nil
}

// HasConstraints reports whether the intent template filters or costs anything. A
// intent template that does not is plain natural routing.
func (c *Compiled) HasConstraints() bool { return c.node != nil || c.link != nil || c.cost != nil }

// HasCost reports whether the intent template replaces the link cost.
func (c *Compiled) HasCost() bool { return c.cost != nil }

// Options control evaluation.
type Options struct {
	// Now is the clock used to judge a value's freshness. Required.
	Now func() time.Time
}

// Stats counts what evaluation excluded, for a metric. Safe for concurrent use.
type Stats struct {
	// MissingAttribute counts elements excluded because an attribute they
	// needed was absent or stale.
	MissingAttribute atomic.Uint64
	// EvalErrors counts elements excluded because an expression failed.
	EvalErrors atomic.Uint64
}

// Constraints returns the graph constraints for this intent template. Routers named in
// always, the request's endpoints, are never excluded.
//
// An element is excluded when an expression is false, when it fails to
// evaluate, or when an attribute it needs is missing or stale:
//   - a fail-closed attribute (compliance) that the expression mentions at all
//     and the element lacks excludes the element, whatever has() says;
//   - a fail-open attribute the expression reads without has() and the
//     element lacks excludes it; with has(), the expression decides.
//
// A cost expression that fails, or gives a negative or non-finite number,
// removes the link: a cost that cannot be computed is absent, never zero.
func (c *Compiled) Constraints(opts Options, always ...string) (graph.Constraints, *Stats) {
	st := &Stats{}
	gc := graph.Constraints{Always: always}
	if c.node != nil {
		gc.KeepNode = func(n *topologypb.Node) bool {
			act, absent := c.env.nodeActivation(n, opts.Now())
			ok, err := c.node.evalBool(c.env, "node", act, absent, st)
			return ok && err == nil
		}
	}
	if c.link != nil {
		gc.KeepLink = func(l *topologypb.Link) bool {
			act, absent := c.env.linkActivation(l, opts.Now())
			ok, err := c.link.evalBool(c.env, "link", act, absent, st)
			return ok && err == nil
		}
	}
	if c.cost != nil {
		gc.Cost = func(l *topologypb.Link) (uint64, bool) {
			act, absent := c.env.linkActivation(l, opts.Now())
			return c.cost.evalCost(c.env, act, absent, st)
		}
	}
	return gc, st
}

// excluded decides, before evaluation, whether a missing attribute excludes the
// element.
func (x *expr) excluded(env *Env, absent map[string]bool, st *Stats) bool {
	for name := range x.allAttributeUse {
		if !absent[name] {
			continue
		}
		closed := env.defs[name].GetFreshnessPolicy() == operatorpb.FreshnessPolicy_FRESHNESS_POLICY_FAIL_CLOSED
		if closed || (x.read[name] && !x.guarded[name]) {
			st.MissingAttribute.Add(1)
			return true
		}
	}
	return false
}

func (x *expr) eval(env *Env, kind string, act protoreflect.Message, absent map[string]bool, st *Stats) (ref any, ok bool) {
	if x.excluded(env, absent, st) {
		return nil, false
	}
	out, _, err := x.prog.Eval(map[string]any{kind: act.Interface()})
	if err != nil {
		st.EvalErrors.Add(1)
		return nil, false
	}
	return out, true
}

func (x *expr) evalBool(env *Env, kind string, act protoreflect.Message, absent map[string]bool, st *Stats) (bool, error) {
	out, ok := x.eval(env, kind, act, absent, st)
	if !ok {
		return false, nil
	}
	b, isBool := out.(types.Bool)
	if !isBool {
		st.EvalErrors.Add(1)
		return false, nil
	}
	return bool(b), nil
}

func (x *expr) evalCost(env *Env, act protoreflect.Message, absent map[string]bool, st *Stats) (uint64, bool) {
	out, ok := x.eval(env, "link", act, absent, st)
	if !ok {
		return 0, false
	}
	var f float64
	switch v := out.(type) {
	case types.Int:
		if v < 0 {
			st.EvalErrors.Add(1)
			return 0, false
		}
		return uint64(v), true
	case types.Uint:
		return uint64(v), true
	case types.Double:
		f = float64(v)
	default:
		st.EvalErrors.Add(1)
		return 0, false
	}
	if math.IsNaN(f) || math.IsInf(f, 0) || f < 0 || f >= math.MaxUint64 {
		st.EvalErrors.Add(1)
		return 0, false
	}
	return uint64(math.Round(f)), true
}

// --- activations -------------------------------------------------------------

func (e *Env) nodeActivation(n *topologypb.Node, now time.Time) (protoreflect.Message, map[string]bool) {
	m := dynamicpb.NewMessage(e.nodeDesc)
	setStr(m, "key", n.Key)
	setStr(m, "name", n.Name)
	setU32(m, "asn", n.Asn)
	setStr(m, "igp_router_id", n.IgpRouterId)
	setBool(m, "srv6_capable", n.Srv6Capable)
	setOptU32(m, "max_sid_depth", n.MaxSidDepth)
	setRepU32(m, "sr_algorithms", n.SrAlgorithms)
	absent := e.fillAttributes(m, e.nodeAttrs, n.Attributes, now)
	markAbsent(absent, "max_sid_depth", n.MaxSidDepth != nil)
	return m, absent
}

func (e *Env) linkActivation(l *topologypb.Link, now time.Time) (protoreflect.Message, map[string]bool) {
	m := dynamicpb.NewMessage(e.linkDesc)
	setStr(m, "key", l.Key)
	setStr(m, "local_node_key", l.LocalNodeKey)
	setStr(m, "remote_node_key", l.RemoteNodeKey)
	setU32(m, "igp_metric", l.IgpMetric)
	setOptU32(m, "te_metric", l.TeMetric)
	setOptU32(m, "delay_us", l.DelayUs)
	setOptU32(m, "delay_min_us", l.DelayMinUs)
	setOptU32(m, "delay_max_us", l.DelayMaxUs)
	setOptU32(m, "delay_variation_us", l.DelayVariationUs)
	if l.MaxBandwidthBps != nil {
		set(m, "max_bandwidth_bps", protoreflect.ValueOfUint64(*l.MaxBandwidthBps))
	}
	if l.ReservableBandwidthBps != nil {
		set(m, "reservable_bandwidth_bps", protoreflect.ValueOfUint64(*l.ReservableBandwidthBps))
	}
	setRepU32(m, "srlgs", l.Srlgs)
	setOptU32(m, "admin_group", l.AdminGroup)
	absent := e.fillAttributes(m, e.linkAttrs, l.Attributes, now)
	markAbsent(absent, "te_metric", l.TeMetric != nil)
	markAbsent(absent, "delay_us", l.DelayUs != nil)
	markAbsent(absent, "delay_min_us", l.DelayMinUs != nil)
	markAbsent(absent, "delay_max_us", l.DelayMaxUs != nil)
	markAbsent(absent, "delay_variation_us", l.DelayVariationUs != nil)
	markAbsent(absent, "max_bandwidth_bps", l.MaxBandwidthBps != nil)
	markAbsent(absent, "reservable_bandwidth_bps", l.ReservableBandwidthBps != nil)
	markAbsent(absent, "admin_group", l.AdminGroup != nil)
	return m, absent
}

// markAbsent records that an optional built-in field was not reported. CEL
// reads an unset field as zero, but a missing measurement is absent, never
// zero: an expression that reads it without has() excludes the element.
func markAbsent(absent map[string]bool, field string, present bool) {
	if !present {
		absent[builtinPrefix+field] = true
	}
}

// fillAttributes sets the element's fresh attribute values on the activation
// and returns the registered attributes that are missing or stale.
func (e *Env) fillAttributes(m *dynamicpb.Message, desc protoreflect.MessageDescriptor, vals map[string]*commonpb.AttributeValue, now time.Time) map[string]bool {
	attrs := dynamicpb.NewMessage(desc)
	absent := map[string]bool{}
	fields := desc.Fields()
	for i := 0; i < fields.Len(); i++ {
		name := string(fields.Get(i).Name())
		v := vals[name]
		if v == nil || stale(v, now) || !setAttr(attrs, fields.Get(i), v, e.defs[name].GetType()) {
			absent[name] = true
		}
	}
	m.Set(m.Descriptor().Fields().ByName("attributes"), protoreflect.ValueOfMessage(attrs))
	return absent
}

// stale reports whether a value's time to live has run out. A value with a TTL
// but no collection time cannot be shown to be fresh, so it is stale.
func stale(v *commonpb.AttributeValue, now time.Time) bool {
	p := v.GetProvenance()
	if p == nil || p.GetTtl() == nil || p.GetTtl().AsDuration() <= 0 {
		return false
	}
	if p.GetCollectedAt() == nil {
		return true
	}
	return !now.Before(p.GetCollectedAt().AsTime().Add(p.GetTtl().AsDuration()))
}

// setAttr stores v in the attribute message if its type matches the registered
// type. A mismatch (the registry changed since the value was stored) counts as
// missing.
func setAttr(m *dynamicpb.Message, fd protoreflect.FieldDescriptor, v *commonpb.AttributeValue, t operatorpb.AttributeType) bool {
	switch x := v.GetValue().(type) {
	case *commonpb.AttributeValue_StringValue:
		if t == operatorpb.AttributeType_ATTRIBUTE_TYPE_STRING {
			m.Set(fd, protoreflect.ValueOfString(x.StringValue))
			return true
		}
	case *commonpb.AttributeValue_IntValue:
		if t == operatorpb.AttributeType_ATTRIBUTE_TYPE_INT {
			m.Set(fd, protoreflect.ValueOfInt64(x.IntValue))
			return true
		}
	case *commonpb.AttributeValue_DoubleValue:
		if t == operatorpb.AttributeType_ATTRIBUTE_TYPE_DOUBLE {
			m.Set(fd, protoreflect.ValueOfFloat64(x.DoubleValue))
			return true
		}
	case *commonpb.AttributeValue_BoolValue:
		if t == operatorpb.AttributeType_ATTRIBUTE_TYPE_BOOL {
			m.Set(fd, protoreflect.ValueOfBool(x.BoolValue))
			return true
		}
	case *commonpb.AttributeValue_StringListValue:
		if t == operatorpb.AttributeType_ATTRIBUTE_TYPE_STRING_LIST {
			l := m.Mutable(fd).List()
			for _, s := range x.StringListValue.GetValues() {
				l.Append(protoreflect.ValueOfString(s))
			}
			return true
		}
	}
	return false
}

func set(m *dynamicpb.Message, name string, v protoreflect.Value) {
	m.Set(m.Descriptor().Fields().ByName(protoreflect.Name(name)), v)
}
func setStr(m *dynamicpb.Message, name, v string) { set(m, name, protoreflect.ValueOfString(v)) }
func setU32(m *dynamicpb.Message, name string, v uint32) {
	set(m, name, protoreflect.ValueOfUint32(v))
}
func setBool(m *dynamicpb.Message, name string, v bool) { set(m, name, protoreflect.ValueOfBool(v)) }
func setOptU32(m *dynamicpb.Message, name string, v *uint32) {
	if v != nil {
		setU32(m, name, *v)
	}
}
func setRepU32(m *dynamicpb.Message, name string, vs []uint32) {
	l := m.Mutable(m.Descriptor().Fields().ByName(protoreflect.Name(name))).List()
	for _, v := range vs {
		l.Append(protoreflect.ValueOfUint32(v))
	}
}
