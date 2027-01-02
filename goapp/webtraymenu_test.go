package main

import (
	"path/filepath"
	"testing"
	"time"

	"goapp/internal/settings"
)

func newTrayMenuTestShell(t *testing.T) *webShell {
	t.Helper()
	state := settings.Defaults()
	state.Hotkey = "F1"
	state.Clipboard.Enabled = true
	state.Clipboard.Paused = true
	state.Clipboard.Hotkey = "Ctrl+Alt+V"
	return &webShell{profile: &previewProfile{file: filepath.Join(t.TempDir(), "settings.json"), state: state}}
}

// 状态只拿菜单要的字段：快捷键文案、能否完成长截图、上一张、剪贴板相位。
func TestTrayMenuStateReflectsSettings(t *testing.T) {
	shell := newTrayMenuTestShell(t)
	got := shell.trayMenuState()
	if got.HotkeyLabel != "F1" {
		t.Errorf("快捷键文案 = %q，想要 F1", got.HotkeyLabel)
	}
	if got.HotkeyRegistered {
		t.Error("没注册热键时不该报已注册")
	}
	if got.CanFinishScroll {
		t.Error("没有长截图会话时不该能完成")
	}
	if got.HasLastFile {
		t.Error("还没截过图时不该有上一张")
	}
	if got.ClipboardHotkey != "Ctrl + Alt + V" {
		t.Errorf("剪贴板快捷键文案 = %q", got.ClipboardHotkey)
	}
	if !got.ClipboardEnabled || !got.ClipboardPaused {
		t.Errorf("剪贴板相位 = enabled %v paused %v", got.ClipboardEnabled, got.ClipboardPaused)
	}
}

// 有进行中的长截图会话时可完成；注册热键后热键算已注册。
func TestTrayMenuStateCanFinishScroll(t *testing.T) {
	shell := newTrayMenuTestShell(t)
	shell.hk = &hotkeyController{acc: "F1"}
	shell.scroll = &webScrollSession{}
	got := shell.trayMenuState()
	if !got.CanFinishScroll {
		t.Error("有长截图会话时应该能完成")
	}
	if !got.HotkeyRegistered {
		t.Error("注册了热键应该报已注册")
	}
}

// 没开菜单时任何动作都被拒，免得页面拿到越权能力。
func TestTrayMenuActionRequiresOpenMenu(t *testing.T) {
	svc := &trayMenuService{shell: newTrayMenuTestShell(t)}
	if _, err := svc.Action("capture"); err == nil {
		t.Fatal("菜单没开时动作应该被拒")
	}
}

// 白名单外的动作一律不执行。
func TestTrayMenuActionRejectsUnknown(t *testing.T) {
	shell := newTrayMenuTestShell(t)
	shell.trayMenu = &trayMenuHost{ready: true}
	svc := &trayMenuService{shell: shell}
	if _, err := svc.Action("format-disk"); err == nil {
		t.Fatal("未知动作应该被拒")
	}
}

// 没有长截图会话时，finish-scroll 报错，不会空跑。
func TestTrayMenuActionRejectsFinishWithoutScroll(t *testing.T) {
	shell := newTrayMenuTestShell(t)
	shell.trayMenu = &trayMenuHost{ready: true}
	svc := &trayMenuService{shell: shell}
	if _, err := svc.Action("finish-scroll"); err == nil {
		t.Fatal("没有长截图时 finish-scroll 应该报错")
	}
}

// 刚关掉的菜单不因这次右键的重开请求而闪一下又开。
func TestToggleTrayMenuDebouncesRightAfterClose(t *testing.T) {
	shell := newTrayMenuTestShell(t)
	shell.trayMenuClosedAt = time.Now()
	shell.toggleTrayMenu()
	if shell.trayMenu != nil {
		t.Fatal("刚关掉 350ms 内不该重开")
	}
}

// 视频录制中（recording 或 paused）状态报 recording，其它相位与没有录制时不报。
func TestTrayMenuStateReflectsVideoRecording(t *testing.T) {
	shell := newTrayMenuTestShell(t)
	if shell.trayMenuState().Recording {
		t.Fatal("没有录制时不该报 recording")
	}
	session := &videoSession{mode: "recording"}
	shell.video = session
	if !shell.trayMenuState().Recording {
		t.Fatal("视频 recording 时应报 recording")
	}
	session.mode = "paused"
	if !shell.trayMenuState().Recording {
		t.Fatal("视频 paused 时也应可停")
	}
	for _, mode := range []string{"ready", "starting", "saving", "unsaved", "saved", "failed", "editing"} {
		session.mode = mode
		if shell.trayMenuState().Recording {
			t.Fatalf("视频 %s 相位不该报 recording", mode)
		}
	}
	session.mode = "recording"
	session.closed = true
	if shell.trayMenuState().Recording {
		t.Fatal("已关掉的视频会话不该报 recording")
	}
}

// GIF 只有 recording 相位报 recording。
func TestTrayMenuStateReflectsGIFRecording(t *testing.T) {
	shell := newTrayMenuTestShell(t)
	session := &webGIFSession{mode: "recording"}
	shell.gif = session
	if !shell.trayMenuState().Recording {
		t.Fatal("GIF recording 时应报 recording")
	}
	for _, mode := range []string{"ready", "finishing", "encoding", "preview", "error"} {
		session.mode = mode
		if shell.trayMenuState().Recording {
			t.Fatalf("GIF %s 相位不该报 recording", mode)
		}
	}
}

