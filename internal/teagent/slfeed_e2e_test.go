// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package teagent

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	endpointpb "github.com/segmentrouting/ddte/api/gen/go/ddte/endpoint/v1alpha1"
	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
	"github.com/segmentrouting/ddte/internal/slapi"
	"github.com/segmentrouting/ddte/internal/slapi/slapitest"
	"github.com/segmentrouting/ddte/internal/teagent/slfeed"
)

const (
	h1 = "fc00:0:101:1::2"
	h2 = "fc00:0:107:1::2"
)

// quickstartTemplates are the six intent templates of docs/quickstart.md.
func quickstartTemplates() []*registrypb.IntentTemplate {
	return []*registrypb.IntentTemplate{
		{Name: "plain"},
		{Name: "low-delay", Cost: "link.delay_us"},
		{Name: "flex-128", FlexAlgo: 128},
		{Name: "avoid-r05", NodeFilter: `!(node.name in ["r05"])`},
		{Name: "flex-129", FlexAlgo: 129},
		{Name: "avoid-r06", NodeFilter: `!(node.name in ["r06"])`},
	}
}

// fakeRouter is a router in the 7-node capture: it sends the capture's first
// dump to every subscription and keeps the stream for live changes.
type fakeRouter struct {
	name string
	mem  *slapitest.Memory
	mu   sync.Mutex
	subs []*slapitest.Subscription
	live []slapi.Record
}

func startFakeRouter(t *testing.T, name string, recs []slapi.Record) *fakeRouter {
	t.Helper()
	r := &fakeRouter{name: name, mem: slapitest.NewMemory(), live: slapitest.Live(recs, name)}
	t.Cleanup(r.mem.Stop)
	go func() {
		for sub := range r.mem.Subscriptions() {
			if _, err := sub.SendDump(recs, name); err != nil {
				return
			}
			r.mu.Lock()
			r.subs = append(r.subs, sub)
			r.mu.Unlock()
		}
	}()
	return r
}

