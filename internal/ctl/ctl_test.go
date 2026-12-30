// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package ctl

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/types/known/timestamppb"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	endpointpb "github.com/segmentrouting/ddte/api/gen/go/ddte/endpoint/v1alpha1"
	operatorpb "github.com/segmentrouting/ddte/api/gen/go/ddte/operator/v1alpha1"
	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
	"github.com/segmentrouting/ddte/internal/mtls"
	"github.com/segmentrouting/ddte/internal/operator"
	"github.com/segmentrouting/ddte/pkg/constraints"
)

type fakeTopology struct {
	topologypb.UnimplementedTopologyServiceServer
	chunks [][]*topologypb.Element
	req    *topologypb.GetSnapshotRequest
}

func (f *fakeTopology) GetSnapshot(req *topologypb.GetSnapshotRequest, s topologypb.TopologyService_GetSnapshotServer) error {
	f.req = req
	for i, c := range f.chunks {
		if err := s.Send(&topologypb.GetSnapshotResponse{Sequence: 42, Elements: c, Last: i == len(f.chunks)-1}); err != nil {
			return err
		}
	}
	return nil
}

type fakeEndpoint struct {
	endpointpb.UnimplementedEndpointServiceServer
	got  *endpointpb.RequestPathRequest
	resp *endpointpb.PathResponse
	// err, if set, is the gRPC status every RequestPath answers with.
	err error
}

func (f *fakeEndpoint) RequestPath(_ context.Context, r *endpointpb.RequestPathRequest) (*endpointpb.RequestPathResponse, error) {
	f.got = r
	if f.err != nil {
		return nil, f.err
	}
	return &endpointpb.RequestPathResponse{Response: f.resp}, nil
}

// fakeRegistry is an in-memory intent template service that checks templates
// with the real constraint compiler, as the registry does with no platform.
type fakeRegistry struct {
	registrypb.UnimplementedIntentTemplateServiceServer
	templates map[string]*registrypb.IntentTemplate
	colors    map[uint32]*registrypb.ColorEntry
}

func (f *fakeRegistry) CreateIntentTemplate(_ context.Context, r *registrypb.CreateIntentTemplateRequest) (*registrypb.CreateIntentTemplateResponse, error) {
	p := r.GetIntentTemplate()
	env, err := constraints.NewEnv(nil)
	if err != nil {
		return nil, err
	}
	warns, err := env.CheckIntentTemplate(p)
	if err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "invalid expression: %v", err)
	}
	if _, dup := f.templates[p.GetName()]; dup {
		return nil, status.Errorf(codes.AlreadyExists, "intent template %q already exists", p.GetName())
	}
	f.templates[p.GetName()] = p
	return &registrypb.CreateIntentTemplateResponse{IntentTemplate: p, Warnings: warns}, nil
}

func (f *fakeRegistry) GetIntentTemplate(_ context.Context, r *registrypb.GetIntentTemplateRequest) (*registrypb.GetIntentTemplateResponse, error) {
	p, ok := f.templates[r.GetName()]
	if !ok {
		return nil, status.Errorf(codes.NotFound, "intent template %q not found", r.GetName())
	}
	return &registrypb.GetIntentTemplateResponse{IntentTemplate: p}, nil
}

func (f *fakeRegistry) ListIntentTemplates(context.Context, *registrypb.ListIntentTemplatesRequest) (*registrypb.ListIntentTemplatesResponse, error) {
	out := &registrypb.ListIntentTemplatesResponse{}
	for _, p := range f.templates {
		out.IntentTemplates = append(out.IntentTemplates, p)
	}
	return out, nil
}

func (f *fakeRegistry) DeleteIntentTemplate(_ context.Context, r *registrypb.DeleteIntentTemplateRequest) (*registrypb.DeleteIntentTemplateResponse, error) {
	if _, ok := f.templates[r.GetName()]; !ok {
		return nil, status.Errorf(codes.NotFound, "intent template %q not found", r.GetName())
	}
	for _, c := range f.colors {
		if c.GetTemplateName() == r.GetName() {
			return nil, status.Errorf(codes.FailedPrecondition, "intent template %q is used by color %d", r.GetName(), c.GetColor())
		}
	}
	delete(f.templates, r.GetName())
	return &registrypb.DeleteIntentTemplateResponse{}, nil
}

