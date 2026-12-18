package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"time"

	"github.com/egoist/mygo"
)

// 批注组工作台的实机自检：造一组两图的真数据，开窗，读页面状态，再存一版看版本号。
func runWorkspaceSelfCheck(s *webShell) error {
	logFile, err := os.Create(filepath.Join(os.TempDir(), "jiegetu-workspace-selfcheck.log"))
	if err != nil {
		return err
	}
	say := func(format string, args ...any) {
		line := fmt.Sprintf("%s %s\n", time.Now().Format("15:04:05.000"), fmt.Sprintf(format, args...))
		_, _ = logFile.WriteString(line)
		_ = logFile.Sync()
	}

	func() {
		clip := s.clipboard()
		st, err := clip.db()
		if err != nil {
			say("打开库失败：%v", err)
			mygo.App.Quit()
			return
		}
		ctx := context.Background()
		makePNG := func(w, h int, fill color.RGBA) []byte {
			img := image.NewNRGBA(image.Rect(0, 0, w, h))
			for y := 0; y < h; y++ {
				for x := 0; x < w; x++ {
					img.Set(x, y, fill)
				}
			}
			buf := &bytes.Buffer{}
			_ = png.Encode(buf, img)
			return buf.Bytes()
		}
		refOne, err := st.Blobs().Write(ctx, makePNG(320, 200, color.RGBA{R: 210, G: 235, B: 220, A: 255}))
		if err != nil {
			say("写第一张原件失败：%v", err)
			mygo.App.Quit()
			return
		}
		refTwo, err := st.Blobs().Write(ctx, makePNG(240, 300, color.RGBA{R: 240, G: 225, B: 200, A: 255}))
		if err != nil {
			say("写第二张原件失败：%v", err)
			mygo.App.Quit()
			return
		}
		hashOne, hashTwo := refOne.Key, refTwo.Key
		say("原件：%s / %s", hashOne, hashTwo)
		groupID := "group_selfcheck_" + shortToken(6)
		sizes := map[string]workspaceSize{hashOne: {W: 320, H: 200}, hashTwo: {W: 240, H: 300}}
		doc := map[string]any{
			"schemaVersion": 1,
			"id":            groupID,
			"title":         "自检批注组",
			"revision":      0,
			"images": []any{
				map[string]any{"id": shortToken(24), "assetHash": hashOne, "name": "图1", "width": 320, "height": 200,
					"frame": map[string]any{"x": float64(0), "y": float64(0), "width": float64(320), "height": float64(200)}, "masks": []any{}},
				map[string]any{"id": shortToken(24), "assetHash": hashTwo, "name": "图2", "width": 240, "height": 300,
					"frame": map[string]any{"x": float64(600), "y": float64(0), "width": float64(240), "height": float64(300)}, "masks": []any{}},
			},
			"notes":     []any{},
			"relations": []any{},
			"comment":   "",
			"view":      map[string]any{"panX": 0, "panY": 0, "zoom": 1},
		}
		_ = sizes
		encoded, _ := json.Marshal(doc)
		if _, err := st.CreateGroup(ctx, groupID, "自检批注组", encoded, []string{hashOne, hashTwo}); err != nil {
			say("建组失败：%v", err)
			mygo.App.Quit()
			return
		}
		svc := &workspaceService{shell: s}
		if _, err := svc.openRecord(groupID); err != nil {
			say("开窗失败：%v", err)
			mygo.App.Quit()
			return
		}
		say("已开窗：%s", groupID)
		// 窗口本身会把程序留住；后面这些检查放到后台，等页面加载完再读。
		go func() {
			time.Sleep(5 * time.Second)
			record := s.workspaceRecord(groupID)
			if record == nil {
				say("窗口登记丢了")
				mygo.App.Quit()
				return
			}
			page := record.page()
			if page == nil {
				say("页面不可达")
				mygo.App.Quit()
				return
			}
			if value, err := evalOnMain(page, `(function(){const t=document.querySelector('#groupTitle')||document.querySelector('.ws-title');return JSON.stringify({title:document.title,heading:t?t.textContent.trim():''});})()`); err == nil {
				say("页面：%v", value)
			} else {
				say("读页面失败：%v", err)
			}
			if value, err := evalOnMain(page, `(function(){try{const s=window.AnnotationGroup;return JSON.stringify({ok:!!s});}catch(error){return JSON.stringify({error:String(error)});}})()`); err == nil {
				say("模块：%v", value)
			}
			state, err := svc.State(map[string]any{"token": record.token})
			if err != nil {
				say("取状态失败：%v", err)
			} else {
				say("状态：revision=%v 图数=%d", state["revision"], len(state["images"].([]map[string]any)))
			}
			// 存一版：改标题，看版本号是否递增。
			nextDoc, _ := state["document"].(map[string]any)
			if nextDoc != nil {
				nextDoc["title"] = "自检批注组-改过"
				saved, err := svc.Save(map[string]any{"token": record.token, "document": nextDoc, "baseRevision": state["revision"]})
				if err != nil {
					say("保存失败：%v", err)
				} else {
					say("保存成功：%v", saved)
				}
				// 用旧基线再存一次：必须被拒。
				if _, err := svc.Save(map[string]any{"token": record.token, "document": nextDoc, "baseRevision": 1}); err != nil {
					say("旧基线被拒：%v", err)
				} else {
					say("旧基线没有被拒（不符合预期）")
				}
			}
			// 原件读取
			if encoded, err := svc.Asset(map[string]any{"token": record.token, "assetHash": hashOne}); err != nil {
				say("取原件失败：%v", err)
			} else {
				say("取原件成功：base64 %d 字节", len(encoded))
			}
			_, _ = svc.ForceClose(map[string]any{"token": record.token})
			time.Sleep(500 * time.Millisecond)
			_ = st.DeleteGroup(ctx, groupID)
			say("自检结束")
			mygo.App.Quit()
		}()
	}()
	return nil
}
