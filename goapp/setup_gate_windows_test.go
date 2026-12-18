package main

import "testing"

func TestSetupGateBlocksConcurrentProfileMutation(t *testing.T) {
	name := setupGateName + ".test-" + newLeaseToken()
	closeGate, err := acquireSetupGate(name)
	if err != nil {
		t.Fatal(err)
	}
	if competing, err := acquireSetupGate(name); err == nil {
		competing()
		closeGate()
		t.Fatal("an installer must not run while the Go profile is open")
	}
	closeGate()
	closeGate, err = acquireSetupGate(name)
	if err != nil {
		t.Fatal(err)
	}
	closeGate()
}
