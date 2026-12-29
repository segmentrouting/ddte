// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package teagent

import (
	"errors"
	"io"
	"net/netip"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	endpointpb "github.com/segmentrouting/ddte/api/gen/go/ddte/endpoint/v1alpha1"
	"github.com/segmentrouting/ddte/internal/datasettest"
)

// routerNumber is the number in a router's name: xrd04 and r04 are 4.
func routerNumber(t *testing.T, name string) int {
	t.Helper()
	n, err := strconv.Atoi(strings.TrimLeft(name, "abcdefghijklmnopqrstuvwxyz"))
	if err != nil {
		t.Fatalf("router name %q", name)
	}
	return n
}

// srcAddr and dstAddr are the addresses a scenario's request names: the hosts'
// when it has them, else the routers' loopbacks.
func srcAddr(t *testing.T, sc datasettest.Scenario) string {
	t.Helper()
	if sc.SourceAddress != "" {
		return sc.SourceAddress
	}
	return loopback(routerNumber(t, sc.Source))
}

func dstAddr(t *testing.T, sc datasettest.Scenario) string {
	t.Helper()
	if sc.DestAddress != "" {
		return sc.DestAddress
	}
	return loopback(routerNumber(t, sc.Dest))
}

type scenarioWant struct {
	ID       string `json:"id"`
	Error    string `json:"error"`
	Carriers []struct {
		Carrier string `json:"carrier"`
	} `json:"carriers"`
}

// TestScenariosThroughAPI sends every TE scenario of both datasets through the
// Endpoint API, once on a session stream and once as a unary request, and
// compares the answer with the hand-derived carriers or error. Each scenario
// is an intent template named by its ID; the source and destination are the
// routers' loopback addresses, which the agent resolves to routers itself.
func TestScenariosThroughAPI(t *testing.T) {
	for _, set := range []string{"srv6-labs-22", "srv6-labs-7-node-parallel", "ddte-7-node"} {
		t.Run(set, func(t *testing.T) {
			e := newEnv(t, setup{dataset: set})
			var wants []scenarioWant
			datasettest.ReadScenarioField(t, filepath.Join(e.net.Dir, "scenarios", "expected_carriers.json"), "requests", &wants)
			byID := map[string]scenarioWant{}
			for _, w := range wants {
				byID[w.ID] = w
			}
			for _, sc := range e.net.Scenarios(t) {
				want := byID[sc.ID]
				req := &endpointpb.PathRequest{
					RequestId:   sc.ID,
					Destination: &commonpb.Destination{Target: &commonpb.Destination_Address{Address: dstAddr(t, sc)}},
					Template:    &endpointpb.PathRequest_IntentTemplate{IntentTemplate: &commonpb.IntentTemplateRef{Name: sc.ID}},
				}
				if sc.Exactness() == 1 { // reservation: asked for with a bandwidth
					bw := uint64(1_000_000)
					req.BandwidthBps = &bw
				}
				hello := &endpointpb.Hello{Capabilities: sc.Capabilities(), SourceAddresses: []string{srcAddr(t, sc)}}
				t.Run(sc.ID+"/stream", func(t *testing.T) {
					cl := e.open(t, hostToken, hello)
					cl.send(&endpointpb.SessionRequest{Payload: &endpointpb.SessionRequest_PathRequest{PathRequest: req}})
					checkPath(t, cl.recv(t).GetPathResponse(), want)
				})
				t.Run(sc.ID+"/unary", func(t *testing.T) {
					resp, err := e.client.RequestPath(withToken(t.Context(), hostToken), &endpointpb.RequestPathRequest{
						Capabilities: hello.Capabilities, SourceAddresses: hello.SourceAddresses, Request: req,
					})
					if err != nil {
						t.Fatal(err)
					}
					checkPath(t, resp.GetResponse(), want)
				})
			}
		})
	}
}