func (f *fakeRegistry) SetColor(_ context.Context, r *registrypb.SetColorRequest) (*registrypb.SetColorResponse, error) {
	e := r.GetEntry()
	if e.GetColor() == 0 {
		return nil, status.Error(codes.InvalidArgument, "color must be non-zero")
	}
	if _, ok := f.templates[e.GetTemplateName()]; !ok {
		return nil, status.Errorf(codes.InvalidArgument, "intent template %q does not exist", e.GetTemplateName())
	}
	f.colors[e.GetColor()] = e
	return &registrypb.SetColorResponse{Entry: e}, nil
}

func (f *fakeRegistry) GetColor(_ context.Context, r *registrypb.GetColorRequest) (*registrypb.GetColorResponse, error) {
	e, ok := f.colors[r.GetColor()]
	if !ok {
		return nil, status.Errorf(codes.NotFound, "color %d not found", r.GetColor())
	}
	return &registrypb.GetColorResponse{Entry: e}, nil
}

func (f *fakeRegistry) ListColors(context.Context, *registrypb.ListColorsRequest) (*registrypb.ListColorsResponse, error) {
	out := &registrypb.ListColorsResponse{}
	for _, e := range f.colors {
		out.Entries = append(out.Entries, e)
	}
	return out, nil
}

func (f *fakeRegistry) DeleteColor(_ context.Context, r *registrypb.DeleteColorRequest) (*registrypb.DeleteColorResponse, error) {
	if _, ok := f.colors[r.GetColor()]; !ok {
		return nil, status.Errorf(codes.NotFound, "color %d not found", r.GetColor())
	}
	delete(f.colors, r.GetColor())
	return &registrypb.DeleteColorResponse{}, nil
}

// rig runs the real operator service and fakes for the rest on one in-memory
// network, and records what the CLI dialed.
type rig struct {
	t        *testing.T
	topo     *fakeTopology
	endpoint *fakeEndpoint
	dialed   []string // "addr token"
	files    map[string]string
	dial     Dialer
}

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{t: t, topo: &fakeTopology{}, endpoint: &fakeEndpoint{}, files: map[string]string{}}
	svc, err := operator.NewService(operator.NewStore(), slog.New(slog.NewTextHandler(io.Discard, nil)), time.Now, nil)
	if err != nil {
		t.Fatal(err)
	}
	srv := grpc.NewServer()
	operatorpb.RegisterAttributeServiceServer(srv, svc)
	registrypb.RegisterIntentTemplateServiceServer(srv, &fakeRegistry{templates: map[string]*registrypb.IntentTemplate{}, colors: map[uint32]*registrypb.ColorEntry{}})
	topologypb.RegisterTopologyServiceServer(srv, r.topo)
	endpointpb.RegisterEndpointServiceServer(srv, r.endpoint)
	lis := bufconn.Listen(1 << 20)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	r.dial = func(addr, token string) (grpc.ClientConnInterface, func() error, error) {
		r.dialed = append(r.dialed, addr+" "+token)
		c, err := grpc.NewClient("passthrough:///bufnet",
			grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }),
			grpc.WithTransportCredentials(insecure.NewCredentials()))
		return c, c.Close, err
	}
	return r
}

// run executes a command with the token set and returns stdout and stderr.
func (r *rig) run(args ...string) (string, string, error) {
	return r.runEnv(map[string]string{TokenEnv: "dummy-token"}, args...)
}

func (r *rig) runEnv(env map[string]string, args ...string) (string, string, error) {
	r.t.Helper()
	var out, errb bytes.Buffer
	err := Run(r.t.Context(), args, Options{
		Getenv: func(k string) string { return env[k] }, Out: &out, Err: &errb,
		ReadFile: func(p string) ([]byte, error) {
			if v, ok := r.files[p]; ok {
				return []byte(v), nil
			}
			return nil, io.ErrUnexpectedEOF
		},
		Dial: r.dial,
	})
	return out.String(), errb.String(), err
}

func mustContain(t *testing.T, what, got string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("%s lacks %q:\n%s", what, w, got)
		}
	}
}

