package lanes

import (
	"context"
	"testing"
	"time"
)

// Connected must surface a broker outage: Open reconnects forever, so a
// dead NATS server is a steady state the process sits in while every lane
// operation fails, and a health check needs to see it (#237).
func TestConnectedReportsBrokerOutage(t *testing.T) {
	s, _ := testServer(t)
	cfg := testConfig(s.ClientURL())
	cfg.Timeout = MaxTimeout
	b, err := Open(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Close)
	if !b.Connected() {
		t.Fatal("broker over a live server should report connected")
	}
	var missing *Broker
	if missing.Connected() {
		t.Fatal("nil broker should report disconnected")
	}
	s.Shutdown()
	s.WaitForShutdown()
	deadline := time.Now().Add(testWait)
	for b.Connected() {
		if time.Now().After(deadline) {
			t.Fatal("broker never noticed the server went away")
		}
		time.Sleep(fixturePoll)
	}
}
