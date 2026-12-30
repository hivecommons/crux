package lanes

import (
	"bytes"
	"log/slog"
	"testing"
)

// Closes crux#595's lanes residue: ConnectionState's nil and live arms and the
// logger plumbing (SetLogger/logger) around the nil-means-discard contract.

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