func TestHelpAndUsageErrors(t *testing.T) {
	r := newRig(t)
	out, _, err := r.run()
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, "help", out, "ddtectl topology show", "ddtectl path request", DDTETokenHint)

	for _, args := range [][]string{
		{"nonsense"}, {"topology"}, {"topology", "show", "everything"}, {"topology", "show", "--layer", "mpls"},
		{"intent-template"}, {"intent-template", "get"}, {"intent-template", "frobnicate"}, {"attribute", "set", "a", "b"},
		{"path", "request"}, {"path", "request", "2001:db8::1", "--intent-template", "p"}, {"intent-template", "list", "-o", "yaml"},
	} {
		_, errOut, err := r.run(args...)
		if err == nil {
			t.Errorf("%v: no error", args)
			continue
		}
		if !strings.Contains(errOut, "Usage:") {
			t.Errorf("%v: error %q without the usage text", args, err)
		}
	}
	if len(r.dialed) != 0 {
		t.Errorf("a command with bad arguments dialed %v", r.dialed)
	}
}

// DDTETokenHint is the text the help gives about where the token comes from.
const DDTETokenHint = "DDTE_CTL_TOKEN"

func TestTheTokenComesFromTheEnvironmentAndNeverAFlag(t *testing.T) {
	r := newRig(t)
	if _, _, err := r.runEnv(map[string]string{}, "intent-template", "list"); err == nil || !strings.Contains(err.Error(), TokenEnv) {
		t.Errorf("with no token: %v", err)
	}
	if _, _, err := r.run("intent-template", "list", "--token", "x"); err == nil {
		t.Error("a --token flag was accepted")
	}
	if _, _, err := r.runEnv(map[string]string{TokenEnv: "secret-1", RegistryEnv: "127.0.0.1:9999"}, "intent-template", "list"); err != nil {
		t.Fatal(err)
	}
	if got := r.dialed; len(got) != 1 || got[0] != "127.0.0.1:9999 secret-1" {
		t.Errorf("dialed %v", got)
	}
}

func TestDevModeStaysOnLoopbackUnlessOverridden(t *testing.T) {
	r := newRig(t)
	for _, addr := range []string{"10.0.0.5:8443", "ddte.example.com:8443", "[2001:db8::1]:8443"} {
		if _, _, err := r.run("intent-template", "list", "--registry", addr); err == nil || !strings.Contains(err.Error(), "allow-non-loopback") {
			t.Errorf("%s: %v", addr, err)
		}
	}
	if len(r.dialed) != 0 {
		t.Fatalf("dialed %v before the check", r.dialed)
	}
	for _, addr := range []string{"127.0.0.1:1", "localhost:1", "[::1]:1"} {
		if _, _, err := r.run("intent-template", "list", "--registry", addr); err != nil {
			t.Errorf("%s: %v", addr, err)
		}
	}
	if _, _, err := r.run("intent-template", "list", "--registry", "10.0.0.5:8443", "--allow-non-loopback"); err != nil {
		t.Errorf("override: %v", err)
	}
	env := map[string]string{TokenEnv: "t", RegistryEnv: "10.0.0.5:8443", AllowRemoteEnv: "true"}
	if _, _, err := r.runEnv(env, "intent-template", "list"); err != nil {
		t.Errorf("override by environment: %v", err)
	}
	env[AllowRemoteEnv] = "yes please"
	if _, _, err := r.runEnv(env, "intent-template", "list"); err == nil {
		t.Error("an environment value other than true lifted the loopback rule")
	}
}