// send sends the router's live records whose capture time is in [from, to)
// seconds after the first of them, to its latest subscription.
func (r *fakeRouter) send(t *testing.T, from, to string) {
	t.Helper()
	var sub *slapitest.Subscription
	waitFor(t, func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		if len(r.subs) == 0 {
			return false
		}
		sub = r.subs[len(r.subs)-1]
		return true
	})
	for _, rec := range r.live {
		if at := rec.Time.Format("15:04:05"); at >= from && at < to {
			if err := sub.Send(rec.Msg); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestATEAgentOnTheServiceLayerFeedAnswersWithNoPlatformBusOrDatabase(t *testing.T) {
	recs := capture7(t)
	r05, r06 := startFakeRouter(t, "r05", recs), startFakeRouter(t, "r06", recs)
	registry := startRegistryWith(t, quickstartTemplates())
	lis, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var routers []slfeed.Router
	for _, r := range []*fakeRouter{r05, r06} {
		routers = append(routers, slfeed.Router{Name: r.name, Addr: "passthrough:///" + r.name, Dial: []grpc.DialOption{r.mem.Dial()}})
	}
	cfg := AgentConfig{Dev: true, Registry: registry, RegistryToken: "x", AttributePoll: time.Hour,
		TemplatesFile: filepath.Join(t.TempDir(), "templates.pb"), PolicyFile: filepath.Join(t.TempDir(), "policy.pb"), Listen: lis.Addr().String(),
		SLFeed: &slfeed.Config{Routers: routers}}
	if cfg.Platform != "" || cfg.PlatformAttributes {
		t.Fatal("the test config names a platform")
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- RunFeeds(ctx, lis, cfg, nil, quiet) }()
	t.Cleanup(func() { cancel(); stopped(t, done) })

	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	api := endpointpb.NewEndpointServiceClient(conn)
	ask := func(tpl string) string {
		t.Helper()
		var out string
		waitFor(t, func() bool {
			resp, err := api.RequestPath(withToken(ctx, hostToken), &endpointpb.RequestPathRequest{
				Capabilities: bothModes, SourceAddresses: []string{h1}, Request: pathReq(tpl, toAddress(h2), tpl)})
			if err != nil || resp.GetResponse().GetResult() == nil {
				return false
			}
			out = resp.GetResponse().GetResult().GetPrimary()[0].GetSrv6().GetOuterDestination()
			return true
		})
		return out
	}
	want := map[string]string{
		"plain": "fc00:0:7::", "low-delay": "fc00:0:3:7::", "flex-128": "fc00:1:7::",
		"avoid-r05": "fc00:0:2:7::", "flex-129": "fc00:2:7::", "avoid-r06": "fc00:0:4:7::",
	}
	for _, tpl := range quickstartTemplates() {
		if got := ask(tpl.GetName()); got != want[tpl.GetName()] {
			t.Errorf("%s: carrier %s, want %s", tpl.GetName(), got, want[tpl.GetName()])
		}
	}

	// A session holding the low-delay path sees the r03-r04 link go down and
	// come back as replacements.
	stream, err := api.Session(withToken(ctx, hostToken))
	if err != nil {
		t.Fatal(err)
	}
	cl := &client{stream: stream, cancel: cancel}
	cl.send(&endpointpb.SessionRequest{Payload: &endpointpb.SessionRequest_Hello{Hello: &endpointpb.Hello{Capabilities: bothModes, SourceAddresses: []string{h1}}}})
	if cl.recv(t).GetWelcome() == nil {
		t.Fatal("no Welcome")
	}
	res := cl.ask(t, pathReq("ld", toAddress(h2), "low-delay")).GetResult()
	if got := res.GetPrimary()[0].GetSrv6().GetOuterDestination(); got != "fc00:0:3:7::" {
		t.Fatalf("low-delay carrier %s", got)
	}

	flap := func(from, to, wantCarrier string) {
		t.Helper()
		r05.send(t, from, to)
		r06.send(t, from, to)
		// Every update pushed so far, read up to a renewal's answer, which comes
		// after whatever was pushed before it. The feed may deliver a flap in
		// more than one batch, so more than one update may arrive.
		var pushed []*endpointpb.PathUpdate
		carrier := func(u *endpointpb.PathUpdate) string {
			if u.GetKind() != endpointpb.UpdateKind_UPDATE_KIND_REPLACE {
				return u.GetKind().String()
			}
			return u.GetReplacement().GetPrimary()[0].GetSrv6().GetOuterDestination()
		}
		drain := func() int {
			cl.send(&endpointpb.SessionRequest{Payload: &endpointpb.SessionRequest_Renew{Renew: &endpointpb.Renew{}}})
			n := 0
			for {
				r := cl.recv(t)
				if r.GetRenewResult() != nil {
					return n
				}
				if u := r.GetPathUpdate(); u != nil {
					pushed = append(pushed, u)
					n++
				}
			}
		}
		waitFor(t, func() bool {
			drain()
			return len(pushed) > 0 && carrier(pushed[len(pushed)-1]) == wantCarrier
		})
		// Updates may still be on their way after the right one; take them
		// before the endpoint adopts the last.
		for quiet := 0; quiet < 20; {
			if drain() == 0 {
				quiet++
			} else {
				quiet = 0
			}
		}
		last := pushed[len(pushed)-1]
		pushes := len(pushed)
		if last.GetKind() != endpointpb.UpdateKind_UPDATE_KIND_REPLACE {
			t.Fatalf("update %v, want a replacement", last.GetKind())
		}
		if got := last.GetReplacement().GetPrimary()[0].GetSrv6().GetOuterDestination(); got != wantCarrier {
			t.Errorf("after the flap the carrier is %s, want %s", got, wantCarrier)
		}
		t.Logf("%d replacement(s) pushed for the change to %s", pushes, wantCarrier)
		// The endpoint installs the replacement and renews its lease, as the
		// Linux agent does; only then does the agent hold it as the path.
		if r := cl.renew(t, last.GetReplacement().GetLease().GetLeaseId()); len(r.GetRenewed()) != 1 {
			t.Fatal("the replacement's lease was not renewed")
		}
	}
	flap("04:15:41", "04:16:20", "fc00:0:7::")
	flap("04:16:20", "04:18:10", "fc00:0:3:7::")
}

func capture7(t *testing.T) []slapi.Record {
	t.Helper()
	f, err := os.Open(filepath.Join("..", "..", "lab", "datasets", "ddte-7-node-xrd", "slapi", "capture.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	recs, err := slapi.ReadCapture(f)
	if err != nil {
		t.Fatal(err)
	}
	return recs
}
