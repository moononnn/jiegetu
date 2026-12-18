package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/egoist/mygo"
)

// 视频录制的静态自检：开一扇不显示的录制页，确认模块与桥都在位。
// 不调用 getDisplayMedia，不采屏，不碰鼠标。
func runVideoSelfCheck(s *webShell) error {
	logFile, err := os.Create(filepath.Join(os.TempDir(), "jiegetu-video-selfcheck.log"))
	if err != nil {
		return err
	}
	say := func(format string, args ...any) {
		line := fmt.Sprintf("%s %s\n", time.Now().Format("15:04:05.000"), fmt.Sprintf(format, args...))
		_, _ = logFile.WriteString(line)
		_ = logFile.Sync()
	}
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:           "截个图 · 视频录制自检",
		Width:           200,
		Height:          150,
		Hidden:          true,
		BackgroundColor: "#000000",
		URL:             "/renderer/video-recorder.html",
		Page: mygo.PageOptions{
			PreloadScript: webVideoPreloadScript,
			DevTools:      mygo.DevToolsEnabled,
		},
	})
	if win == nil {
		say("录制页创建失败")
		mygo.App.Quit()
		return nil
	}
	go func() {
		time.Sleep(3000 * time.Millisecond)
		script := `(function(){return JSON.stringify({
				bridge: typeof window.video,
				config: typeof window.video?.config,
				start: typeof globalThis.startVideoRecording,
				frameRate: (()=>{try{return window.MediaRecorder?'ok':'missing'}catch{return 'error'}})(),
				canMp4: (()=>{try{return MediaRecorder.isTypeSupported('video/mp4;codecs=avc1.42001f')}catch{return false}})()
			});})()`
		if value, err := evalOnMain(win.Page(), script); err == nil {
			say("录制页：%v", value)
		} else {
			say("读页面失败：%v", err)
		}
		say("静默采屏参数：%s", silentCaptureArgument())
		say("环境变量：%s", os.Getenv("WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS"))
		// 再看导出页能不能起来：给它一段假字节，它加载完模块后应该报 export-input。
		job := &videoExportJob{
			original: []byte("\x00\x00\x00\x18ftypisom\x00\x00\x02\x00isomiso2avc1"),
			mimeType: "video/mp4",
			plan:     videoEditPlan{DurationMs: 1000, Spans: []videoSpan{{StartMs: 0, EndMs: 1000}}, TotalMs: 1000},
			result:   make(chan videoExportResult, 1),
		}
		s.videoExport = job
		exportWin := mygo.NewWindow(mygo.WindowOptions{
			Title:           "截个图 · 导出自检",
			Width:           200,
			Height:          150,
			Hidden:          true,
			BackgroundColor: "#000000",
			URL:             "/renderer/video-built-in-export.html",
			Page: mygo.PageOptions{
				PreloadScript: webVideoExportPreloadScript,
				DevTools:      mygo.DevToolsEnabled,
			},
		})
		if exportWin == nil {
			say("导出页创建失败")
		} else {
			// 先看看页面环境：桥在不在、模块能不能拉下来。
			time.Sleep(2500 * time.Millisecond)
			probe := `(async()=>{const out={bridge: typeof window.videoBuiltInExport};
				try{const m=await import('/node_modules/mediabunny/dist/bundles/mediabunny.mjs');out.media=typeof m.Input}catch(e){out.mediaError=String(e&&e.message||e)}
				try{const m=await import('/core/video-edit.mjs');out.coreImport=typeof m.normalizeVideoEdit}catch(e){out.coreError=String(e)}
				return JSON.stringify(out)})()`
			if value, err := evalOnMain(exportWin.Page(), probe); err == nil {
				say("导出页环境：%v", value)
			} else {
				say("读导出页失败：%v", err)
			}
			select {
			case result := <-job.result:
				say("导出页回报：code=%q message=%q bytes=%d", result.code, result.message, len(result.bytes))
			case <-time.After(25 * time.Second):
				say("导出页没回报（模块或 MIME 可能有问题）")
			}
			mygo.RunOnMain(func() {
				if !exportWin.IsDestroyed() {
					exportWin.Close()
				}
			})
		}
		s.videoExport = nil
		// 造一段真实视频（canvas 录屏），再把它交给本地导出页重编码：
		// 这条链路过就说明剪辑导出真能跑，不是“模块能加载”而已。
		sample := `(async()=>{
			const c=document.createElement('canvas'); c.width=160; c.height=120;
			const ctx=c.getContext('2d'); const stream=c.captureStream(30);
			const mime=MediaRecorder.isTypeSupported('video/webm;codecs=vp8')?'video/webm;codecs=vp8':'video/webm';
			const rec=new MediaRecorder(stream,{mimeType:mime}); const chunks=[];
			rec.ondataavailable=e=>{if(e.data.size)chunks.push(e.data)};
			rec.start();
			let t=0; const iv=setInterval(()=>{ctx.fillStyle='hsl('+((t*12)%360)+',80%,50%)';ctx.fillRect(0,0,160,120);ctx.fillStyle='#fff';ctx.fillRect((t*3)%140,40,12,12);t++;},16);
			await new Promise(r=>setTimeout(r,2200));
			rec.stop(); await new Promise(r=>{rec.onstop=r}); clearInterval(iv);
			const bytes=new Uint8Array(await new Blob(chunks,{type:'video/webm'}).arrayBuffer());
			let text=''; const step=0x8000;
			for(let i=0;i<bytes.length;i+=step){text+=String.fromCharCode.apply(null,bytes.subarray(i,i+step));}
			return JSON.stringify({b64:btoa(text), len:bytes.length, mime});
		})()`
		value, err := evalOnMain(win.Page(), sample)
		if err != nil {
			say("造样片失败：%v", err)
		} else if text, ok := value.(string); ok {
			var info struct {
				B64  string `json:"b64"`
				Len  int    `json:"len"`
				Mime string `json:"mime"`
			}
			if err := json.Unmarshal([]byte(text), &info); err == nil && info.Len > 0 {
				bytes, _ := base64.StdEncoding.DecodeString(info.B64)
				say("样片：%d 字节 %s", len(bytes), info.Mime)
				rememberSample(bytes, info.Mime)
				plan := videoEditPlan{DurationMs: 2200, Spans: []videoSpan{{StartMs: 100, EndMs: 2100}}, TotalMs: 2000}
				result, err := s.exportVideoLocally(bytes, false, info.Mime, plan)
				if err != nil {
					say("本地导出失败：%v", err)
				} else {
					say("本地导出：code=%q ext=%q bytes=%d mime=%q", result.code, result.ext, len(result.bytes), result.mime)
				}
				// 失败时再走一次带诊断的路径：把真实异常交给日志。
				if result.code != "" {
					diagnose := `(async()=>{
						const out={};
						try{ out.avc = (await VideoEncoder.isConfigSupported({codec:'avc1.42001f',width:160,height:120,bitrate:1000000})).supported; }catch(e){ out.avc=String(e&&e.message||e); }
						try{ const u=URL.createObjectURL(new Blob(['self.onmessage=()=>{}'],{type:'text/javascript'})); const w=new Worker(u); out.worker='ok'; w.terminate(); }catch(e){ out.worker=String(e&&e.message||e); }
						try{ out.csp = document.querySelector('meta[http-equiv="Content-Security-Policy"]')?.content || ''; }catch(e){ out.csp='?'; }
						return JSON.stringify(out);
					})()`
					if value, err := evalOnMain(win.Page(), diagnose); err == nil {
						say("导出诊断：%v", value)
					} else {
						say("导出诊断失败：%v", err)
					}
				}
			} else {
				say("样片解析失败：%v", err)
			}
		}
		// 剪辑页能不能起来：把样片交给它，看页面初始化到什么程度。
		if currentEditor := s.videoEditor; currentEditor == nil {
			sampleWebm, sampleMime := lastSample()
			if len(sampleWebm) > 0 {
				if err := s.openVideoEditor(sampleWebm, sampleMime, "webm", false, "", nil); err != nil {
					say("剪辑页打开失败：%v", err)
				} else {
					time.Sleep(3500 * time.Millisecond)
					if editor := s.videoEditor; editor != nil {
						probe := `(function(){const v=document.querySelector('video');return JSON.stringify({title:document.title,bridge:typeof window.videoEditor,video:!!v,videoW:v?v.videoWidth:0,videoH:v?v.videoHeight:0,canvases:document.querySelectorAll('canvas').length});})()`
						if value, err := evalOnMain(editor.win.Page(), probe); err == nil {
							say("剪辑页：%v", value)
						} else {
							say("读剪辑页失败：%v", err)
						}
						_, _ = (&videoEditorService{shell: s}).Close(true)
					} else {
						say("剪辑页记录丢了")
					}
				}
			}
		}
		mygo.App.Quit()
	}()
	return nil
}

// lastSample 暂存最近一段样片，供剪辑页自检用。
var sampleOnce struct {
	bytes []byte
	mime  string
}

func lastSample() ([]byte, string) { return sampleOnce.bytes, sampleOnce.mime }

func rememberSample(bytes []byte, mime string) {
	sampleOnce.bytes = bytes
	sampleOnce.mime = mime
}