func TestIntentTemplates(t *testing.T) {
	r := newRig(t)
	if out, _, err := r.run("intent-template", "create", "low-delay", "--flex-algo", "128", "--description", "minimize delay"); err != nil || !strings.Contains(out, "intent template low-delay created") {
		t.Fatalf("create: %q %v", out, err)
	}
	// Flags may follow the positional name or come before it.
	if _, _, err := r.run("intent-template", "create", "--node-filter", `!(node.name in ["r2"])`, "avoid-r2"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.run("intent-template", "create", "low-delay"); err == nil {
		t.Error("a duplicate intent template was accepted")
	}
	if _, _, err := r.run("intent-template", "create", "bad", "--node-filter", "node.nonsense ==="); err == nil {
		t.Error("an invalid CEL expression was accepted")
	}

	out, _, err := r.run("intent-template", "list")
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, "list", out, "NAME", "FLEX-ALGO", "low-delay", "128", "avoid-r2", `!(node.name in ["r2"])`)
	if strings.Index(out, "avoid-r2") > strings.Index(out, "low-delay") {
		t.Errorf("intent templates are not sorted:\n%s", out)
	}

	js, _, err := r.run("intent-template", "list", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	var arr []map[string]any
	if err := json.Unmarshal([]byte(js), &arr); err != nil || len(arr) != 2 {
		t.Errorf("json list: %v\n%s", err, js)
	}

	got, _, err := r.run("intent-template", "get", "low-delay")
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, "get", got, `"name": "low-delay"`, `"flexAlgo": 128`)
	if _, _, err := r.run("intent-template", "get", "nope"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("get missing: %v", err)
	}
	if out, _, err := r.run("intent-template", "delete", "low-delay"); err != nil || !strings.Contains(out, "deleted") {
		t.Errorf("delete: %q %v", out, err)
	}
	if _, _, err := r.run("intent-template", "delete", "low-delay"); err == nil {
		t.Error("deleting twice succeeded")
	}
}

func TestIntentTemplateFromAFile(t *testing.T) {
	r := newRig(t)
	r.files["p.yaml"] = "name: eu-only\ndescription: stay in the EU\nlink-filter: 'true'\nexact: true\nwaypoints: [a, b]\n"
	if _, _, err := r.run("intent-template", "create", "-f", "p.yaml"); err != nil {
		t.Fatal(err)
	}
	got, _, err := r.run("intent-template", "get", "eu-only")
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, "get", got, `"exact": true`, `"waypointNodeKeys"`, `"a"`, `"b"`)

	r.files["typo.yaml"] = "name: x\nlnk-filter: 'true'\n"
	if _, _, err := r.run("intent-template", "create", "-f", "typo.yaml"); err == nil {
		t.Error("an unknown field in the file was ignored")
	}
	if _, _, err := r.run("intent-template", "create", "-f", "missing.yaml"); err == nil {
		t.Error("a missing file was accepted")
	}
	if _, _, err := r.run("intent-template", "create", "-f", "p.yaml", "extra"); err == nil {
		t.Error("a name and -f together were accepted")
	}
}

func TestAttributes(t *testing.T) {
	r := newRig(t)
	if out, _, err := r.run("attribute", "register", "countries", "--type", "string-list", "--applies-to", "link,node",
		"--freshness", "fail-closed", "--ttl", "24h", "--description", "countries a link crosses"); err != nil || !strings.Contains(out, "countries registered") {
		t.Fatalf("register: %q %v", out, err)
	}
	if _, _, err := r.run("attribute", "register", "carbon", "--type", "double", "--applies-to", "link", "--freshness", "fail-open"); err != nil {
		t.Fatal(err)
	}
	out, _, err := r.run("attribute", "list")
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, "list", out, "NAME", "carbon", "double", "countries", "string-list", "link,node", "fail-closed", "24h0m0s")

	// A value takes the attribute's registered type.
	for _, c := range []struct {
		attr, val string
		ok        bool
	}{
		{"carbon", "0.25", true}, {"carbon", "high", false},
		{"countries", "FRA, DEU", true}, {"nonexistent", "x", false},
	} {
		out, _, err := r.run("attribute", "set", "link-key-1", c.attr, c.val)
		if (err == nil) != c.ok {
			t.Errorf("set %s=%s: %q, %v", c.attr, c.val, out, err)
		}
		if c.ok {
			mustContain(t, "set", out, "0 applied, 1 pending")
		}
	}
	_, errOut, _ := r.run("attribute", "set", "link-key-1", "carbon", "1")
	mustContain(t, "pending note", errOut, "pending", "mistyped")

	for _, args := range [][]string{
		{"attribute", "register", "x", "--type", "blob", "--applies-to", "link"},
		{"attribute", "register", "x", "--type", "int", "--applies-to", "router"},
		{"attribute", "register", "x", "--type", "int", "--applies-to", "link", "--freshness", "never"},
	} {
		if _, errOut, err := r.run(args...); err == nil || !strings.Contains(errOut, "Usage:") {
			t.Errorf("%v: %v", args, err)
		}
	}
}

