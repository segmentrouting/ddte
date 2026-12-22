// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

//go:build integration

package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
	"github.com/segmentrouting/ddte/internal/dataset"
	"github.com/segmentrouting/ddte/internal/topology"
	"github.com/segmentrouting/ddte/internal/topology/gobmp"
)

// The tests need a Postgres, for example the apache/age image the project CI
// uses, given as DDTE_TEST_POSTGRES_DSN. Each test works in its own schema.
const dsnEnv = "DDTE_TEST_POSTGRES_DSN"

var schemaCounter atomic.Int64

var epoch = time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)

// clock returns times that advance one second per call, so retention tests
// need no real clock.
func clock() func() time.Time {
	var n atomic.Int64
	return func() time.Time { return epoch.Add(time.Duration(n.Add(1)) * time.Second) }
}

func dsn(t *testing.T) string {
	t.Helper()
	d := os.Getenv(dsnEnv)
	if d == "" {
		t.Fatalf("set %s to run the store integration tests", dsnEnv)
	}
	return d
}

// newSchema returns a schema name unique to this test and drops it at the end.
func newSchema(t *testing.T) string {
	t.Helper()
	name := fmt.Sprintf("t_%d_%d", os.Getpid(), schemaCounter.Add(1))
	t.Cleanup(func() {
		conn, err := pgx.Connect(context.Background(), dsn(t))
		if err != nil {
			t.Errorf("cleanup: %v", err)
			return
		}
		defer func() { _ = conn.Close(context.Background()) }() // nothing to lose on close
		if _, err := conn.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+name+" CASCADE"); err != nil {
			t.Errorf("cleanup: %v", err)
		}
	})
	return name
}

