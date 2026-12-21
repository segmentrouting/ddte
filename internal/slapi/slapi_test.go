// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DSDN Authors

package slapi

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"

	sl "github.com/segmentrouting/dsdn/third_party/cisco-service-layer/gen/go"
)

func startMsg() *sl.SLBgplsTopoNotifMsg {
	return &sl.SLBgplsTopoNotifMsg{Event: &sl.SLBgplsTopoNotifMsg_Start{Start: &sl.SLBgplsTopoStartMarker{}}}
}

func endMsg() *sl.SLBgplsTopoNotifMsg {
	return &sl.SLBgplsTopoNotifMsg{Event: &sl.SLBgplsTopoNotifMsg_End{End: &sl.SLBgplsTopoEndMarker{}}}
}

func entry(op sl.SLBgplsTopoOperation, id uint64) *sl.SLBgplsTopoEntry {
	return &sl.SLBgplsTopoEntry{
		Operation: op,
		Data:      &sl.SLBgplsTopoData{InstanceId: &sl.SLBgplsTopoInstanceId{Identifier: id}},
	}
}

func dataMsg(es ...*sl.SLBgplsTopoEntry) *sl.SLBgplsTopoNotifMsg {
	return &sl.SLBgplsTopoNotifMsg{Event: &sl.SLBgplsTopoNotifMsg_Data{Data: &sl.SLBgplsTopoNotif{Entries: es}}}
}

func statusMsg(s sl.SLErrorStatus_SLErrno) *sl.SLBgplsTopoNotifMsg {
	return &sl.SLBgplsTopoNotifMsg{Event: &sl.SLBgplsTopoNotifMsg_ErrStatus{ErrStatus: &sl.SLErrorStatus{Status: s}}}
}

// step is one thing a fake stream does: deliver a message or fail.
type step struct {
	msg *sl.SLBgplsTopoNotifMsg
	err error
}

type fakeStream struct{ steps []step }

func (f *fakeStream) Recv() (*sl.SLBgplsTopoNotifMsg, error) {
	if len(f.steps) == 0 {
		return nil, io.EOF
	}
	s := f.steps[0]
	f.steps = f.steps[1:]
	return s.msg, s.err
}
func (f *fakeStream) Close() error { return nil }

// fakeSub hands out one scripted stream per subscription, then fails.
type fakeSub struct {
	sessions [][]step
	n        int
}

func (f *fakeSub) Subscribe(context.Context) (Stream, error) {
	if f.n >= len(f.sessions) {
		return nil, errors.New("connection refused")
	}
	f.n++
	return &fakeStream{steps: f.sessions[f.n-1]}, nil
}

type spySink struct {
	recs []Record
	err  error
}

func (s *spySink) Emit(_ context.Context, r Record) error {
	if s.err != nil {
		return s.err
	}
	s.recs = append(s.recs, r)
	return nil
}

var t0 = time.Date(2026, 12, 16, 1, 0, 0, 0, time.UTC)

// run drives a collector until it has waited n times, and returns the waits.
func run(t *testing.T, sub Subscriber, sinks []Sink, n int) ([]time.Duration, error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var waits []time.Duration
	c := &Collector{
		Router: "xrd16", Sub: sub, Sinks: sinks,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now: func() time.Time { return t0 },
		Wait: func(ctx context.Context, d time.Duration) error {
			waits = append(waits, d)
			if len(waits) >= n {
				cancel()
			}
			return ctx.Err()
		},
	}
	return waits, c.Run(ctx)
}