func TestParseValueTypes(t *testing.T) {
	for _, c := range []struct {
		t    operatorpb.AttributeType
		in   string
		want string
		bad  bool
	}{
		{operatorpb.AttributeType_ATTRIBUTE_TYPE_STRING, "eu", "eu", false},
		{operatorpb.AttributeType_ATTRIBUTE_TYPE_INT, "-7", "-7", false},
		{operatorpb.AttributeType_ATTRIBUTE_TYPE_INT, "7.5", "", true},
		{operatorpb.AttributeType_ATTRIBUTE_TYPE_DOUBLE, "2.5", "2.5", false},
		{operatorpb.AttributeType_ATTRIBUTE_TYPE_BOOL, "true", "true", false},
		{operatorpb.AttributeType_ATTRIBUTE_TYPE_BOOL, "maybe", "", true},
		{operatorpb.AttributeType_ATTRIBUTE_TYPE_STRING_LIST, "a, b", "a|b", false},
		{operatorpb.AttributeType_ATTRIBUTE_TYPE_STRING_LIST, "", "", false},
		{operatorpb.AttributeType_ATTRIBUTE_TYPE_UNSPECIFIED, "x", "", true},
	} {
		v, err := parseValue(c.t, c.in)
		if c.bad != (err != nil) {
			t.Errorf("%v %q: %v", c.t, c.in, err)
			continue
		}
		if err != nil {
			continue
		}
		var got string
		switch x := v.GetValue().(type) {
		case *commonpb.AttributeValue_StringValue:
			got = x.StringValue
		case *commonpb.AttributeValue_IntValue:
			got = jsonNum(x.IntValue)
		case *commonpb.AttributeValue_DoubleValue:
			got = jsonNum(x.DoubleValue)
		case *commonpb.AttributeValue_BoolValue:
			got = jsonNum(x.BoolValue)
		case *commonpb.AttributeValue_StringListValue:
			got = strings.Join(x.StringListValue.GetValues(), "|")
		}
		if got != c.want {
			t.Errorf("%v %q: got %q, want %q", c.t, c.in, got, c.want)
		}
	}
}

func jsonNum(v any) string { b, _ := json.Marshal(v); return string(b) }

func nodeEl(key, name string, algos []uint32, sids ...string) *topologypb.Element {
	n := &topologypb.Node{Key: key, Name: name, RouterIds: []string{"10.0.0." + name[1:]}, SrAlgorithms: algos}
	for _, sid := range sids {
		n.NodeSids = append(n.NodeSids, &topologypb.Srv6Sid{Sid: sid})
	}
	return &topologypb.Element{Layers: []topologypb.Layer{topologypb.Layer_LAYER_IGP_V6}, Kind: &topologypb.Element_Node{Node: n}}
}

func linkEl(key, from, to string, metric uint32, delay *uint32) *topologypb.Element {
	return &topologypb.Element{Kind: &topologypb.Element_Link{Link: &topologypb.Link{
		Key: key, LocalNodeKey: from, RemoteNodeKey: to, MtId: 2, IgpMetric: metric, DelayUs: delay}}}
}

func prefixEl(key, p string, n uint32) *topologypb.Element {
	return &topologypb.Element{Kind: &topologypb.Element_Prefix{Prefix: &topologypb.Prefix{
		Key: key, Prefix: p, Length: n, PrefixClass: topologypb.PrefixClass_PREFIX_CLASS_OTHER}}}
}

func (r *rig) loadTopology() {
	five := uint32(5000)
	r.topo.chunks = [][]*topologypb.Element{
		{nodeEl("n2", "r2", []uint32{0}, "fc00:0:2::"), nodeEl("n1", "r1", []uint32{0, 128}, "fc00:0:1::", "fc00:1:1::")},
		// The same node again, as another layer would send it, and the rest.
		{nodeEl("n1", "r1", []uint32{0, 128}, "fc00:0:1::", "fc00:1:1::"), linkEl("l1", "n1", "n2", 10, &five), linkEl("l2", "n2", "n1", 10, nil),
			prefixEl("p1", "2001:db8:aa::", 64)},
	}
}