func openIn(t *testing.T, schema string) *Store {
	t.Helper()
	s, err := Open(context.Background(), Options{DSN: dsn(t), Schema: schema, Now: clock()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

func open(t *testing.T) *Store { return openIn(t, newSchema(t)) }

func nodeElem(key string, layers ...topologypb.Layer) *topologypb.Element {
	if len(layers) == 0 {
		layers = []topologypb.Layer{topologypb.Layer_LAYER_IGP_V6, topologypb.Layer_LAYER_COMPOSITE_V6}
	}
	return &topologypb.Element{Layers: layers, Kind: &topologypb.Element_Node{Node: &topologypb.Node{Key: key, Name: key}}}
}

func linkElem(key string) *topologypb.Element {
	return &topologypb.Element{Layers: []topologypb.Layer{topologypb.Layer_LAYER_IGP_V4}, Kind: &topologypb.Element_Link{Link: &topologypb.Link{Key: key, IgpMetric: 10}}}
}

func up(e *topologypb.Element) topology.Change {
	return topology.Change{Op: topologypb.ChangeOp_CHANGE_OP_UPSERT, Element: e, Source: "test", ObservedAt: epoch}
}

func del(e *topologypb.Element) topology.Change {
	return topology.Change{Op: topologypb.ChangeOp_CHANGE_OP_DELETE, Element: e, Source: "test"}
}

func apply(t *testing.T, s *Store, cs ...topology.Change) []*topologypb.TopologyChange {
	t.Helper()
	out, err := s.Apply(context.Background(), cs)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func seqOf(t *testing.T, s *Store) uint64 {
	t.Helper()
	n, err := s.Sequence(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func snapshot(t *testing.T, s *Store, layers []topologypb.Layer, chunk int) (uint64, []*topologypb.Element, int) {
	t.Helper()
	var all []*topologypb.Element
	var seq uint64
	chunks := 0
	err := s.Snapshot(context.Background(), layers, chunk, func(sq uint64, es []*topologypb.Element, last bool) error {
		if chunks > 0 && sq != seq {
			t.Errorf("chunk sequence %d differs from %d", sq, seq)
		}
		seq = sq
		chunks++
		all = append(all, es...)
		if last && len(es) > chunk {
			t.Errorf("chunk of %d exceeds %d", len(es), chunk)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return seq, all, chunks
}

func TestUpsertIsIdempotentAndDeleteIsATombstone(t *testing.T) {
	s := open(t)
	n := nodeElem("0_a")
	if ch := apply(t, s, up(n)); len(ch) != 1 || ch[0].Sequence != 1 || ch[0].Op != topologypb.ChangeOp_CHANGE_OP_UPSERT || ch[0].Source != "test" {
		t.Fatalf("first upsert = %v", ch)
	}
	if ch := apply(t, s, up(n)); len(ch) != 0 || seqOf(t, s) != 1 {
		t.Fatalf("unchanged upsert produced %v, sequence %d", ch, seqOf(t, s))
	}
	n2 := nodeElem("0_a")
	n2.GetNode().Name = "renamed"
	if ch := apply(t, s, up(n2)); len(ch) != 1 || ch[0].Sequence != 2 {
		t.Fatalf("changed upsert = %v", ch)
	}
	ch := apply(t, s, del(n))
	if len(ch) != 1 || ch[0].Sequence != 3 || ch[0].Op != topologypb.ChangeOp_CHANGE_OP_DELETE || ch[0].Element.GetNode().Name != "renamed" {
		t.Fatalf("delete = %v (the tombstone should carry the removed element)", ch)
	}
	if ch := apply(t, s, del(n)); len(ch) != 0 || seqOf(t, s) != 3 {
		t.Fatalf("deleting a missing element produced %v", ch)
	}
	if _, els, _ := snapshot(t, s, nil, 10); len(els) != 0 {
		t.Fatalf("elements after delete = %d", len(els))
	}
}

func TestFailedBatchLeavesNoGap(t *testing.T) {
	s := open(t)
	apply(t, s, up(nodeElem("0_a")))
	bad := &topologypb.Element{Kind: &topologypb.Element_Node{Node: &topologypb.Node{}}} // empty key
	if _, err := s.Apply(context.Background(), []topology.Change{up(nodeElem("0_b")), up(bad)}); err == nil {
		t.Fatal("expected an error for an element with no key")
	}
	if seqOf(t, s) != 1 {
		t.Fatalf("sequence = %d after a failed batch, want 1", seqOf(t, s))
	}
	if _, els, _ := snapshot(t, s, nil, 10); len(els) != 1 {
		t.Fatalf("%d elements; the failed batch must write nothing", len(els))
	}
	if ch := apply(t, s, up(nodeElem("0_b"))); ch[0].Sequence != 2 {
		t.Fatalf("next sequence = %d, want 2 (no gap)", ch[0].Sequence)
	}
}

func TestSequencesAreGaplessUnderConcurrentWriters(t *testing.T) {
	schema := newSchema(t)
	a, b := openIn(t, schema), openIn(t, schema)
	const per = 25
	var wg sync.WaitGroup
	var mu sync.Mutex
	var seqs []uint64
	for w, s := range []*Store{a, b} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < per; i++ {
				ch, err := s.Apply(context.Background(), []topology.Change{up(nodeElem(fmt.Sprintf("0_w%d_%d", w, i)))})
				if err != nil {
					t.Error(err)
					return
				}
				mu.Lock()
				seqs = append(seqs, ch[0].Sequence)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	sort.Slice(seqs, func(i, j int) bool { return seqs[i] < seqs[j] })
	for i, sq := range seqs {
		if sq != uint64(i+1) {
			t.Fatalf("sequences = %v; want 1..%d with no gap or repeat", seqs, 2*per)
		}
	}
}

func TestSnapshotFiltersByLayerAndChunks(t *testing.T) {
	s := open(t)
	apply(t, s,
		up(nodeElem("0_a")), up(nodeElem("0_b")), up(nodeElem("0_c")),
		up(linkElem("l1")), up(linkElem("l2")))
	seq, all, chunks := snapshot(t, s, nil, 2)
	if seq != 5 || len(all) != 5 || chunks != 3 {
		t.Fatalf("sequence %d, %d elements in %d chunks; want 5 in 3", seq, len(all), chunks)
	}
	_, v4, _ := snapshot(t, s, []topologypb.Layer{topologypb.Layer_LAYER_IGP_V4}, 10)
	if len(v4) != 2 || v4[0].GetLink() == nil {
		t.Fatalf("IGP_V4 snapshot = %v", v4)
	}
	_, both, _ := snapshot(t, s, []topologypb.Layer{topologypb.Layer_LAYER_IGP_V4, topologypb.Layer_LAYER_COMPOSITE_V6}, 10)
	if len(both) != 5 {
		t.Fatalf("two-layer snapshot has %d elements, want 5", len(both))
	}
	empty := open(t)
	if sq, els, ch := snapshot(t, empty, nil, 10); sq != 0 || len(els) != 0 || ch != 1 {
		t.Fatalf("empty store: sequence %d, %d elements, %d chunks; want one empty chunk", sq, len(els), ch)
	}
}

func TestChangesAreInclusiveFilteredAndBounded(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	apply(t, s, up(nodeElem("0_a")), up(linkElem("l1")), up(nodeElem("0_b")))
	ch, next, err := s.Changes(ctx, 2, nil, 10)
	if err != nil || len(ch) != 2 || ch[0].Sequence != 2 || ch[1].Sequence != 3 || next != 4 {
		t.Fatalf("from 2 = %v, next %d, %v", ch, next, err)
	}
	if ch, next, err = s.Changes(ctx, 0, nil, 2); err != nil || len(ch) != 2 || ch[0].Sequence != 1 || next != 3 {
		t.Fatalf("from 0, limit 2 = %v, next %d, %v", ch, next, err)
	}
	// A layer filter skips sequences; next still moves past everything looked at.
	if ch, next, err = s.Changes(ctx, 1, []topologypb.Layer{topologypb.Layer_LAYER_IGP_V4}, 10); err != nil || len(ch) != 1 || ch[0].Sequence != 2 || next != 4 {
		t.Fatalf("layer-filtered = %v, next %d, %v", ch, next, err)
	}
	if ch, next, err = s.Changes(ctx, 3, []topologypb.Layer{topologypb.Layer_LAYER_IGP_V4}, 10); err != nil || len(ch) != 0 || next != 4 {
		t.Fatalf("filtered, nothing matching = %v, next %d, %v", ch, next, err)
	}
	if ch, next, err = s.Changes(ctx, 4, nil, 10); err != nil || len(ch) != 0 || next != 4 {
		t.Fatalf("caught up = %v, next %d, %v", ch, next, err)
	}
	if _, _, err = s.Changes(ctx, 5, nil, 10); !errors.Is(err, ErrAhead) {
		t.Fatalf("from 5 = %v, want ErrAhead", err)
	}
}

func TestOutboxResumesAndPruneKeepsUnpublished(t *testing.T) {
	ctx := context.Background()
	schema := newSchema(t)
	s := openIn(t, schema)
	apply(t, s, up(nodeElem("0_a")), up(nodeElem("0_b")), up(nodeElem("0_c")))
	un, err := s.Unpublished(ctx, 10)
	if err != nil || len(un) != 3 {
		t.Fatalf("unpublished = %v, %v", un, err)
	}
	if err := s.MarkPublished(ctx, 2); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkPublished(ctx, 1); err != nil { // never moves backwards
		t.Fatal(err)
	}
	if err := s.MarkPublished(ctx, 9); !errors.Is(err, ErrAhead) {
		t.Fatalf("publishing an unassigned sequence = %v, want ErrAhead", err)
	}
	s.Close()
	// A new process resumes from the same place.
	s = openIn(t, schema)
	if un, err = s.Unpublished(ctx, 10); err != nil || len(un) != 1 || un[0].Sequence != 3 {
		t.Fatalf("after restart unpublished = %v, %v", un, err)
	}
	// Pruning everything old keeps what the publisher has not confirmed.
	removed, err := s.Prune(ctx, epoch.Add(24*time.Hour))
	if err != nil || removed != 2 {
		t.Fatalf("pruned %d, %v; want 2 (sequences 1 and 2 are published)", removed, err)
	}
	if _, _, err := s.Changes(ctx, 1, nil, 10); !errors.Is(err, ErrTooOld) {
		t.Fatalf("pruned sequence = %v, want ErrTooOld", err)
	}
	if ch, _, err := s.Changes(ctx, 3, nil, 10); err != nil || len(ch) != 1 {
		t.Fatalf("retained change = %v, %v", ch, err)
	}
	// With everything published the log can be emptied, and sequences go on.
	if err := s.MarkPublished(ctx, 3); err != nil {
		t.Fatal(err)
	}
	if removed, err = s.Prune(ctx, epoch.Add(24*time.Hour)); err != nil || removed != 1 {
		t.Fatalf("second prune = %d, %v", removed, err)
	}
	if ch, _, err := s.Changes(ctx, 4, nil, 10); err != nil || len(ch) != 0 {
		t.Fatalf("empty log from next sequence = %v, %v", ch, err)
	}
	if ch := apply(t, s, up(nodeElem("0_d"))); ch[0].Sequence != 4 {
		t.Fatalf("sequence after prune = %d, want 4", ch[0].Sequence)
	}
}

func str(v string) *commonpb.AttributeValue {
	return &commonpb.AttributeValue{Value: &commonpb.AttributeValue_StringValue{StringValue: v}}
}

func TestOperatorValuesPendingThenApplied(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	set := func(as ...Assignment) (uint32, uint32, []*topologypb.TopologyChange) {
		a, p, ch, err := s.SetValues(ctx, as)
		if err != nil {
			t.Fatal(err)
		}
		return a, p, ch
	}
	// The element does not exist yet: the value is held, nothing is published.
	a, p, ch := set(Assignment{"0_a", "country", str("BEL")})
	if a != 0 || p != 1 || len(ch) != 0 || seqOf(t, s) != 0 {
		t.Fatalf("applied %d pending %d changes %d sequence %d; want 0 1 0 0", a, p, len(ch), seqOf(t, s))
	}
	// The element arrives and picks the value up in the same change.
	ch = apply(t, s, up(nodeElem("0_a")))
	if len(ch) != 1 || ch[0].Element.GetNode().Attributes["country"].GetStringValue() != "BEL" {
		t.Fatalf("arrival = %v", ch)
	}
	// A collector re-advertisement does not clear it.
	renamed := nodeElem("0_a")
	renamed.GetNode().Name = "r"
	ch = apply(t, s, up(renamed))
	if len(ch) != 1 || ch[0].Element.GetNode().Attributes["country"].GetStringValue() != "BEL" {
		t.Fatalf("re-advertisement = %v", ch)
	}
	// Setting a value on an existing element is applied and is an upsert.
	a, p, ch = set(Assignment{"0_a", "country", str("NLD")}, Assignment{"0_a", "tier", str("gold")}, Assignment{"0_zz", "country", str("FRA")})
	if a != 2 || p != 1 || len(ch) != 1 || ch[0].Source != "operator" {
		t.Fatalf("applied %d pending %d changes %v", a, p, ch)
	}
	if got := ch[0].Element.GetNode(); got.Name != "r" || got.Attributes["country"].GetStringValue() != "NLD" || got.Attributes["tier"].GetStringValue() != "gold" {
		t.Fatalf("merged element = %v (collector fields must survive)", got)
	}
	// The same value again changes nothing.
	if a, _, ch = set(Assignment{"0_a", "country", str("NLD")}); a != 1 || len(ch) != 0 {
		t.Fatalf("repeat: applied %d, changes %v", a, ch)
	}
	// Values outlive the element: delete it, bring it back, they return.
	apply(t, s, del(renamed))
	ch = apply(t, s, up(renamed))
	if len(ch) != 1 || ch[0].Element.GetNode().Attributes["country"].GetStringValue() != "NLD" {
		t.Fatalf("after re-adding = %v", ch)
	}
	// A BGP node takes attributes too.
	bgp := &topologypb.Element{Layers: []topologypb.Layer{topologypb.Layer_LAYER_COMPOSITE_V4}, Kind: &topologypb.Element_BgpNode{BgpNode: &topologypb.BgpNode{Key: "100_x", Asn: 100}}}
	apply(t, s, up(bgp))
	a, p, ch = set(Assignment{"100_x", "country", str("USA")})
	if a != 1 || p != 0 || len(ch) != 1 || ch[0].Element.GetBgpNode().Attributes["country"].GetStringValue() != "USA" {
		t.Fatalf("BGP node: applied %d pending %d changes %v", a, p, ch)
	}
	// So does a prefix, and a value set before it arrives is held, then applied.
	a, p, ch = set(Assignment{"pfx_x", "region", str("emea")})
	if a != 0 || p != 1 || len(ch) != 0 {
		t.Fatalf("prefix before arrival: applied %d pending %d changes %v", a, p, ch)
	}
	pfx := &topologypb.Element{Layers: []topologypb.Layer{topologypb.Layer_LAYER_IGP_V6}, Kind: &topologypb.Element_Prefix{Prefix: &topologypb.Prefix{Key: "pfx_x", Prefix: "fc00:0:1::", Length: 48}}}
	ch = apply(t, s, up(pfx))
	if len(ch) != 1 || ch[0].Element.GetPrefix().Attributes["region"].GetStringValue() != "emea" {
		t.Fatalf("prefix arrival = %v", ch)
	}
	a, p, ch = set(Assignment{"pfx_x", "region", str("apac")})
	if a != 1 || p != 0 || len(ch) != 1 || ch[0].Element.GetPrefix().Attributes["region"].GetStringValue() != "apac" {
		t.Fatalf("prefix: applied %d pending %d changes %v", a, p, ch)
	}
}

func TestMigrations(t *testing.T) {
	schema := newSchema(t)
	s := openIn(t, schema)
	apply(t, s, up(nodeElem("0_a")))
	s.Close()
	s = openIn(t, schema) // reopening migrates nothing and keeps the data
	if seqOf(t, s) != 1 {
		t.Fatal("reopening lost data")
	}
	conn, err := pgx.Connect(context.Background(), dsn(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(context.Background()) }() // nothing to lose on close
	if _, err := conn.Exec(context.Background(), "INSERT INTO "+schema+".schema_migrations (version) VALUES (999)"); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(context.Background(), Options{DSN: dsn(t), Schema: schema}); err == nil || !strings.Contains(err.Error(), "newer") {
		t.Fatalf("opening a newer database = %v, want a refusal", err)
	}
	if _, err := Open(context.Background(), Options{DSN: dsn(t), Schema: "Bad-Name"}); err == nil {
		t.Fatal("expected a refusal for a schema name that is not a plain identifier")
	}
}

// feedDataset replays a dataset into the store the way the service does after
// a restart: a fresh adapter applies the whole feed as one batch, and only the
// net change reaches the store.
func feedDataset(t *testing.T, s *Store, name string) *gobmp.Normalizer {
	t.Helper()
	n := gobmp.New(nil)
	var msgs []topology.Message
	dir := filepath.Join("..", "..", "..", "lab", "datasets", name, "gobmp")
	for _, tp := range dataset.Topics() {
		err := dataset.EachMessage(filepath.Join(dir, dataset.FileName(tp.Name)), func(b []byte) error {
			msgs = append(msgs, topology.Message{Topic: tp.Name, Payload: append([]byte(nil), b...)})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	ch, err := n.ApplyBatch(msgs)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Apply(context.Background(), ch); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestRestartRebuildsTheSameState is the store half of the WP3 acceptance
// criteria: the store matches the manifest, replaying twice changes nothing,
// and a restart (an empty adapter replaying into the surviving store) changes
// nothing either.
func TestMatchesManifestReplaysAndRestarts(t *testing.T) {
	const name = "srv6-labs-22"
	ctx := context.Background()
	schema := newSchema(t)
	s := openIn(t, schema)
	n := feedDataset(t, s, name)
	seq, els, _ := snapshot(t, s, nil, 100)

	m, err := dataset.LoadManifest(filepath.Join("..", "..", "..", "lab", "datasets", name, "manifest.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var nodes, bgpNodes, links0, links2 int
	for _, e := range els {
		switch k := e.GetKind().(type) {
		case *topologypb.Element_Node:
			nodes++
		case *topologypb.Element_BgpNode:
			bgpNodes++
		case *topologypb.Element_Link:
			if k.Link.MtId == 2 {
				links2++
			} else {
				links0++
			}
		}
	}
	if nodes != m.Model.IGPRouters || bgpNodes != m.Model.BGPNodes || links0 != m.Model.ISISLinks.MT0 || links2 != m.Model.ISISLinks.MT2 {
		t.Fatalf("store holds %d nodes, %d BGP nodes, %d/%d links; manifest says %d, %d, %d/%d",
			nodes, bgpNodes, links0, links2, m.Model.IGPRouters, m.Model.BGPNodes, m.Model.ISISLinks.MT0, m.Model.ISISLinks.MT2)
	}
	if !sameAsAdapter(els, n.Elements()) {
		t.Fatal("the store's snapshot differs from the adapter's state")
	}

	// Replaying twice changes nothing.
	feedDataset(t, s, name)
	if got := seqOf(t, s); got != seq {
		t.Fatalf("sequence moved from %d to %d on replay", seq, got)
	}

	// A restart: a new store handle and an empty adapter replaying the feed.
	s.Close()
	s = openIn(t, schema)
	feedDataset(t, s, name)
	seq2, els2, _ := snapshot(t, s, nil, 100)
	if seq2 != seq || !sameAsAdapter(els, els2) {
		t.Fatalf("restart changed the state: sequence %d -> %d", seq, seq2)
	}
	// Every change is in the log, in order, with no gap.
	all, _, err := s.Changes(ctx, 1, nil, int(seq)+10)
	if err != nil || uint64(len(all)) != seq {
		t.Fatalf("log has %d changes (%v), want %d", len(all), err, seq)
	}
	for i, c := range all {
		if c.Sequence != uint64(i+1) {
			t.Fatalf("log entry %d has sequence %d", i, c.Sequence)
		}
	}
}

func sameAsAdapter(a, b []*topologypb.Element) bool {
	if len(a) != len(b) {
		return false
	}
	key := func(e *topologypb.Element) string { k, id, _ := kindAndKey(e); return k + "/" + id }
	sort.Slice(a, func(i, j int) bool { return key(a[i]) < key(a[j]) })
	sort.Slice(b, func(i, j int) bool { return key(b[i]) < key(b[j]) })
	for i := range a {
		if !proto.Equal(a[i], b[i]) {
			return false
		}
	}
	return true
}