func TestCollectorSessions(t *testing.T) {
	sub := &fakeSub{sessions: [][]step{
		{{msg: statusMsg(sl.SLErrorStatus_SL_SUCCESS)}, {msg: startMsg()}, {msg: dataMsg(entry(sl.SLBgplsTopoOperation_SL_BGPLS_TOPO_OPERATION_UPDATE, 1))}, {msg: endMsg()}, {err: errors.New("reset")}},
		{{msg: startMsg()}, {msg: endMsg()}},
	}}
	spy := &spySink{}
	waits, err := run(t, sub, []Sink{spy}, 3)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Run = %v, want context.Canceled", err)
	}
	type rec struct {
		session, seq uint64
		kind         Kind
	}
	var got []rec
	for _, r := range spy.recs {
		if r.Router != "xrd16" || !r.Time.Equal(t0) {
			t.Errorf("record %+v has the wrong router or time", r)
		}
		got = append(got, rec{r.Session, r.Seq, r.Kind})
	}
	want := []rec{
		{1, 1, KindConnect}, {1, 2, KindStatus}, {1, 3, KindStart}, {1, 4, KindData}, {1, 5, KindEnd}, {1, 6, KindDisconnect},
		{2, 1, KindConnect}, {2, 2, KindStart}, {2, 3, KindEnd}, {2, 4, KindDisconnect},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("records\n got %v\nwant %v", got, want)
	}
	if spy.recs[5].Err != "reset" {
		t.Errorf("disconnect reason = %q", spy.recs[5].Err)
	}
	// Both sessions reached an End marker, so the backoff starts over; the third
	// attempt cannot connect and the wait grows.
	if want := []time.Duration{time.Second, time.Second, 2 * time.Second}; !reflect.DeepEqual(waits, want) {
		t.Errorf("waits = %v, want %v", waits, want)
	}
}

func TestBackoffGrowsAndCaps(t *testing.T) {
	waits, err := run(t, &fakeSub{}, nil, 9)
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	want := []time.Duration{1, 2, 4, 8, 16, 32, 60, 60, 60}
	for i, w := range want {
		if waits[i] != w*time.Second {
			t.Fatalf("waits = %v", waits)
		}
	}
}

func TestErrorStatusEndsTheSession(t *testing.T) {
	sub := &fakeSub{sessions: [][]step{{{msg: statusMsg(sl.SLErrorStatus_SL_EAGAIN)}, {msg: startMsg()}}}}
	spy := &spySink{}
	if _, err := run(t, sub, []Sink{spy}, 1); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	var kinds []Kind
	for _, r := range spy.recs {
		kinds = append(kinds, r.Kind)
	}
	// The start message after the error is never read.
	if want := []Kind{KindConnect, KindError}; !reflect.DeepEqual(kinds, want) {
		t.Errorf("kinds = %v, want %v", kinds, want)
	}
	if !strings.Contains(spy.recs[1].Err, "SL_EAGAIN") {
		t.Errorf("error reason = %q", spy.recs[1].Err)
	}
}

func TestFatalSinkErrorStopsTheCollector(t *testing.T) {
	boom := errors.New("disk full")
	sub := &fakeSub{sessions: [][]step{{{msg: startMsg()}}}}
	_, err := run(t, sub, []Sink{&spySink{err: Fatal(boom)}}, 5)
	if !errors.Is(err, boom) {
		t.Fatalf("Run = %v, want the sink's error", err)
	}
}

func TestPlainSinkErrorResubscribes(t *testing.T) {
	sub := &fakeSub{sessions: [][]step{{{msg: startMsg()}}, {{msg: startMsg()}}}}
	waits, err := run(t, sub, []Sink{&spySink{err: errors.New("nats down")}}, 2)
	if !errors.Is(err, context.Canceled) || len(waits) != 2 || sub.n != 2 {
		t.Fatalf("err %v, waits %v, subscriptions %d", err, waits, sub.n)
	}
}

func TestSplit(t *testing.T) {
	var es []*sl.SLBgplsTopoEntry
	for i := uint64(1); i <= 20; i++ {
		es = append(es, entry(sl.SLBgplsTopoOperation_SL_BGPLS_TOPO_OPERATION_UPDATE, i))
	}
	m := dataMsg(es...)
	one := proto.Size(dataMsg(es[0]))

	if got := split(m, proto.Size(m)); len(got) != 1 || got[0] != m {
		t.Error("data that fits must come back as it is")
	}
	parts := split(m, one*5)
	if len(parts) < 4 {
		t.Fatalf("split into %d parts", len(parts))
	}
	var ids []uint64
	for _, p := range parts {
		if proto.Size(p) > one*5 {
			t.Errorf("part of %d bytes exceeds the limit %d", proto.Size(p), one*5)
		}
		for _, e := range p.GetData().GetEntries() {
			ids = append(ids, e.GetData().GetInstanceId().GetIdentifier())
		}
	}
	for i, id := range ids {
		if id != uint64(i+1) {
			t.Fatalf("entries out of order or lost: %v", ids)
		}
	}
	if got := split(dataMsg(es[0]), 1); len(got) != 1 {
		t.Error("a single entry cannot be divided")
	}
	if got := split(startMsg(), 1); len(got) != 1 {
		t.Error("markers are never split")
	}
}

