package main

import "testing"

func TestEditorExitConfirmationKeepsDraftWithoutValidReply(t *testing.T) {
	doc := &editorDoc{token: "document"}
	prompt := &exitPrompt{id: "prompt", choice: make(chan string, 1)}
	s := &webShell{editor: doc, exitPrompt: prompt}
	editor := &editorService{shell: s}
	if _, err := editor.ReplyExitConfirmation("unrelated", "discard"); err == nil {
		t.Fatal("accepted an unrelated prompt")
	}
	if _, err := editor.ReplyExitConfirmation("prompt", "discard"); err == nil {
		t.Fatal("accepted a discard before the prompt was shown")
	}
	if ok, err := editor.ReplyExitConfirmation("prompt", "ready"); !ok || err != nil {
		t.Fatalf("ready: %t, %v", ok, err)
	}
	if ok, err := editor.ReplyExitConfirmation("prompt", "keep"); !ok || err != nil {
		t.Fatalf("keep: %t, %v", ok, err)
	}
	select {
	case choice := <-prompt.choice:
		if choice != "keep" {
			t.Fatalf("choice = %q", choice)
		}
	default:
		t.Fatal("confirmed choice never reached the prompt")
	}
	if exit, err := editor.RequestExit("document", "escape-key"); exit || err != nil || s.editor != doc {
		t.Fatalf("missing window must leave the draft be: %t, %v", exit, err)
	}
}
