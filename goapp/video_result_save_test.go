package main

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo"
	"goapp/internal/settings"
)

// 这一组用例只测「录制收尾拿到的原片不会丢」：不建任何窗口，剪辑页用已有的
// 编辑占位让它必定打开失败，另存框换成假实现。

// newVideoRound 搭一轮已经录完、结果还没落盘的录制。
func newVideoRound(t *testing.T, folder string) (*webShell, *videoSession) {
	t.Helper()
	session := &videoSession{token: "round-1", mode: "saving", plan: videoPlan{}}
	shell := &webShell{video: session, profile: &previewProfile{state: settings.Settings{SaveFolder: folder}}}
	return shell, session
}

// stubSaveDialog 把系统另存框换成假实现，返回调用计数与「当前会选哪条路径」。
func stubSaveDialog(t *testing.T, pick *string) *int {
	t.Helper()
	old := saveDialogFunc
	t.Cleanup(func() { saveDialogFunc = old })
	calls := 0
	saveDialogFunc = func(options mygo.SaveDialogOptions) (string, error) {
		calls++
		return *pick, nil
	}
	return &calls
}

func TestVideoEditorUnexpectedCloseVsDiscard(t *testing.T) {
	for _, discard := range []bool{false, true} {
		folder := t.TempDir()
		shell, owner := newVideoRound(t, folder)
		original := []byte("original")
		owner.result = &videoRecordingResult{bytes: original, extension: "webm"}
		editor := &videoEditorSession{owner: owner, original: original}
		shell.videoEditor = editor
		shell.handoffVideoToEditor(owner)
		if shell.video != nil || owner.mode != "editing" {
			t.Fatal("recorder still active after handoff")
		}
		if discard {
			_, _ = (&videoEditorService{shell: shell}).Close(true)
		}
		shell.videoEditorClosed(editor)
		if discard {
			if shell.video != nil || owner.result != nil || !owner.closed {
				t.Fatal("discarded clip revived")
			}
			continue
		}
		if shell.video != owner || owner.mode != "unsaved" {
			t.Fatal("unexpected close lost recording")
		}
		pick := filepath.Join(folder, "recovered.webm")
		stubSaveDialog(t, &pick)
		ok, err := (&videoService{shell: shell}).RetrySave()
		data, readErr := os.ReadFile(pick)
		if !ok || err != nil || readErr != nil || !bytes.Equal(data, original) {
			t.Fatalf("recovery: %v %v %v", ok, err, readErr)
		}
	}
}

func TestVideoFailedStartRejectsLateResult(t *testing.T) {
	shell, owner := newVideoRound(t, t.TempDir())
	owner.mode = "failed"
	shell.videoEditor = &videoEditorSession{}
	pick := ""
	calls := stubSaveDialog(t, &pick)
	_, _ = (&videoService{shell: shell}).Result(videoResultPayload([]byte("late")))
	if owner.result != nil || *calls != 0 || owner.mode != "failed" {
		t.Fatal("late result accepted after timeout")
	}
}

func videoResultPayload(data []byte) map[string]any {
	return map[string]any{
		"bytes":     base64.StdEncoding.EncodeToString(data),
		"mimeType":  "video/webm",
		"extension": "webm",
	}
}

func videoSessionState(session *videoSession) (pending *videoRecordingResult, mode string) {
	session.mu.Lock()
	defer session.mu.Unlock()
	return session.result, session.mode
}

// 剪辑页打不开时，原片必须还在这一轮里：录制窗不收，另存框直接顶上。
func TestVideoResultKeepsRecordingWhenEditorFails(t *testing.T) {
	folder := t.TempDir()
	shell, session := newVideoRound(t, folder)
	placeholder := &videoEditorSession{}
	shell.videoEditor = placeholder
	picked := ""
	calls := stubSaveDialog(t, &picked)
	original := []byte("synthetic recording")

	result, err := (&videoService{shell: shell}).Result(videoResultPayload(original))
	if err != nil {
		t.Fatalf("result: %v", err)
	}
	if result["saved"] != false || result["canceled"] != true {
		t.Fatalf("取消保存后应保留原片：%v", result)
	}
	if *calls != 1 {
		t.Fatalf("剪辑页打不开就该落到原片保存，另存框调用 %d 次", *calls)
	}
	if shell.video != session {
		t.Fatal("剪辑页还没打开就先把录制窗收了，原片没救")
	}
	if shell.videoEditor != placeholder {
		t.Fatal("保存原片不该动剪辑会话")
	}
	pending, mode := videoSessionState(session)
	if pending == nil || !bytes.Equal(pending.bytes, original) {
		t.Fatalf("原片没留在这一轮里：%v", pending)
	}
	if mode != "unsaved" {
		t.Fatalf("取消保存后相位是 %q，浮条该显示未保存", mode)
	}
}