type spyPub struct {
	msgs []*nats.Msg
	err  error
}

func (s *spyPub) PublishMsg(_ context.Context, m *nats.Msg) error {
	if s.err != nil {
		return s.err
	}
	s.msgs = append(s.msgs, m)
	return nil
}

func TestNATSSink(t *testing.T) {
	pub := &spyPub{}
	sink := NATSSink{Pub: pub, MaxBytes: 1 << 20}
	base := Record{Time: t0, Router: "xrd16", Session: 3, Seq: 7}
	for _, k := range []Kind{KindConnect, KindStatus, KindDisconnect, KindError} {
		r := base
		r.Kind = k
		if err := sink.Emit(context.Background(), r); err != nil {
			t.Fatal(err)
		}
	}
	if len(pub.msgs) != 0 {
		t.Fatalf("%d messages published for kinds that stay local", len(pub.msgs))
	}

	r := base
	r.Kind, r.Msg = KindData, dataMsg(entry(sl.SLBgplsTopoOperation_SL_BGPLS_TOPO_OPERATION_DELETE, 9))
	if err := sink.Emit(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	m := pub.msgs[0]
	if m.Subject != "slapi.xrd16.data" {
		t.Errorf("subject = %s", m.Subject)
	}
	for h, want := range map[string]string{HeaderRouter: "xrd16", HeaderSession: "3", HeaderSeq: "7", HeaderObservedAt: "2026-12-16T01:00:00Z"} {
		if got := m.Header.Get(h); got != want {
			t.Errorf("header %s = %q, want %q", h, got, want)
		}
	}
	var back sl.SLBgplsTopoNotifMsg
	if err := proto.Unmarshal(m.Data, &back); err != nil || !proto.Equal(&back, r.Msg) {
		t.Errorf("payload does not decode to the message: %v", err)
	}

	pub.err = errors.New("no acknowledgement")
	if err := sink.Emit(context.Background(), r); err == nil {
		t.Error("a failed publish must be reported")
	}
}

func TestNATSSinkSplitsLargeData(t *testing.T) {
	var es []*sl.SLBgplsTopoEntry
	for i := uint64(1); i <= 10; i++ {
		es = append(es, entry(sl.SLBgplsTopoOperation_SL_BGPLS_TOPO_OPERATION_UPDATE, i))
	}
	pub := &spyPub{}
	sink := NATSSink{Pub: pub, MaxBytes: proto.Size(dataMsg(es[0])) * 3}
	if err := sink.Emit(context.Background(), Record{Router: "r", Kind: KindData, Msg: dataMsg(es...), Time: t0}); err != nil {
		t.Fatal(err)
	}
	if len(pub.msgs) < 3 {
		t.Fatalf("published %d messages", len(pub.msgs))
	}
	var ids []uint64
	for _, m := range pub.msgs {
		if m.Header.Get(HeaderRouter) != "r" || m.Subject != "slapi.r.data" {
			t.Errorf("message %s lost its headers or subject", m.Subject)
		}
		var back sl.SLBgplsTopoNotifMsg
		if err := proto.Unmarshal(m.Data, &back); err != nil {
			t.Fatal(err)
		}
		for _, e := range back.GetData().GetEntries() {
			ids = append(ids, e.GetData().GetInstanceId().GetIdentifier())
		}
	}
	if len(ids) != 10 || ids[0] != 1 || ids[9] != 10 {
		t.Errorf("entries after splitting: %v", ids)
	}
}

func TestCaptureRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	sink := NewCaptureSink(&buf)
	in := []Record{
		{Time: t0, Router: "xrd16", Session: 1, Seq: 1, Kind: KindConnect},
		{Time: t0, Router: "xrd16", Session: 1, Seq: 2, Kind: KindStart, Msg: startMsg()},
		{Time: t0.Add(time.Second), Router: "xrd16", Session: 1, Seq: 3, Kind: KindData, Msg: dataMsg(entry(sl.SLBgplsTopoOperation_SL_BGPLS_TOPO_OPERATION_UPDATE, 1<<40))},
		{Time: t0.Add(2 * time.Second), Router: "xrd16", Session: 1, Seq: 4, Kind: KindDisconnect, Err: "reset"},
	}
	for _, r := range in {
		if err := sink.Emit(context.Background(), r); err != nil {
			t.Fatal(err)
		}
	}
	if n := strings.Count(buf.String(), "\n"); n != len(in) {
		t.Fatalf("%d lines for %d records", n, len(in))
	}
	out, err := ReadCapture(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != len(in) {
		t.Fatalf("read %d records", len(out))
	}
	for i := range in {
		a, b := in[i], out[i]
		if !a.Time.Equal(b.Time) || a.Router != b.Router || a.Session != b.Session || a.Seq != b.Seq || a.Kind != b.Kind || a.Err != b.Err || !proto.Equal(a.Msg, b.Msg) {
			t.Errorf("record %d changed:\n in %+v\nout %+v", i, a, b)
		}
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("no space left on device") }

func TestCaptureWriteFailureIsFatal(t *testing.T) {
	err := NewCaptureSink(failWriter{}).Emit(context.Background(), Record{Kind: KindConnect})
	var f fatalError
	if !errors.As(err, &f) {
		t.Fatalf("err = %v, want a fatal error", err)
	}
}

func TestReadCaptureReportsTheBadLine(t *testing.T) {
	_, err := ReadCapture(strings.NewReader("{}\nnot json\n"))
	if err == nil || !strings.Contains(err.Error(), "line 2") {
		t.Fatalf("err = %v", err)
	}
}

// fakeServer streams a fixed script to every subscriber.
type fakeServer struct {
	sl.UnimplementedSLBgplsTopoServer
	script []*sl.SLBgplsTopoNotifMsg
	gotReq *sl.SLBgplsTopoNotifReqMsg
	gotMD  metadata.MD
}

func (f *fakeServer) SLBgplsTopoNotifStream(req *sl.SLBgplsTopoNotifReqMsg, s sl.SLBgplsTopo_SLBgplsTopoNotifStreamServer) error {
	f.gotReq = req
	f.gotMD, _ = metadata.FromIncomingContext(s.Context())
	for _, m := range f.script {
		if err := s.Send(m); err != nil {
			return err
		}
	}
	<-s.Context().Done()
	return nil
}

func TestGRPCSubscriber(t *testing.T) {
	srvImpl := &fakeServer{script: []*sl.SLBgplsTopoNotifMsg{startMsg(), dataMsg(entry(sl.SLBgplsTopoOperation_SL_BGPLS_TOPO_OPERATION_UPDATE, 5)), endMsg()}}
	lis := bufconn.Listen(1 << 20)
	srv := grpc.NewServer()
	sl.RegisterSLBgplsTopoServer(srv, srvImpl)
	go func() { _ = srv.Serve(lis) }()
	defer srv.Stop()

	sub := GRPCSubscriber{Addr: "passthrough:///bufnet", Dial: []grpc.DialOption{
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st, err := sub.Subscribe(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range srvImpl.script {
		got, err := st.Recv()
		if err != nil {
			t.Fatalf("message %d: %v", i, err)
		}
		if !proto.Equal(got, want) {
			t.Errorf("message %d = %v, want %v", i, got, want)
		}
	}
	if err := st.Close(); err != nil {
		t.Logf("close: %v", err)
	}
	if len(srvImpl.gotReq.GetMatch()) != 0 {
		t.Errorf("request has match filters %v; the collector asks for everything", srvImpl.gotReq.GetMatch())
	}
}

func TestGRPCSubscriberCredentials(t *testing.T) {
	srvImpl := &fakeServer{script: []*sl.SLBgplsTopoNotifMsg{startMsg()}}
	lis := bufconn.Listen(1 << 20)
	srv := grpc.NewServer()
	sl.RegisterSLBgplsTopoServer(srv, srvImpl)
	go func() { _ = srv.Serve(lis) }()
	defer srv.Stop()

	sub := GRPCSubscriber{Addr: "passthrough:///bufnet", Username: "lab", Password: "pw", Dial: []grpc.DialOption{
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st, err := sub.Subscribe(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Recv(); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()
	if got := srvImpl.gotMD.Get("username"); len(got) != 1 || got[0] != "lab" {
		t.Errorf("username metadata = %v", got)
	}
	if got := srvImpl.gotMD.Get("password"); len(got) != 1 || got[0] != "pw" {
		t.Errorf("password metadata = %v", got)
	}
}

func TestConfigCredentials(t *testing.T) {
	parse := func(env map[string]string, args ...string) (Config, error) {
		return ParseConfig(args, func(k string) string { return env[k] }, nil, io.Discard)
	}
	both := map[string]string{"DSDN_SLAPI_USERNAME": "lab-user", "DSDN_SLAPI_PASSWORD": "s3cret-value"}
	cases := []struct {
		name string
		env  map[string]string
		args []string
		want string
	}{
		{"credentials over TLS with skip-verify", both, []string{"-routers", "r1=10.0.0.1:57777", "-sl-tls-skip-verify", "-capture", "c"}, ""},
		{"username alone", map[string]string{"DSDN_SLAPI_USERNAME": "u"}, []string{"-routers", "r1=10.0.0.1:1", "-capture", "c"}, "together"},
		{"credentials over plaintext off loopback", both, []string{"-routers", "r1=10.0.0.1:1", "-sl-insecure", "-allow-non-loopback", "-capture", "c"}, "never sent over plaintext"},
		{"credentials over plaintext on loopback", both, []string{"-routers", "r1=127.0.0.1:1", "-sl-insecure", "-capture", "c"}, ""},
		{"skip-verify with plaintext", nil, []string{"-routers", "r1=127.0.0.1:1", "-sl-insecure", "-sl-tls-skip-verify", "-capture", "c"}, "conflicts"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := parse(tc.env, tc.args...)
			switch {
			case tc.want == "" && err != nil:
				t.Errorf("unexpected error: %v", err)
			case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
				t.Errorf("error = %v, want one containing %q", err, tc.want)
			}
			if err != nil && (strings.Contains(err.Error(), cfg.SLPassword) && cfg.SLPassword != "") {
				t.Errorf("error leaks the password: %v", err)
			}
		})
	}
}

func TestConfig(t *testing.T) {
	good := func(args ...string) error {
		_, err := ParseConfig(args, func(string) string { return "" }, nil, io.Discard)
		return err
	}
	cases := []struct {
		name string
		args []string
		want string // substring of the error; empty means valid
	}{
		{"capture only, loopback plaintext", []string{"-routers", "r1=127.0.0.1:57777", "-sl-insecure", "-capture", "c.jsonl"}, ""},
		{"nats and TLS to routers", []string{"-routers", "r1=10.0.0.1:57777,r2=10.0.0.2:57777", "-nats-url", "nats://127.0.0.1:4222"}, ""},
		{"no routers", []string{"-capture", "c"}, "no routers"},
		{"nothing to do", []string{"-routers", "r1=127.0.0.1:1"}, "nothing to do"},
		{"bad router name", []string{"-routers", "r.1=127.0.0.1:1", "-capture", "c"}, "letters, digits"},
		{"no port", []string{"-routers", "r1=10.0.0.1", "-capture", "c"}, "r1"},
		{"duplicate", []string{"-routers", "r1=127.0.0.1:1,r1=127.0.0.1:2", "-capture", "c"}, "twice"},
		{"plaintext off loopback", []string{"-routers", "r1=10.0.0.1:57777", "-sl-insecure", "-capture", "c"}, "allow-non-loopback"},
		{"plaintext off loopback, allowed", []string{"-routers", "r1=10.0.0.1:57777", "-sl-insecure", "-allow-non-loopback", "-capture", "c"}, ""},
		{"insecure with TLS settings", []string{"-routers", "r1=127.0.0.1:1", "-sl-insecure", "-sl-tls-ca", "ca.pem", "-capture", "c"}, "conflicts"},
		{"client cert without key", []string{"-routers", "r1=127.0.0.1:1", "-sl-tls-cert", "c.pem", "-capture", "c"}, "together"},
		{"plaintext NATS off loopback", []string{"-routers", "r1=127.0.0.1:1", "-nats-url", "nats://10.0.0.5:4222"}, "not loopback"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := good(tc.args...)
			switch {
			case tc.want == "" && err != nil:
				t.Errorf("unexpected error: %v", err)
			case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
				t.Errorf("error = %v, want one containing %q", err, tc.want)
			}
		})
	}
}

func TestConfigEnvironment(t *testing.T) {
	env := map[string]string{"DSDN_SLAPI_ROUTERS": "r1=127.0.0.1:57777", "DSDN_SLAPI_CAPTURE": "env.jsonl", "DSDN_SLAPI_SL_INSECURE": "true"}
	cfg, err := ParseConfig([]string{"-capture", "flag.jsonl"}, func(k string) string { return env[k] }, nil, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Capture != "flag.jsonl" || !cfg.SLInsecure || cfg.MaxMessageBytes != 512<<10 {
		t.Errorf("config = %+v", cfg)
	}
}