func TestTopologyShow(t *testing.T) {
	r := newRig(t)
	r.loadTopology()

	out, _, err := r.run("topology", "show")
	if err != nil {
		t.Fatal(err)
	}
	// r1 arrives twice and is counted once.
	mustContain(t, "summary", out, "Topology sequence 42", "nodes      2", "links      2", "prefixes   1")

	out, _, _ = r.run("topology", "show", "nodes")
	mustContain(t, "nodes", out, "NAME", "r1", "r2", "0,128", "fc00:0:1::,fc00:1:1::", "n1")
	if strings.Index(out, "r1") > strings.Index(out, "r2") {
		t.Errorf("nodes are not sorted:\n%s", out)
	}

	out, _, _ = r.run("topology", "show", "links")
	mustContain(t, "links", out, "FROM", "AF", "r1", "r2", "IPv6", "5000us", "l1")
	// A link with no measured delay shows a dash, never 0us.
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "l2") && (strings.Contains(line, "0us") || !strings.Contains(line, " -  ")) {
			t.Errorf("a link with no delay: %q", line)
		}
	}

	out, _, _ = r.run("topology", "show", "prefixes")
	mustContain(t, "prefixes", out, "2001:db8:aa::/64", "OTHER", "p1")

	js, _, err := r.run("topology", "show", "nodes", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	var arr []map[string]any
	if err := json.Unmarshal([]byte(js), &arr); err != nil || len(arr) != 2 {
		t.Errorf("json nodes: %v\n%s", err, js)
	}
	js, _, _ = r.run("topology", "show", "-o", "json")
	if err := json.Unmarshal([]byte(js), &arr); err != nil || len(arr) != 5 {
		t.Errorf("json all: %v, %d elements", err, len(arr))
	}

	if _, _, err := r.run("topology", "show", "--layer", "composite-v6"); err != nil {
		t.Fatal(err)
	}
	if got := r.topo.req.GetLayers(); len(got) != 1 || got[0] != topologypb.Layer_LAYER_COMPOSITE_V6 {
		t.Errorf("layers sent: %v", got)
	}
	if _, _, err := r.run("topology", "show"); err != nil {
		t.Fatal(err)
	}
	if len(r.topo.req.GetLayers()) != 0 {
		t.Errorf("no --layer sent layers %v", r.topo.req.GetLayers())
	}
}

func TestPathRequest(t *testing.T) {
	r := newRig(t)
	r.endpoint.resp = &endpointpb.PathResponse{Outcome: &endpointpb.PathResponse_Result{Result: &commonpb.PathResult{
		PathId: "path-1", DestinationPrefix: "2001:db8:bb::/64", IntentTemplate: &commonpb.IntentTemplateRef{Name: "low-delay"},
		Lease:   &commonpb.Lease{LeaseId: "lease-1", ExpiresAt: timestamppb.New(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))},
		Metrics: &commonpb.MetricSummary{IgpMetric: 30, HopCount: 3},
		Primary: []*commonpb.Instruction{{Kind: &commonpb.Instruction_Srv6{Srv6: &commonpb.Srv6Instruction{
			EncapFlavor: commonpb.EncapFlavor_ENCAP_FLAVOR_H_ENCAPS_RED, OuterDestination: "fc00:1:5::", Segments: []string{"fc00:1:5::"}}}}},
	}}}

	out, _, err := r.runEnv(map[string]string{TokenEnv: "host-token"},
		"path", "request", "2001:db8:bb::2", "--intent-template", "low-delay", "--source", "2001:db8:aa::2", "--bandwidth", "1000000")
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, "path", out, "2001:db8:bb::/64", "low-delay", "H_ENCAPS_RED", "fc00:1:5::", "none (a single carrier",
		"igp 30, hops 3, delay -", "lease-1", "2026-01-02T03:04:05Z")
	if got := r.dialed; len(got) != 1 || got[0] != "127.0.0.1:8444 host-token" {
		t.Errorf("dialed %v: the agent address and the token are wrong", got)
	}

	q := r.endpoint.got
	if q.GetRequest().GetDestination().GetAddress() != "2001:db8:bb::2" || q.GetRequest().GetIntentTemplate().GetName() != "low-delay" ||
		q.GetRequest().GetBandwidthBps() != 1_000_000 || len(q.GetSourceAddresses()) != 1 || q.GetSourceAddresses()[0] != "2001:db8:aa::2" ||
		q.GetCapabilities().GetMaxSidDepth() != 8 || len(q.GetCapabilities().GetUsidModes()) != 2 || q.GetRequest().GetRequestId() == "" {
		t.Errorf("request sent: %v", q)
	}

	// The destination's kind follows what the user typed; no bandwidth means none.
	for dest, kind := range map[string]string{"2001:db8:bb::2": "address", "2001:db8:bb::/64": "prefix", "llm.example": "service"} {
		if _, _, err := r.run("path", "request", dest, "--intent-template", "p", "--source", "2001:db8:aa::2"); err != nil {
			t.Fatal(err)
		}
		d := r.endpoint.got.GetRequest().GetDestination()
		got := map[string]string{d.GetAddress(): "address", d.GetPrefix(): "prefix", d.GetServiceName(): "service"}[dest]
		if got != kind {
			t.Errorf("%s was sent as %q, want %q", dest, got, kind)
		}
		if r.endpoint.got.GetRequest().BandwidthBps != nil {
			t.Errorf("bandwidth sent with none asked for")
		}
	}

	js, _, err := r.run("path", "request", "2001:db8:bb::2", "--intent-template", "p", "--source", "2001:db8:aa::2", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(js), &m); err != nil || m["pathId"] != "path-1" {
		t.Errorf("json: %v\n%s", err, js)
	}
	if _, _, err := r.run("path", "request", "x", "--intent-template", "p", "--source", "not-an-address"); err == nil {
		t.Error("a bad --source was accepted")
	}
}

