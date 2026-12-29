// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package policy

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
	basepolicy "github.com/segmentrouting/ddte/internal/policy"
	"github.com/segmentrouting/ddte/internal/runner"
)

const dummyToken = "dummy-secret-token-value"

func fileText(version int, extra string) string {
	v := string(rune('0' + version))
	return "version: " + v + "\nprincipals:\n" +
		"- {id: agent-a, tenant: platform, tier: operator_managed, agent: true, token_sha256: " + basepolicy.HashToken(dummyToken) + ", certificates: [{san_uri: 'spiffe://ddte.dev/te-agent/a'}]}\n" + extra
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func load(t *testing.T, dev bool, content string) (*Service, string, *bytes.Buffer) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "policy.yaml")
	write(t, path, content)
	var logs bytes.Buffer
	s, err := Load(path, Options{Dev: dev, Poll: time.Hour}, slog.New(slog.NewTextHandler(&logs, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return s, path, &logs
}

func TestAnInvalidFileAtStartupStopsTheRegistry(t *testing.T) {
	dir := t.TempDir()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	for name, content := range map[string]string{
		"does not parse":                "version: [",
		"no version":                    "principals: []\n",
		"an unknown field":              fileText(1, "") + "bogus: 1\n",
		"an identity on two principals": fileText(1, "- {id: b, tenant: t, tier: untrusted, certificates: [{san_uri: 'spiffe://ddte.dev/te-agent/a'}]}\n"),
	} {
		path := filepath.Join(dir, strings.ReplaceAll(name, " ", "-"))
		write(t, path, content)
		if _, err := Load(path, Options{}, log); err == nil {
			t.Errorf("%s: Load succeeded", name)
		}
	}
	if _, err := Load(filepath.Join(dir, "missing"), Options{}, log); err == nil {
		t.Error("a missing file: Load succeeded")
	}
}

// A bad file that stays on disk is logged and counted once, however often the
// poll finds it; a different bad file is reported on its own.
func TestAnUnchangedBadFileIsReportedOnce(t *testing.T) {
	s, path, logs := load(t, true, fileText(1, ""))
	write(t, path, "version: [")
	for range 5 {
		_ = s.Reload()
	}
	if got := s.Snapshot().Rejected; got != 1 {
		t.Errorf("rejected %d times, want 1", got)
	}
	if n := strings.Count(logs.String(), "policy file rejected"); n != 1 {
		t.Errorf("logged %d times, want 1", n)
	}
	write(t, path, "version: [[")
	_ = s.Reload()
	if got := s.Snapshot().Rejected; got != 2 {
		t.Errorf("a different bad file: rejected %d, want 2", got)
	}
	// Returning to the file being served, and then to the bad one, reports it again.
	write(t, path, fileText(1, ""))
	_ = s.Reload()
	write(t, path, "version: [[")
	_ = s.Reload()
	if got := s.Snapshot().Rejected; got != 3 {
		t.Errorf("rejected %d, want 3", got)
	}
}

func TestReloadRules(t *testing.T) {
	s, path, logs := load(t, true, fileText(1, ""))
	if s.Current().Version() != 1 {
		t.Fatal("version 1 not served")
	}
	// Unchanged content is a no-op, not a rejection.
	if err := s.Reload(); err != nil || s.Snapshot().Rejected != 0 {
		t.Fatalf("Reload of an unchanged file = %v, rejected %d", err, s.Snapshot().Rejected)
	}
	// A changed file whose version is not higher is rejected.
	write(t, path, fileText(1, "- {id: b, tenant: t, tier: untrusted}\n"))
	if err := s.Reload(); err == nil || !strings.Contains(err.Error(), "not higher") {
		t.Fatalf("Reload with the same version = %v", err)
	}
	// So is a lower one, and a file that does not parse.
	write(t, path, strings.Replace(fileText(2, ""), "version: 2", "version: 0", 1))
	if err := s.Reload(); err == nil {
		t.Fatal("a lower version was accepted")
	}
	write(t, path, "version: [")
	if err := s.Reload(); err == nil {
		t.Fatal("a file that does not parse was accepted")
	}
	if got := s.Snapshot(); got.Rejected != 3 || got.Version != 1 {
		t.Fatalf("snapshot = %+v, want 3 rejected and version 1", got)
	}
	// The last good policy is still served, and still has no principal b.
	if _, ok := s.Current().Lookup("b"); ok || s.Current().Version() != 1 {
		t.Fatal("a rejected file changed what is served")
	}
	// A higher version is taken.
	write(t, path, fileText(2, "- {id: b, tenant: t, tier: untrusted}\n"))
	if err := s.Reload(); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Current().Lookup("b"); !ok || s.Current().Version() != 2 {
		t.Fatal("version 2 not served")
	}
	if strings.Contains(logs.String(), dummyToken) || strings.Contains(logs.String(), basepolicy.HashToken(dummyToken)) || strings.Contains(logs.String(), "spiffe://") {
		t.Fatalf("the log holds policy contents:\n%s", logs.String())
	}
}

func TestStaticTokensAreDroppedOutsideDevMode(t *testing.T) {
	dev, _, _ := load(t, true, fileText(1, ""))
	prod, _, _ := load(t, false, fileText(1, ""))
	if _, ok := dev.Current().Authenticate(dummyToken); !ok {
		t.Fatal("dev mode lost the token")
	}
	if _, ok := prod.Current().Authenticate(dummyToken); ok {
		t.Fatal("a token resolves outside dev mode")
	}
	if len(prod.cur.Load().msg.GetPrincipals()[0].GetStaticTokenSha256()) != 0 {
		t.Fatal("a token hash would be sent to agents outside dev mode")
	}
	if len(dev.cur.Load().msg.GetPrincipals()[0].GetStaticTokenSha256()) == 0 {
		t.Fatal("dev mode does not send the token hash")
	}
}

// watch serves s on a loopback listener and opens a WatchPolicy stream.
func watch(t *testing.T, s *Service) registrypb.PolicyService_WatchPolicyClient {
	t.Helper()
	srv := grpc.NewServer()
	registrypb.RegisterPolicyServiceServer(srv, s)
	lis, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 2)
	go func() { done <- runner.ServeGRPC(ctx, srv, lis) }()
	go func() { done <- s.Run(ctx) }()
	t.Cleanup(func() { cancel(); drain(t, done, 2) })
	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	w, err := registrypb.NewPolicyServiceClient(conn).WatchPolicy(ctx, &registrypb.WatchPolicyRequest{}, grpc.WaitForReady(true))
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func TestWatchPolicySendsTheWholePolicyFirstAndAgainOnEveryChange(t *testing.T) {
	s, path, _ := load(t, false, fileText(1, ""))
	w := watch(t, s)
	m, err := w.Recv()
	if err != nil || m.GetPolicy().GetVersion() != 1 || len(m.GetPolicy().GetPrincipals()) != 1 {
		t.Fatalf("first message = %v, %v; want version 1 with one principal", m, err)
	}
	p := m.GetPolicy().GetPrincipals()[0]
	if !p.GetAgent() || len(p.GetCertificates()) != 1 || len(p.GetStaticTokenSha256()) != 0 {
		t.Fatalf("principal = %v", p)
	}
	// A rejected file sends nothing; the next accepted one is the next message.
	write(t, path, fileText(1, "- {id: b, tenant: t, tier: untrusted}\n"))
	if err := s.Reload(); err == nil {
		t.Fatal("same version accepted")
	}
	write(t, path, fileText(2, "- {id: b, tenant: t, tier: untrusted}\n"))
	if err := s.Reload(); err != nil {
		t.Fatal(err)
	}
	m, err = w.Recv()
	if err != nil || m.GetPolicy().GetVersion() != 2 || len(m.GetPolicy().GetPrincipals()) != 2 {
		t.Fatalf("second message = %v, %v; want version 2 with two principals", m, err)
	}
}

func TestEveryWatcherSeesTheChange(t *testing.T) {
	s, path, _ := load(t, false, fileText(1, ""))
	ws := []registrypb.PolicyService_WatchPolicyClient{watch(t, s), watch(t, s)}
	for _, w := range ws {
		if m, err := w.Recv(); err != nil || m.GetPolicy().GetVersion() != 1 {
			t.Fatalf("first = %v, %v", m, err)
		}
	}
	write(t, path, fileText(2, ""))
	if err := s.Reload(); err != nil {
		t.Fatal(err)
	}
	for _, w := range ws {
		if m, err := w.Recv(); err != nil || m.GetPolicy().GetVersion() != 2 {
			t.Fatalf("after the change = %v, %v", m, err)
		}
	}
}

func TestShutdownEndsTheStream(t *testing.T) {
	s, _, _ := load(t, false, fileText(1, ""))
	srv := grpc.NewServer()
	registrypb.RegisterPolicyServiceServer(srv, s)
	lis, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 2)
	go func() { done <- runner.ServeGRPC(ctx, srv, lis) }()
	go func() { done <- s.Run(ctx) }()
	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	w, err := registrypb.NewPolicyServiceClient(conn).WatchPolicy(context.Background(), &registrypb.WatchPolicyRequest{}, grpc.WaitForReady(true))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Recv(); err != nil {
		t.Fatal(err)
	}
	cancel()
	if _, err := w.Recv(); !errors.Is(err, io.EOF) {
		t.Fatalf("the stream ended with %v, want io.EOF", err)
	}
	drain(t, done, 2)
}

// A watcher that cannot take a message is dropped, and nothing waits for it.
func TestASlowWatcherIsDropped(t *testing.T) {
	block := make(chan struct{})
	defer close(block)
	err := sendWithin(context.Background(), 20*time.Millisecond, func() error { <-block; return nil })
	if status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("sendWithin = %v, want ResourceExhausted", err)
	}
	if err := sendWithin(context.Background(), time.Second, func() error { return nil }); err != nil {
		t.Fatalf("a prompt send failed: %v", err)
	}
}

