package lanes

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/hivecommons/crux/api"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

// Closes crux#595's lanes residue: ConnectionState's nil and live arms and the
// logger plumbing (SetLogger/logger) around the nil-means-discard contract,
// retireMissing's verdicts on a message the stream still holds and on a
// stream read that fails outright, and initialize's refusal of a lane stream
// whose configuration was changed behind the broker's back.

func TestConnectionStateNilLiveAndClosed(t *testing.T) {
	var nilBroker *Broker
	if state, connected := nilBroker.ConnectionState(); state != "disconnected" || connected {
		t.Fatalf("nil broker = %q, %v", state, connected)
	}
	if state, connected := (&Broker{}).ConnectionState(); state != "disconnected" || connected {
		t.Fatalf("connectionless broker = %q, %v", state, connected)
	}
	b := testBroker(t, nil)
	if state, connected := b.ConnectionState(); state != "connected" || !connected {
		t.Fatalf("live broker = %q, %v", state, connected)
	}
	b.Close()
	if state, connected := b.ConnectionState(); state != "closed" || connected {
		t.Fatalf("closed broker = %q, %v", state, connected)
	}
}

func TestSetLoggerNilDiscardsAndReplaces(t *testing.T) {
	b := &Broker{}
	if b.logger() != noopLogger {
		t.Fatal("unset logger is not the discard default")
	}
	var buf bytes.Buffer
	own := slog.New(slog.NewTextHandler(&buf, nil))
	b.SetLogger(own)
	if b.logger() != own {
		t.Fatal("SetLogger did not install the logger")
	}
	b.SetLogger(nil)
	if b.logger() != noopLogger {
		t.Fatal("SetLogger(nil) did not restore the discard logger")
	}
}

// retireMissing must refuse a sequence the stream still retains (ErrCursor,
// the lease untouched) and surface a failed stream read as a backend error
// rather than a verdict, the two arms only a direct call reaches —
// RecoverGroup wraps every call it makes in an earlier refusal.
func TestRetireMissingRetainedAndFailedReads(t *testing.T) {
	b := testBroker(t, nil)
	ctx := context.Background()
	pub, err := b.Publish(ctx, "atlas", "shared", api.LanePublish{ID: "retire-residue", Kind: api.LaneEvent, Schema: "v1", Payload: []byte(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	state := &groupState{Leases: map[uint64]lease{pub.Sequence: {Receipt: "retire-residue", Project: "atlas", Expires: now.Add(-time.Minute), Attempt: 1}}}
	if _, err := b.retireMissing(ctx, state, "shared", pub.Sequence, pub.Sequence+1, now); !errors.Is(err, ErrCursor) {
		t.Fatalf("retiring a sequence the stream still retains: %v, want ErrCursor", err)
	}
	if _, ok := state.Leases[pub.Sequence]; !ok {
		t.Fatal("a refused retire removed the lease")
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := b.retireMissing(canceled, state, "shared", pub.Sequence, pub.Sequence+1, now); err == nil || errors.Is(err, ErrCursor) || errors.Is(err, ErrStale) {
		t.Fatalf("retiring over a failed stream read: %v, want a backend error", err)
	}
}

// initialize's per-lane stream check: a stream someone reconfigured behind
// the broker's back is a conflict naming the stream, never a silent reuse of
// whatever limits the squatter left in place.
func TestOpenRefusesADivergentLaneStream(t *testing.T) {
	s, _ := testServer(t)
	cfg := testConfig(s.ClientURL())
	// Open bounds the whole JetStream bootstrap by cfg.Timeout, and this
	// test builds the same-sized bootstrap as testBroker's, which raised its
	// budget after those round trips overran DefaultTimeout under -race
	// (#24768, #25139, #25270). A deadline here would surface as an
	// ErrUnavailable, not the asserted ErrConflict.
	cfg.Timeout = MaxTimeout
	name := (&Broker{cfg: cfg}).streamName("shared")
	subject := (&Broker{cfg: cfg}).subject("shared")
	nc, err := nats.Connect(s.ClientURL())
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	js, err := jetstream.New(nc)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := js.CreateStream(context.Background(), jetstream.StreamConfig{
		Name: name, Subjects: []string{subject + "*"}, Storage: jetstream.FileStorage,
		Retention: jetstream.LimitsPolicy, MaxAge: cfg.Retention + time.Hour,
	}); err != nil {
		t.Fatal(err)
	}
	b, err := Open(context.Background(), cfg)
	if b != nil {
		b.Close()
	}
	if !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "stream configuration differs") {
		t.Fatalf("Open over a divergent lane stream: %v, want a stream conflict", err)
	}
}
