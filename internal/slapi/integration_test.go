// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

//go:build integration

package slapi

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"google.golang.org/protobuf/proto"

	sl "github.com/segmentrouting/ddte/third_party/cisco-service-layer/gen/go"
)

// TestPublishToJetStream sends one session through a real NATS server and
// reads it back from the stream. It needs DDTE_TEST_NATS_URL.
func TestPublishToJetStream(t *testing.T) {
	url := os.Getenv("DDTE_TEST_NATS_URL")
	if url == "" {
		t.Skip("DDTE_TEST_NATS_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	pub, err := DialNATS(ctx, url, nil, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pub.Close() }()

	sink := NATSSink{Pub: pub, MaxBytes: 1 << 20}
	d := dataMsg(entry(sl.SLBgplsTopoOperation_SL_BGPLS_TOPO_OPERATION_UPDATE, 42))
	// A router name no other run uses keeps reruns against the same server apart.
	router := "it" + time.Now().UTC().Format("150405")
	for i, r := range []Record{
		{Kind: KindStart, Msg: startMsg()},
		{Kind: KindData, Msg: d},
		{Kind: KindEnd, Msg: endMsg()},
	} {
		r.Router, r.Session, r.Seq, r.Time = router, 1, uint64(i+1), time.Now()
		if err := sink.Emit(ctx, r); err != nil {
			t.Fatal(err)
		}
	}

	conn, err := nats.Connect(url)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	js, err := jetstream.New(conn)
	if err != nil {
		t.Fatal(err)
	}
	cons, err := js.OrderedConsumer(ctx, StreamName, jetstream.OrderedConsumerConfig{FilterSubjects: []string{"slapi." + router + ".>"}})
	if err != nil {
		t.Fatal(err)
	}
	for i, kind := range []string{"start", "data", "end"} {
		m, err := cons.Next(jetstream.FetchMaxWait(10 * time.Second))
		if err != nil {
			t.Fatalf("message %d: %v", i, err)
		}
		if m.Subject() != "slapi."+router+"."+kind {
			t.Errorf("message %d subject = %s", i, m.Subject())
		}
		var back sl.SLBgplsTopoNotifMsg
		if err := proto.Unmarshal(m.Data(), &back); err != nil {
			t.Fatal(err)
		}
		if kind == "data" && !proto.Equal(&back, d) {
			t.Errorf("data message changed in transit")
		}
	}
}
