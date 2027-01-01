package lanes

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/hivecommons/crux/api"
)

// Retention is a survival margin, not a wait: the MaxAge trim the recovery
// phase below needs is forced by dropping the stream's age limit to the
// minimum, so the configured window costs no wall-clock. It still has to
// outlast the near-cap operations between the newest seed publish and its
// redelivery — Claim rereads a redelivered retry from the stream — and
// AckRetention has to outlast the fake clock's lease expiry before the
// final ACK-history check, so it stays generous rather than minimal.
const (
	byteCapacityLedgerLimit = 2000
	byteCapacityRetention   = 15 * time.Second
	byteCapacityGroupCount  = 16
)

func TestByteBoundAdmissionPreservesCompletionAndRecoveryHeadroom(t *testing.T) {
	b := testBroker(t, func(c *Config) {
		c.MaxLedger, c.MaxPending = byteCapacityLedgerLimit, byteCapacityLedgerLimit
		c.Retention, c.AckRetention, c.Lease = byteCapacityRetention, byteCapacityRetention, MinLease
		c.Dedup = MinDedup
		c.RetryDelay, c.MaxRetryDelay = MinRetryDelay, MinRetryDelay
		// Every receipt operation decodes and re-encodes a group state that sits
		// within one delivery of maxStateBytes. Under -race on a loaded CI runner
		// a single near-cap ACK has exceeded DefaultTimeout (#24768); this test
		// checks byte admission, not latency, so give operations the max budget.
		c.Timeout = MaxTimeout
	})
	ctx := context.Background()
	clock := time.Now().UTC().Truncate(time.Second).Add(time.Second - time.Nanosecond)
	b.now = func() time.Time { return clock }
	base, perLease, err := completionBudget()
	if err != nil || base >= maxStateBytes || perLease <= 0 {
		t.Fatal("invalid completion budget", base, perLease, err)
	}
	accepted := (maxStateBytes - base) / perLease
	if accepted >= b.cfg.MaxLedger || accepted < MaxRecoveryBatch {
		t.Fatal("regression must hit the byte limit, not the count limit")
	}
	// Bulk seed valid deliveries through the same durable admission encoder
	// used by Claim, then exercise the actual final Claim at the byte boundary.
	// Every seed the completion sweep below used to ACK one round trip at a
	// time — each ACK a full near-cap group read and rewrite, roughly 750 MB
	// of JSON traffic under -race for the whole ledger — is seeded already
	// completed: admission reserved each lease's worst-case completion bytes,
	// so the seeded state is the one the sweep left behind. The first seed
	// and the newest stay pending as the recovery phase's two expired
	// deliveries, and receipts[2] stays pending for a real completion where
	// the sweep ran, keeping the ACKs the assertions name on the live path.
	state := groupState{Leases: map[uint64]lease{}}
	receipts := []api.LaneReceipt{}
	for n := 0; n < accepted-1; n++ {
		published := publish(t, b, fmt.Sprintf("seed-%d", n), api.LaneWork)
		token, err := newReceipt()
		if err != nil {
			t.Fatal(err)
		}
		state.Cursor = published.Sequence
		seeded := lease{Receipt: token, Project: "atlas",
			Expires: clock.Add(b.cfg.Lease), Attempt: 1}
		if n > 0 && n < accepted-2 && n != 2 {
			seeded.Done, seeded.AckedAt = true, clock
		}
		state.Leases[published.Sequence] = seeded
		receipts = append(receipts, api.LaneReceipt{Sequence: published.Sequence, Receipt: token})
	}
	key := groupKey("shared", "workers")
	if err := b.saveGroup(ctx, key, state, 0); err != nil {
		t.Fatal(err)
	}
	publish(t, b, "last-admitted", api.LaneWork)
	last := claim(t, b, "atlas", "workers")
	entry, err := b.state.Get(ctx, key)
	if err != nil || maxStateBytes-len(entry.Value()) >= perLease {
		t.Fatal("accepted state is not within one delivery of the byte cap", err)
	}
	reservedBytes := len(entry.Value())
	publish(t, b, "not-admitted", api.LaneWork)
	if _, err := b.Claim(ctx, "atlas", "shared", "workers"); !errors.Is(err, ErrCapacity) {
		t.Fatal("claim did not reserve worst-case completion bytes", err)
	}
	if _, err := b.Renew(ctx, "atlas", "shared", "workers", receipt(last)); err != nil {
		t.Fatal("accepted near-cap lease cannot renew", err)
	}
	if err := b.Nack(ctx, "atlas", "shared", "workers", receipt(last)); err != nil {
		t.Fatal("accepted near-cap lease cannot NACK", err)
	}
	clock = clock.Add(b.cfg.RetryDelay + time.Nanosecond)
	retried := claim(t, b, "atlas", "workers")
	if retried.Sequence != last.Sequence {
		t.Fatal("accepted near-cap NACK cannot be redelivered")
	}
	if err := b.Ack(ctx, "atlas", "shared", "workers", receipt(retried)); err != nil {
		t.Fatal("actual near-cap Claim cannot ACK", err)
	}
	// Redeliver the newest seed delivery: retention outlasts the near-cap
	// operations since its publish, so its message is still in the stream
	// for Claim to reread a retry from.
	late := receipts[len(receipts)-1]
	if err := b.Nack(ctx, "atlas", "shared", "workers", late); err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(b.cfg.RetryDelay + time.Nanosecond)
	// The fresh turn must recognize the byte admission limit and still
	// redeliver accepted work instead of repeatedly failing fresh admission.
	retried = claim(t, b, "atlas", "workers")
	if retried.Sequence != late.Sequence {
		t.Fatal("byte-full fresh turn starved an accepted retry")
	}
	if err := b.Nack(ctx, "atlas", "shared", "workers", receipt(retried)); err != nil {
		t.Fatal(err)
	}
	// receipts[0] and the released redelivery above stay unacknowledged as
	// the recovery phase's two expired pending deliveries; every other seed
	// was seeded completed above. Complete one of them for real where the
	// full-ledger sweep used to run, so a near-cap seeded lease still goes
	// through the live ACK path before the reservation check below.
	if err := b.Ack(ctx, "atlas", "shared", "workers", receipts[2]); err != nil {
		t.Fatal("accepted near-cap lease cannot ACK", err)
	}
	entry, err = b.state.Get(ctx, key)
	if err != nil || len(entry.Value()) > reservedBytes {
		t.Fatal("completion consumed previously unreserved bucket bytes", err)
	}
	// Force the MaxAge trim instead of idling out the retention window: the
	// claimed prefix is older than the minimum age the embedded server
	// accepts, so dropping the stream's limit trims it on the next sweep.
	// Restore the configured retention before publishing the work that must
	// survive recovery — the forced-expiry pattern
	// TestExplicitGroupGapRecoverySurvivesResponseLossAndRestart uses.
	info, err := b.streams["shared"].Info(ctx)
	if err != nil {
		t.Fatal(err)
	}
	streamConfig := info.Config
	streamConfig.MaxAge = MinRetention
	if _, err := b.js.UpdateStream(ctx, streamConfig); err != nil {
		t.Fatal(err)
	}
	waitExpiredPrefix(t, b, last.Sequence+1)
	streamConfig.MaxAge = b.cfg.Retention
	if _, err := b.js.UpdateStream(ctx, streamConfig); err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(b.cfg.Lease + time.Nanosecond)
	fresh := publish(t, b, "after-expiry", api.LaneWork)
	in := recoveryRequest(t, b, "atlas", "r")
	if len(in.Expired) != 2 {
		t.Fatalf("pending near-cap deliveries: %+v", in)
	}
	out, err := b.RecoverGroup(ctx, "atlas", "shared", "workers", in)
	if err != nil || len(out.Expirations) != 2 {
		t.Fatal("near-cap missing leases cannot recover", err)
	}
	resumed := claim(t, b, "atlas", "workers")
	if resumed.Sequence != fresh.Sequence {
		t.Fatal("valid later work did not resume")
	}
	if err := b.Ack(ctx, "atlas", "shared", "workers", receipt(resumed)); err != nil {
		t.Fatal(err)
	}
	if err := b.Ack(ctx, "atlas", "shared", "workers", receipts[2]); err != nil {
		t.Fatal("recovery silently discarded unexpired ACK history", err)
	}
}

