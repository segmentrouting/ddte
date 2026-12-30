// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package client_test

import (
	"context"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
	"github.com/segmentrouting/ddte/internal/mtls"
	"github.com/segmentrouting/ddte/internal/registry/client"
	"github.com/segmentrouting/ddte/internal/registry/client/fake"
)

// stub serves the two watch streams the way the registry does: headers once
// the subscription is live, a snapshot, then until it is told to end.
type stub struct {
	registrypb.UnimplementedBandwidthServiceServer
	mu      sync.Mutex
	opened  int
	end     chan error // ends the current stream with the error
	refuse  int        // fail this many opens before serving
	version uint64
}

func (s *stub) WatchAvailable(_ *registrypb.WatchAvailableRequest, st registrypb.BandwidthService_WatchAvailableServer) error {
	s.mu.Lock()
	if s.refuse > 0 {
		s.refuse--
		s.mu.Unlock()
		return status.Error(codes.Unavailable, "starting")
	}
	s.opened++
	s.version++
	v := s.version
	s.mu.Unlock()
	if err := st.SendHeader(nil); err != nil {
		return err
	}
	if err := st.Send(&registrypb.WatchAvailableResponse{Version: v, Snapshot: true}); err != nil {
		return err
	}
	select {
	case err := <-s.end:
		return err
	case <-st.Context().Done():
		return st.Context().Err()
	}
}

func startStub(t *testing.T, s *stub) *client.Client {
	t.Helper()
	lis := bufconn.Listen(1 << 20)
	srv := grpc.NewServer()
	registrypb.RegisterBandwidthServiceServer(srv, s)
	go func() { _ = srv.Serve(lis) }()
	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(); srv.Stop() })
	return client.New(conn, client.Options{
		MinBackoff: time.Second, MaxBackoff: 4 * time.Second,
		Sleep: func(ctx context.Context, d time.Duration) error { sleeps <- d; return ctx.Err() },
	})
}

var sleeps = make(chan time.Duration, 64)

// A lost stream is opened again with a doubling, capped backoff that starts
// over once the stream is live; onLive reports the first connection with a nil
// cause and each reconnect with the error that ended the stream, before the new
// snapshot is delivered.
func TestWatchReconnectsWithBackoffAndAFreshSnapshot(t *testing.T) {
	for len(sleeps) > 0 {
		<-sleeps
	}
	s := &stub{end: make(chan error), refuse: 2}
	c := startStub(t, s)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	var mu sync.Mutex
	var events []string
	record := func(e string) { mu.Lock(); events = append(events, e); mu.Unlock() }
	got := make(chan struct{}, 8)
	go func() {
		_ = c.WatchAvailable(ctx, func(*registrypb.WatchAvailableResponse) {
			record("snapshot")
			got <- struct{}{}
		}, func(cause error) {
			if cause == nil {
				record("live")
			} else {
				record("reconnect:" + status.Code(cause).String())
			}
		})
	}()
	<-got // the first snapshot, after two refused opens
	s.end <- status.Error(codes.Unavailable, "connection lost")
	<-got // the second

	var waits []time.Duration
	for len(waits) < 3 {
		waits = append(waits, <-sleeps)
	}
	if waits[0] != time.Second || waits[1] != 2*time.Second || waits[2] != time.Second {
		t.Errorf("waits %v: want 1s, 2s while the registry refuses, then 1s again after the stream was live", waits)
	}
	cancel()
	mu.Lock()
	defer mu.Unlock()
	want := "live snapshot reconnect:Unavailable snapshot"
	if got := strings.Join(events, " "); got != want {
		t.Errorf("events %q, want %q", got, want)
	}
}

func TestDialRefusesWhatItCannotDoSafely(t *testing.T) {
	tests := []struct {
		name string
		addr string
		cfg  client.DialConfig
		want string
	}{
		{"no credentials", "127.0.0.1:1", client.DialConfig{}, "needs TLS files or a dev-mode token"},
		{"a token over the network", "registry.example.com:8445", client.DialConfig{DevToken: "secret-token"}, "not a loopback address"},
		{"incomplete TLS files", "127.0.0.1:1", client.DialConfig{TLS: mtlsFiles("ca.pem", "", "")}, "registry client TLS"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := client.Dial(tc.addr, tc.cfg, client.Options{})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.want)
			}
			if strings.Contains(err.Error(), "secret-token") {
				t.Errorf("the error shows the token: %v", err)
			}
		})
	}
	if _, err := client.Dial("127.0.0.1:1", client.DialConfig{DevToken: "t"}, client.Options{}); err != nil {
		t.Errorf("a dev token on loopback: %v", err)
	}
}

// The fake reconnects like the client: Disconnect ends the streams, the watch
// opens them again, reports the reconnect, and the caller confirms.
func TestFakeDisconnectReconnectsAndReportsIt(t *testing.T) {
	r := fake.New(client.Options{})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	live := make(chan error, 4)
	go func() {
		_ = r.WatchPreemptions(ctx, func(*registrypb.WatchPreemptionsResponse) {}, func(cause error) { live <- cause })
	}()
	if cause := <-live; cause != nil {
		t.Fatalf("first connection reported cause %v", cause)
	}
	r.Disconnect()
	if cause := <-live; status.Code(cause) != codes.Unavailable {
		t.Fatalf("reconnect reported cause %v, want UNAVAILABLE", cause)
	}
}

func TestFakeFailsOnCommand(t *testing.T) {
	r := fake.New(client.Options{})
	r.FailNext("Reserve", status.Error(codes.Aborted, "scripted"))
	req := &registrypb.ReserveRequest{Owner: srOwner(1), Links: []*registrypb.LinkBandwidth{bw("l1", gb, 10*gb)}, SetupPriority: 4, HoldPriority: 4}
	if _, err := r.Reserve(t.Context(), req); status.Code(err) != codes.Aborted {
		t.Fatalf("scripted failure: %v", err)
	}
	if _, err := r.Reserve(t.Context(), req); err != nil {
		t.Fatalf("the failure was meant to happen once: %v", err)
	}
	r.SetDown(true)
	if _, err := r.Release(t.Context(), &registrypb.ReleaseRequest{Owner: srOwner(1)}); status.Code(err) != codes.Unavailable {
		t.Fatalf("down: %v", err)
	}
	r.SetDown(false)
	if r.Reservations() != 1 {
		t.Errorf("going down lost the reservation")
	}
}

func mtlsFiles(ca, cert, key string) mtls.Files { return mtls.Files{CA: ca, Cert: cert, Key: key} }