func TestPathRequestRefused(t *testing.T) {
	r := newRig(t)
	r.endpoint.resp = &endpointpb.PathResponse{Outcome: &endpointpb.PathResponse_Error{Error: &commonpb.ErrorDetail{
		Reason: commonpb.Reason_REASON_NO_PATH, Message: "no route to the destination"}}}
	_, _, err := r.run("path", "request", "2001:db8:bb::2", "--intent-template", "p", "--source", "2001:db8:aa::2")
	if err == nil {
		t.Fatal("a refusal exited cleanly: scripts could not tell")
	}
	mustContain(t, "error", err.Error(), "NO_PATH", "no route to the destination")
}

// A TE agent with no topology yet answers UNAVAILABLE with a REASON_DRAINING
// detail. The CLI reports it as it reports any UNAVAILABLE: a failure, with the
// agent's own words, and a non-zero exit.
func TestPathRequestToAnAgentThatIsStarting(t *testing.T) {
	r := newRig(t)
	st, err := status.New(codes.Unavailable, "the agent is starting: waiting for topology (feed: service-layer)").
		WithDetails(&commonpb.ErrorDetail{Reason: commonpb.Reason_REASON_DRAINING, Message: "the agent is starting"})
	if err != nil {
		t.Fatal(err)
	}
	r.endpoint.err = st.Err()
	_, _, err = r.run("path", "request", "2001:db8:bb::2", "--intent-template", "p", "--source", "2001:db8:aa::2")
	if err == nil {
		t.Fatal("an agent that is starting exited cleanly")
	}
	mustContain(t, "error", err.Error(), "Unavailable", "the agent is starting", "waiting for topology")
}

