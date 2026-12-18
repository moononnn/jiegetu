package main

import "testing"

func TestVideoStartTimeout(t *testing.T) {
	for _, mode := range []string{"starting", "recording", "paused", "saving", "unsaved", "failed"} {
		session := &videoSession{mode: mode}
		shell := &webShell{video: session}
		shell.expireVideoStart(session)
		if mode == "starting" {
			if shell.video != session || session.mode != "failed" {
				t.Fatal("timeout must leave a failed indicator that can be closed")
			}
			svc := &videoService{shell: shell}
			if ok, _ := svc.State(map[string]any{"state": "recording"}); ok || session.mode != "failed" {
				t.Fatal("late recording acknowledgement revived a timed out session")
			}
		} else if session.mode != mode {
			t.Fatalf("timeout interrupted %s", mode)
		}
	}
	old, next := &videoSession{mode: "starting"}, &videoSession{mode: "starting"}
	shell := &webShell{video: next}
	shell.expireVideoStart(old)
	if next.mode != "starting" || old.mode != "starting" {
		t.Fatal("stale timer affected a different session")
	}
	next.closed = true
	shell.expireVideoStart(next)
	if next.mode != "starting" {
		t.Fatal("timer affected closed session")
	}
}