func checkPath(t *testing.T, resp *endpointpb.PathResponse, want scenarioWant) {
	t.Helper()
	switch want.Error {
	case "NO_PATH":
		if got := resp.GetError().GetReason(); got != commonpb.Reason_REASON_NO_PATH {
			t.Fatalf("outcome %v, want NO_PATH", resp)
		}
		return
	case "CAPABILITY_INSUFFICIENT":
		if got := resp.GetError().GetReason(); got != commonpb.Reason_REASON_CAPABILITY_INSUFFICIENT {
			t.Fatalf("outcome %v, want CAPABILITY_INSUFFICIENT", resp)
		}
		return
	}
	res := resp.GetResult()
	if res == nil {
		t.Fatalf("outcome %v, want a path", resp)
	}
	if len(res.GetPrimary()) != 1 {
		t.Fatalf("%d instructions, want 1", len(res.GetPrimary()))
	}
	in := res.GetPrimary()[0].GetSrv6()
	var carriers []string
	for _, c := range want.Carriers {
		carriers = append(carriers, c.Carrier)
	}
	if strings.Join(in.GetSegments(), ",") != strings.Join(carriers, ",") {
		t.Errorf("segments %v, want %v", in.GetSegments(), carriers)
	}
	if in.GetOuterDestination() != carriers[0] {
		t.Errorf("outer destination %s, want %s", in.GetOuterDestination(), carriers[0])
	}
	if (len(carriers) > 1) != (len(in.GetSrh()) > 0) {
		t.Errorf("an SRH is present=%t for %d carriers", len(in.GetSrh()) > 0, len(carriers))
	}
	if res.GetLease().GetLeaseId() == "" || res.GetPathId() == "" || res.GetTopologyVersion().GetSequence() == 0 {
		t.Errorf("result lacks a path ID, a lease or a topology version: %v", res)
	}
	if res.GetDebug() != nil || res.GetBackup() != nil || res.GetFactored() != nil {
		t.Errorf("result carries debug, backup or factored data: %v", res)
	}
	if res.GetAchievedDiversity() != commonpb.Diversity_DIVERSITY_NONE {
		t.Errorf("diversity %v", res.GetAchievedDiversity())
	}
	// An advertised loopback (/128) or a host network behind a router (/64).
	if pfx, err := netip.ParsePrefix(res.GetDestinationPrefix()); err != nil || pfx.Bits() < 64 {
		t.Errorf("destination prefix %q is not an advertised loopback or host network", res.GetDestinationPrefix())
	}
}

// client is an open session stream in a test.
type client struct {
	stream endpointpb.EndpointService_SessionClient
	cancel func()
}

// open starts a session and reads its Welcome.
func (e *env) open(t *testing.T, token string, hello *endpointpb.Hello) *client {
	t.Helper()
	cl := e.dial(t, token)
	cl.send(&endpointpb.SessionRequest{Payload: &endpointpb.SessionRequest_Hello{Hello: hello}})
	if cl.recv(t).GetWelcome() == nil {
		t.Fatal("the first response is not a Welcome")
	}
	return cl
}

// dial opens the stream without sending anything.
func (e *env) dial(t *testing.T, token string) *client {
	t.Helper()
	ctx, cancel := contextWithTimeout(t)
	stream, err := e.client.Session(withToken(ctx, token))
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(cancel)
	return &client{stream: stream, cancel: cancel}
}

func contextWithTimeout(t *testing.T) (ctx contextT, cancel func()) {
	return contextWithTimeoutOf(t, 20*time.Second)
}

func (c *client) send(m *endpointpb.SessionRequest) {
	if err := c.stream.Send(m); err != nil {
		// The server may have closed; recv reports why.
		_ = err
	}
}

func (c *client) recv(t *testing.T) *endpointpb.SessionResponse {
	t.Helper()
	r, err := c.stream.Recv()
	if err != nil {
		t.Fatalf("recv: %v", err)
	}
	return r
}

// recvErr reads until the stream ends and returns its status code.
func (c *client) recvErr(t *testing.T) codes.Code {
	t.Helper()
	for {
		if _, err := c.stream.Recv(); err != nil {
			if errors.Is(err, io.EOF) {
				return codes.OK
			}
			return status.Code(err)
		}
	}
}
