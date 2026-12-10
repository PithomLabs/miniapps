package main

import (
	"testing"
)

// coreClient dispatches on scheme: https takes the remote edge
// client, loopback takes the local client, misuse fails closed.
func TestCoreClientSelection(t *testing.T) {
	if _, err := coreClient("http://127.0.0.1:8082", "boot-1"); err != nil {
		t.Errorf("loopback refused: %v", err)
	}
	if _, err := coreClient("https://demo-1.fly.dev/_agent", "boot-1"); err != nil {
		t.Errorf("https edge refused: %v", err)
	}
	for _, raw := range []string{
		"http://demo-1.fly.dev/_agent", // remote http: neither ctor takes it
		"https://127.0.0.1:8082/",      // loopback https: neither ctor takes it
		"://bad",
		"",
	} {
		if _, err := coreClient(raw, "boot-1"); err == nil {
			t.Errorf("accepted %q", raw)
		}
	}
	if _, err := coreClient("https://demo-1.fly.dev/_agent", ""); err == nil {
		t.Error("accepted empty bootstrap")
	}
}
