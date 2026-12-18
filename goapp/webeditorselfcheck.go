package main

import (
	"log"
	"time"

	"github.com/egoist/mygo"
)

// editorSelfCheck 是开发期自检：真截一帧、用一个固定矩形开编辑窗，
// 只读编辑页状态（不写任何像素文件），然后退出。
func (s *webShell) editorSelfCheck() {
	go func() {
		time.Sleep(2 * time.Second)
		s.postToMain(func() { s.startCaptureFlow() })
		time.Sleep(3 * time.Second)
		s.postToMain(func() {
			live := s.sel
			if live == nil || live.win == nil {
				message, _ := s.currentStatus()
				log.Printf("editor selfcheck: 选区窗没起来：%s", message)
				mygo.App.Quit()
				return
			}
			width, err := live.win.Page().Eval("window.innerWidth")
			if err != nil {
				log.Printf("editor selfcheck: 读视口失败：%v", err)
				mygo.App.Quit()
				return
			}
			height, _ := live.win.Page().Eval("window.innerHeight")
			innerW, _ := width.(float64)
			innerH, _ := height.(float64)
			svc := &selectionService{shell: s}
			source, err := svc.EditSource(frameRect{X: 200, Y: 150, Width: 320, Height: 240}, "", "", innerW, innerH)
			if err != nil {
				log.Printf("editor selfcheck: 打开编辑失败：%v", err)
				mygo.App.Quit()
				return
			}
			log.Printf("editor selfcheck: 文档 %s %dx%d", source.Token, source.Width, source.Height)
		})
		time.Sleep(4 * time.Second)
		s.postToMain(func() {
			doc := s.editor
			if doc == nil || doc.win == nil {
				log.Print("editor selfcheck: 编辑窗没有起来")
				mygo.App.Quit()
				return
			}
			queries := map[string]string{
				"调试":   "(()=>{try{return JSON.stringify(window.__imageEditorDebug?.() ?? 'no-debug')}catch(e){return 'err:'+e}})()",
				"根隐藏":  "String(document.getElementById('editor-root')?.hidden)",
				"画布尺寸": "(()=>{const c=document.querySelectorAll('canvas');return c.length+'|'+(c[0]?c[0].width+'x'+c[0].height:'-')})()",
				"提示":   "String(document.querySelector('.ie-status')?.textContent ?? '') ",
			}
			for label, js := range queries {
				value, err := doc.win.Page().Eval(js)
				if err != nil {
					log.Printf("editor selfcheck %s: %v", label, err)
					continue
				}
				log.Printf("editor selfcheck %s: %v", label, value)
			}
			s.closeEditor("selfcheck")
			s.closeSelection("selfcheck")
			mygo.App.Quit()
		})
	}()
}