// The reload does not wait on a watcher: Reload returns while a watcher's
// send is blocked, because streams only read the new policy when they wake.
func TestAReloadNeverWaitsOnAWatcher(t *testing.T) {
	s, path, _ := load(t, false, fileText(1, ""))
	// A watcher with no goroutine to serve it at all: only the hub exists.
	_ = s.hub.next()
	write(t, path, fileText(2, ""))
	done := make(chan error, 1)
	go func() { done <- s.Reload() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Reload did not return")
	}
}

// SIGHUP: Trigger makes the running registry read the file now, with no wait
// for the poll (an hour in these tests).
func TestTriggerReloadsWithoutWaitingForThePoll(t *testing.T) {
	s, path, _ := load(t, false, fileText(1, ""))
	w := watch(t, s)
	if _, err := w.Recv(); err != nil {
		t.Fatal(err)
	}
	write(t, path, fileText(2, ""))
	s.Trigger()
	if m, err := w.Recv(); err != nil || m.GetPolicy().GetVersion() != 2 {
		t.Fatalf("after Trigger = %v, %v", m, err)
	}
}

// A Kubernetes ConfigMap changes the file by pointing a symlink at a new
// directory: the file's own modification time need not move, but its content
// does, and each reload reads the content.
func TestAConfigMapStyleSymlinkSwapIsSeen(t *testing.T) {
	dir := t.TempDir()
	v1, v2 := filepath.Join(dir, "..v1"), filepath.Join(dir, "..v2")
	for v, content := range map[string]string{v1: fileText(1, ""), v2: fileText(2, "")} {
		if err := os.Mkdir(v, 0o700); err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(v, "policy.yaml"), content)
	}
	data := filepath.Join(dir, "..data")
	if err := os.Symlink(v1, data); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("..data", "policy.yaml"), filepath.Join(dir, "policy.yaml")); err != nil {
		t.Fatal(err)
	}
	s, err := Load(filepath.Join(dir, "policy.yaml"), Options{Poll: time.Hour}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(dir, "..data_tmp")
	if err := os.Symlink(v2, tmp); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, data); err != nil {
		t.Fatal(err)
	}
	if err := s.Reload(); err != nil || s.Current().Version() != 2 {
		t.Fatalf("Reload = %v, version %d; want version 2", err, s.Current().Version())
	}
}

// drain waits for n runners to end, and logs an error that is not the end of
// the context.
func drain(t *testing.T, done <-chan error, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Log(err)
		}
	}
}