func TestNamespaceBucketAdmissionReservesExistingGroupsCompletionBytes(t *testing.T) {
	b := testBroker(t, func(c *Config) {
		c.MaxKVBytes = 2 * maxStateBytes
		c.RetryDelay, c.MaxRetryDelay = MinRetryDelay, MinRetryDelay
		for n := 0; n < byteCapacityGroupCount; n++ {
			c.Lanes[0].Groups[fmt.Sprintf("bounded-%d", n)] = []string{"atlas"}
		}
	})
	ctx := context.Background()
	publish(t, b, "shared-work", api.LaneWork)
	claims := map[string]api.LaneClaim{}
	full := false
	for n := 0; n < byteCapacityGroupCount; n++ {
		group := fmt.Sprintf("bounded-%d", n)
		c, err := b.Claim(ctx, "atlas", "shared", group)
		if err != nil {
			if !errors.Is(err, ErrUnavailable) {
				t.Fatal("unexpected bucket admission error", err)
			}
			full = true
			break
		}
		claims[group] = c
	}
	if !full || len(claims) < 2 {
		t.Fatal("regression did not fill bounded namespace storage")
	}
	stream, err := b.js.Stream(ctx, "KV_"+b.cfg.Namespace+"_state")
	if err != nil {
		t.Fatal(err)
	}
	before, err := stream.Info(ctx)
	if err != nil {
		t.Fatal(err)
	}
	pendingGroup := ""
	var pendingClaim api.LaneClaim
	for group, c := range claims {
		if _, err := b.Renew(ctx, "atlas", "shared", group, receipt(c)); err != nil {
			t.Fatal("another group's admission consumed renewal headroom", err)
		}
		if pendingGroup == "" {
			pendingGroup, pendingClaim = group, c
			continue
		}
		if err := b.Ack(ctx, "atlas", "shared", group, receipt(c)); err != nil {
			t.Fatal("another group's admission consumed completion headroom", err)
		}
	}
	after, err := stream.Info(ctx)
	if err != nil || after.State.Bytes > before.State.Bytes {
		t.Fatal("completion grew total bucket bytes despite reservation", err)
	}
	clock := time.Now().UTC()
	b.now = func() time.Time { return clock }
	if err := b.Nack(ctx, "atlas", "shared", pendingGroup, receipt(pendingClaim)); err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(b.cfg.RetryDelay + time.Nanosecond)
	retried := claim(t, b, "atlas", pendingGroup)
	if err := b.Nack(ctx, "atlas", "shared", pendingGroup, receipt(retried)); err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(b.cfg.RetryDelay + time.Nanosecond)
	publish(t, b, "fresh-while-bucket-full", api.LaneWork)
	if _, err := b.Claim(ctx, "atlas", "shared", pendingGroup); !errors.Is(err, ErrUnavailable) {
		t.Fatal("regression requires failed fresh value-growth admission", err)
	}
	retried = claim(t, b, "atlas", pendingGroup)
	if retried.Sequence != pendingClaim.Sequence {
		t.Fatal("failed fresh admission permanently blocked accepted retry")
	}
	if err := b.Ack(ctx, "atlas", "shared", pendingGroup, receipt(retried)); err != nil {
		t.Fatal("accepted retry could not complete in full bucket", err)
	}
}