// 写盘失败（同名文件已存在）同样保留原片，并复用排他写，不冒用剪辑会话。
func TestVideoResultSaveFailureKeepsOriginal(t *testing.T) {
	folder := t.TempDir()
	shell, session := newVideoRound(t, folder)
	placeholder := &videoEditorSession{}
	shell.videoEditor = placeholder
	existing := filepath.Join(folder, "existing.webm")
	if err := os.WriteFile(existing, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	picked := existing
	stubSaveDialog(t, &picked)
	original := []byte("synthetic recording")

	result, err := (&videoService{shell: shell}).Result(videoResultPayload(original))
	if err != nil {
		t.Fatalf("result: %v", err)
	}
	if result["saved"] != false || result["code"] != "disk-exists" {
		t.Fatalf("同名文件应报 disk-exists：%v", result)
	}
	if shell.video != session || shell.videoEditor != placeholder {
		t.Fatal("写失败不该收录制窗，也不该碰剪辑会话")
	}
	pending, _ := videoSessionState(session)
	if pending == nil || !bytes.Equal(pending.bytes, original) {
		t.Fatal("写失败后原片丢了")
	}
	if data, err := os.ReadFile(existing); err != nil || string(data) != "keep" {
		t.Fatalf("已有文件被改了：%s, %v", data, err)
	}
}

// RetrySave 用同一份原片重试：写成功才收尾，收尾后再重试要明确说没有结果。
func TestVideoRetrySaveWritesOriginalAfterCancel(t *testing.T) {
	folder := t.TempDir()
	shell, session := newVideoRound(t, folder)
	shell.videoEditor = &videoEditorSession{}
	picked := ""
	stubSaveDialog(t, &picked)
	svc := &videoService{shell: shell}
	original := []byte("synthetic recording")

	if _, err := svc.Result(videoResultPayload(original)); err != nil {
		t.Fatalf("result: %v", err)
	}
	target := filepath.Join(folder, "again.webm")
	picked = target
	ok, err := svc.RetrySave()
	if err != nil || !ok {
		t.Fatalf("重试保存：%v, %v", ok, err)
	}
	if data, err := os.ReadFile(target); err != nil || !bytes.Equal(data, original) {
		t.Fatalf("重试保存写出的内容不对：%v, %v", data, err)
	}
	if shell.video != nil {
		t.Fatal("保存成功后这一轮还没收尾")
	}
	if pending, _ := videoSessionState(session); pending != nil {
		t.Fatal("收尾后还留着原片")
	}
	if ok, err = svc.RetrySave(); err == nil || ok {
		t.Fatalf("没有结果时重试应拒绝：%v, %v", ok, err)
	}
}

// 浮条的 retry-save 与录制页的 RetrySave 共用同一份待保存原片。
func TestVideoActionRetrySaveUsesSamePendingResult(t *testing.T) {
	folder := t.TempDir()
	shell, _ := newVideoRound(t, folder)
	shell.videoEditor = &videoEditorSession{}
	picked := ""
	calls := stubSaveDialog(t, &picked)
	svc := &videoService{shell: shell}
	original := []byte("synthetic recording")

	if _, err := svc.Result(videoResultPayload(original)); err != nil {
		t.Fatalf("result: %v", err)
	}
	before := *calls
	target := filepath.Join(folder, "from-indicator.webm")
	picked = target
	ok, err := svc.Action("retry-save", nil)
	if err != nil || !ok {
		t.Fatalf("浮条重试：%v, %v", ok, err)
	}
	if *calls != before+1 {
		t.Fatalf("浮条重试没走保存：调用 %d 次", *calls)
	}
	if data, err := os.ReadFile(target); err != nil || !bytes.Equal(data, original) {
		t.Fatalf("浮条重试写出的内容不对：%v, %v", data, err)
	}
	if shell.video != nil {
		t.Fatal("浮条重试成功后这一轮还没收尾")
	}
}

// 同一轮录制上报两次结果：第二份不再收，也不再弹一次另存框。
func TestVideoResultIgnoresDuplicatePayload(t *testing.T) {
	folder := t.TempDir()
	shell, session := newVideoRound(t, folder)
	shell.videoEditor = &videoEditorSession{}
	picked := ""
	calls := stubSaveDialog(t, &picked)
	svc := &videoService{shell: shell}
	original := []byte("synthetic recording")

	if _, err := svc.Result(videoResultPayload(original)); err != nil {
		t.Fatalf("result: %v", err)
	}
	before := *calls
	result, err := svc.Result(videoResultPayload([]byte("second take")))
	if err != nil {
		t.Fatalf("重复上报：%v", err)
	}
	if result["saved"] != false || *calls != before {
		t.Fatalf("重复上报又走了一遍保存：%v，调用 %d 次", result, *calls)
	}
	if pending, _ := videoSessionState(session); pending == nil || !bytes.Equal(pending.bytes, original) {
		t.Fatal("重复上报把第一份原片换掉了")
	}
}

// 另存框还开着的时候这一轮被收掉：回调已经过期，不能再写盘、不能再收尾。
func TestVideoSaveIgnoresRoundEndedDuringDialog(t *testing.T) {
	folder := t.TempDir()
	shell, session := newVideoRound(t, folder)
	shell.videoEditor = &videoEditorSession{}
	target := filepath.Join(folder, "stale.webm")
	old := saveDialogFunc
	t.Cleanup(func() { saveDialogFunc = old })
	saveDialogFunc = func(mygo.SaveDialogOptions) (string, error) {
		shell.video = nil
		session.mu.Lock()
		session.closed = true
		session.mu.Unlock()
		return target, nil
	}

	result, err := (&videoService{shell: shell}).Result(videoResultPayload([]byte("synthetic recording")))
	if err != nil {
		t.Fatalf("result: %v", err)
	}
	if result["saved"] != false || result["canceled"] != true {
		t.Fatalf("过期回调不该报保存成功：%v", result)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("过期回调仍然写盘：%v", err)
	}
	if shell.video != nil {
		t.Fatal("过期回调把已经结束的轮次又塞回去了")
	}
}