func TestColors(t *testing.T) {
	r := newRig(t)
	if _, _, err := r.run("intent-template", "create", "low-delay"); err != nil {
		t.Fatal(err)
	}
	out, _, err := r.run("color", "set", "100", "--intent-template", "low-delay", "--setup-priority", "3", "--hold-priority", "2",
		"--bandwidth", "1000000", "--association", "co-routed")
	if err != nil || !strings.Contains(out, "color 100 set to intent template low-delay") {
		t.Fatalf("set: %q %v", out, err)
	}
	if _, _, err := r.run("color", "set", "7", "--intent-template", "low-delay"); err != nil {
		t.Fatal(err)
	}
	out, _, err = r.run("color", "list")
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, "color list", out, "COLOR", "INTENT-TEMPLATE", "low-delay", "co-routed", "1000000")
	if strings.Index(out, "\n7 ") > strings.Index(out, "\n100 ") {
		t.Errorf("colors are not in order:\n%s", out)
	}
	js, _, err := r.run("color", "list", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, "json", js, `"color": 100`, `"templateName": "low-delay"`, `"defaultAssociationType": "ASSOCIATION_TYPE_CO_ROUTED"`)
	got, _, err := r.run("color", "get", "100")
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, "color get", got, `"templateName": "low-delay"`)
	if _, _, err := r.run("color", "get", "5"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("get of an unknown color: %v", err)
	}
	// A template a color uses cannot be deleted; the registry's reason reaches the operator.
	if _, _, err := r.run("intent-template", "delete", "low-delay"); err == nil || !strings.Contains(err.Error(), "used by color") {
		t.Errorf("deleting a template in use: %v", err)
	}
	if out, _, err := r.run("color", "delete", "100"); err != nil || !strings.Contains(out, "color 100 deleted") {
		t.Errorf("delete: %q %v", out, err)
	}
	if _, _, err := r.run("color", "delete", "100"); err == nil {
		t.Error("deleting a color twice succeeded")
	}
	// Mistakes in the command line are usage errors, before anything is dialed.
	r.dialed = nil
	for _, args := range [][]string{
		{"color"}, {"color", "set"}, {"color", "set", "0", "--intent-template", "x"}, {"color", "set", "abc", "--intent-template", "x"},
		{"color", "set", "5"}, {"color", "set", "5", "--intent-template", "x", "--association", "ring"}, {"color", "get"},
		{"color", "list", "extra"}, {"color", "frobnicate"},
	} {
		if _, _, err := r.run(args...); err == nil || !errors.Is(err, errUsage) {
			t.Errorf("%v: %v, want a usage error", args, err)
		}
	}
	if len(r.dialed) != 0 {
		t.Errorf("dialed %v for a malformed command", r.dialed)
	}
	// Colors are at the registry, not the platform.
	if _, _, err := r.run("color", "list", "--platform", "127.0.0.1:1"); err != nil {
		t.Fatal(err)
	}
	if last := r.dialed[len(r.dialed)-1]; !strings.HasPrefix(last, defaultRegistry+" ") {
		t.Errorf("color list dialed %q, want the registry at %s", last, defaultRegistry)
	}
}

// With the three TLS flags the registry is reached over mTLS, the certificate
// is the identity, and no token is needed or sent; the platform still wants one.
func TestRegistryOverMutualTLS(t *testing.T) {
	r := newRig(t)
	var dialedTLS []string
	opts := func(env map[string]string, out *bytes.Buffer) Options {
		return Options{
			Getenv: func(k string) string { return env[k] }, Out: out, Err: io.Discard,
			Dial: r.dial,
			DialTLS: func(addr string, f mtls.Files) (grpc.ClientConnInterface, func() error, error) {
				dialedTLS = append(dialedTLS, addr+" "+f.Cert+" "+f.Key+" "+f.CA)
				return r.dial(addr, "")
			},
		}
	}
	var out bytes.Buffer
	env := map[string]string{TLSCAEnv: "ca.pem", TLSCertEnv: "op.pem", TLSKeyEnv: "op.key"}
	if err := Run(t.Context(), []string{"color", "list"}, opts(env, &out)); err != nil {
		t.Fatal(err)
	}
	if len(dialedTLS) != 1 || dialedTLS[0] != "127.0.0.1:8445 op.pem op.key ca.pem" {
		t.Fatalf("dialed over TLS: %q", dialedTLS)
	}
	// A flag beats the environment.
	if err := Run(t.Context(), []string{"color", "list", "--tls-cert", "other.pem"}, opts(env, &out)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(dialedTLS[1], "other.pem") {
		t.Fatalf("the flag did not win: %q", dialedTLS[1])
	}
	// All three or none.
	err := Run(t.Context(), []string{"color", "list"}, opts(map[string]string{TLSCertEnv: "op.pem"}, &out))
	if err == nil || !strings.Contains(err.Error(), "go together") {
		t.Fatalf("a partial set = %v", err)
	}
	// The TE agent is reached the same way, for path request.
	dialedTLS = nil
	_ = Run(t.Context(), []string{"path", "request", "fc00:0:18::1", "--intent-template", "plain", "--source", "fc00:0:1::1"}, opts(env, &out))
	if len(dialedTLS) != 1 || dialedTLS[0] != "127.0.0.1:8444 op.pem op.key ca.pem" {
		t.Fatalf("path request dialed over TLS: %q", dialedTLS)
	}
	// The platform is not reached with a certificate.
	err = Run(t.Context(), []string{"topology", "show"}, opts(env, &out))
	if err == nil || !strings.Contains(err.Error(), TokenEnv) {
		t.Fatalf("topology with only a certificate = %v, want a request for the token", err)
	}
}
