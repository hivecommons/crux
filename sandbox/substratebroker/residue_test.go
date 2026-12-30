package substratebroker

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// The install hook, the status recorder's write paths, the public-error text,
// the write-slot timeout and the signature verifier's refusal arms serve the
// handler and hive's host wiring; this package's own suite never exercised
// them directly, so the function-coverage gate scored them below its floor
// (crux#595). These tests close that residue.

// SetInstall publishes hive's running broker and CurrentInstall reads it back
// until it is withdrawn; kicks in other processes see none of this.
func TestInstallPublishesAndWithdraws(t *testing.T) {
	if got := CurrentInstall(); got != nil {
		t.Fatalf("CurrentInstall before anything publishes = %+v, want nil", got)
	}
	in := &Install{
		Registry:      &Registry{},
		Host:          "broker.hive.example.test",
		Port:          8443,
		Audience:      testAudience,
		TokenLifetime: time.Minute,
		Atespaces:     []string{testAtespace},
	}
	SetInstall(in)
	t.Cleanup(func() { SetInstall(nil) })
	if got := CurrentInstall(); got != in {
		t.Fatalf("CurrentInstall = %+v, want the published install", got)
	}
	SetInstall(nil)
	if got := CurrentInstall(); got != nil {
		t.Fatalf("CurrentInstall after withdraw = %+v, want nil", got)
	}
}

// The status recorder defaults a bare Write to 200, keeps the first
// WriteHeader status over any later one, and unwraps to the writer it wraps
// (http.ResponseController depends on that).
func TestStatusRecorderRecordsStatusAndUnwraps(t *testing.T) {
	inner := httptest.NewRecorder()
	rec := &statusRecorder{ResponseWriter: inner}
	if _, err := rec.Write([]byte("body")); err != nil {
		t.Fatalf("bare Write: %v", err)
	}
	if rec.status != http.StatusOK {
		t.Fatalf("status after a bare Write = %d, want %d", rec.status, http.StatusOK)
	}
	if inner.Code != http.StatusOK {
		t.Fatalf("inner status = %d, want %d", inner.Code, http.StatusOK)
	}

	inner = httptest.NewRecorder()
	rec = &statusRecorder{ResponseWriter: inner}
	rec.WriteHeader(http.StatusForbidden)
	rec.WriteHeader(http.StatusOK) // ignored: the first status wins
	if _, err := rec.Write(nil); err != nil {
		t.Fatalf("Write after WriteHeader: %v", err)
	}
	if rec.status != http.StatusForbidden {
		t.Fatalf("status = %d, want the first %d", rec.status, http.StatusForbidden)
	}
	if inner.Code != http.StatusForbidden {
		t.Fatalf("inner status = %d, want the first %d", inner.Code, http.StatusForbidden)
	}
	if rec.Unwrap() != inner {
		t.Fatalf("Unwrap did not return the wrapped writer")
	}
}

// A PublicError shows its reason alone when it wraps no cause, and
// "reason: cause" when it wraps one.
func TestPublicErrorText(t *testing.T) {
	plain := &PublicError{Reason: "review-only kick"}
	if got := plain.Error(); got != "review-only kick" {
		t.Fatalf("Error without a cause = %q", got)
	}
	if got := plain.Unwrap(); got != nil {
		t.Fatalf("Unwrap without a cause = %v, want nil", got)
	}
	cause := errors.New("schema mismatch")
	wrapped := &PublicError{Reason: "gate failed", Err: cause}
	if got := wrapped.Error(); got != "gate failed: schema mismatch" {
		t.Fatalf("Error with a cause = %q", got)
	}
	if got := wrapped.Unwrap(); !errors.Is(got, cause) {
		t.Fatalf("Unwrap = %v, want the cause", got)
	}
}

// The write slot is one-per-kick: a second taker does not wait past the end
// of the kick's context, and the slot is free again once the taker releases.
func TestLockWriteGivesUpWhenTheKickContextEnds(t *testing.T) {
	lk := &liveKick{write: make(chan struct{}, 1)}
	if err := lk.lockWrite(context.Background()); err != nil {
		t.Fatalf("first lockWrite: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := lk.lockWrite(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("lockWrite on an ended kick = %v, want context.Canceled", err)
	}
	lk.unlockWrite()
	if err := lk.lockWrite(context.Background()); err != nil {
		t.Fatalf("lockWrite after release: %v", err)
	}
}

// verifySignature refuses every arm it can meet: a short or wrong ES256
// signature, a key whose algorithm does not match its type, a wrong RS256
// signature, and a public key of any other type.
func TestVerifySignatureRefusesEveryWrongArm(t *testing.T) {
	ec, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	rs, err := rsa.GenerateKey(rand.Reader, testRSABits)
	if err != nil {
		t.Fatal(err)
	}
	const input = "header.claims"
	digest := sha256.Sum256([]byte(input))
	r, s, err := ecdsa.Sign(rand.Reader, ec, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	goodES := append(r.FillBytes(make([]byte, es256CoordLen)), s.FillBytes(make([]byte, es256CoordLen))...)
	goodRS, err := rsa.SignPKCS1v15(rand.Reader, rs, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	// A zero r/s pair has ES256's length but cannot verify.
	zeroES := make([]byte, es256SignatureLen)

	for _, tc := range []struct {
		name string
		key  verifyKey
		sig  []byte
		want error
	}{
		{"good ES256", verifyKey{alg: algES256, pub: &ec.PublicKey}, goodES, nil},
		{"good RS256", verifyKey{alg: algRS256, pub: &rs.PublicKey}, goodRS, nil},
		{"short ES256 signature", verifyKey{alg: algES256, pub: &ec.PublicKey}, goodES[:es256CoordLen], ErrSignature},
		{"wrong ES256 signature", verifyKey{alg: algES256, pub: &ec.PublicKey}, zeroES, ErrSignature},
		{"EC key named RS256", verifyKey{alg: algRS256, pub: &ec.PublicKey}, goodRS, ErrSignature},
		{"RSA key named ES256", verifyKey{alg: algES256, pub: &rs.PublicKey}, goodES, ErrSignature},
		{"wrong RS256 signature", verifyKey{alg: algRS256, pub: &rs.PublicKey}, make([]byte, len(goodRS)), ErrSignature},
		{"key of another type", verifyKey{alg: algES256, pub: ed25519.PublicKey(make([]byte, ed25519.PublicKeySize))}, goodES, ErrSignature},
	} {
		err := verifySignature(tc.key, input, tc.sig)
		if !errors.Is(err, tc.want) {
			t.Fatalf("%s: verifySignature err = %v, want %v", tc.name, err, tc.want)
		}
	}
}