// 菜单里点停止：走 videoService 原 stop，会话进入收尾；不是取消，不把会话收掉。
func TestTrayMenuStopsBoundVideoRecording(t *testing.T) {
	for _, mode := range []string{"recording", "paused"} {
		t.Run(mode, func(t *testing.T) {
			shell := newTrayMenuTestShell(t)
			session := &videoSession{mode: mode}
			shell.video = session
			shell.trayMenu = &trayMenuHost{ready: true}
			svc := &trayMenuService{shell: shell}
			if !svc.State().Recording {
				t.Fatal("菜单状态应报 recording")
			}
			if shell.trayMenu.recording.video != session {
				t.Fatal("菜单应绑定这场视频会话")
			}
			reply, err := svc.Action("stop-recording")
			if err != nil {
				t.Fatalf("停止录制失败：%v", err)
			}
			if reply["action"] != "stop-recording" {
				t.Fatalf("回包 = %v", reply)
			}
			if session.mode != "saving" {
				t.Fatalf("视频停止后相位 = %q，想要 saving", session.mode)
			}
			if shell.video != session {
				t.Fatal("停止录制不该丢掉会话（不是取消）")
			}
		})
	}
}

// 菜单里停 GIF：走 gifService 原 stop，通知采样循环收尾；不取消、不退出。
func TestTrayMenuStopsBoundGIFRecording(t *testing.T) {
	shell := newTrayMenuTestShell(t)
	session := &webGIFSession{mode: "recording", finish: make(chan struct{})}
	shell.gif = session
	shell.trayMenu = &trayMenuHost{ready: true}
	svc := &trayMenuService{shell: shell}
	if !svc.State().Recording {
		t.Fatal("菜单状态应报 recording")
	}
	if shell.trayMenu.recording.gif != session {
		t.Fatal("菜单应绑定这场 GIF 会话")
	}
	if _, err := svc.Action("stop-recording"); err != nil {
		t.Fatalf("停止 GIF 失败：%v", err)
	}
	select {
	case <-session.finish:
	default:
		t.Fatal("GIF 停止应通知采样循环收尾")
	}
	if session.mode != "finishing" {
		t.Fatalf("GIF 停止后相位 = %q，想要 finishing", session.mode)
	}
	if shell.gif != session {
		t.Fatal("停止 GIF 不该收掉会话（不是取消）")
	}
}

// 菜单绑定的原会话已结束、换了会话或已离开可停相位：一律拒绝，不能误停新的或已停的录制。
func TestTrayMenuStopRejectsStaleBinding(t *testing.T) {
	t.Run("视频换成了新一轮", func(t *testing.T) {
		shell := newTrayMenuTestShell(t)
		shell.video = &videoSession{mode: "recording"}
		shell.trayMenu = &trayMenuHost{ready: true}
		svc := &trayMenuService{shell: shell}
		svc.State()
		next := &videoSession{mode: "recording"}
		shell.video = next
		if _, err := svc.Action("stop-recording"); err == nil {
			t.Fatal("绑定的会话已被替换，不该停止")
		}
		if next.mode != "recording" {
			t.Fatalf("新一轮录制被误停：mode=%q", next.mode)
		}
	})
	t.Run("视频已结束", func(t *testing.T) {
		shell := newTrayMenuTestShell(t)
		shell.video = &videoSession{mode: "recording"}
		shell.trayMenu = &trayMenuHost{ready: true}
		svc := &trayMenuService{shell: shell}
		svc.State()
		shell.video = nil
		if _, err := svc.Action("stop-recording"); err == nil {
			t.Fatal("录制已结束时不该停止")
		}
	})
	t.Run("视频已进入收尾", func(t *testing.T) {
		shell := newTrayMenuTestShell(t)
		session := &videoSession{mode: "recording"}
		shell.video = session
		shell.trayMenu = &trayMenuHost{ready: true}
		svc := &trayMenuService{shell: shell}
		svc.State()
		session.mode = "saving"
		if _, err := svc.Action("stop-recording"); err == nil {
			t.Fatal("已不在可停相位时不该再停")
		}
		if session.mode != "saving" {
			t.Fatalf("收尾中的视频被改动：mode=%q", session.mode)
		}
	})
	t.Run("GIF换成了新一轮", func(t *testing.T) {
		shell := newTrayMenuTestShell(t)
		shell.gif = &webGIFSession{mode: "recording", finish: make(chan struct{})}
		shell.trayMenu = &trayMenuHost{ready: true}
		svc := &trayMenuService{shell: shell}
		svc.State()
		next := &webGIFSession{mode: "recording", finish: make(chan struct{})}
		shell.gif = next
		if _, err := svc.Action("stop-recording"); err == nil {
			t.Fatal("绑定的 GIF 会话已被替换，不该停止")
		}
		if next.mode != "recording" {
			t.Fatalf("新一轮 GIF 被误停：mode=%q", next.mode)
		}
		select {
		case <-next.finish:
			t.Fatal("新一轮 GIF 不该被通知收尾")
		default:
		}
	})
	t.Run("菜单打开时没有录制", func(t *testing.T) {
		shell := newTrayMenuTestShell(t)
		shell.trayMenu = &trayMenuHost{ready: true}
		svc := &trayMenuService{shell: shell}
		svc.State()
		if _, err := svc.Action("stop-recording"); err == nil {
			t.Fatal("没有录制时 stop-recording 应报错")
		}
	})
}
