// Command webprobe checks that MyGo's WebView2 backend runs here: it serves a
// local page, binds one service, waits for the page's call, writes the result
// to a log, and quits. It touches no product data and captures no screen.
package main

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/egoist/mygo"
)

type Probe struct {
	logf func(string)
	quit func()
}

// Ping echoes the name back so the page can tell the bridge works.
func (p *Probe) Ping(name string) (string, error) {
	p.logf("page called Ping(" + name + ")")
	go func() {
		time.Sleep(300 * time.Millisecond)
		p.quit()
	}()
	return "pong:" + name, nil
}

// Report records what the page saw, then quits the probe.
func (p *Probe) Report(text string) error {
	p.logf("page reported: " + text)
	go func() {
		time.Sleep(300 * time.Millisecond)
		p.quit()
	}()
	return nil
}

func main() {
	pageDir, err := os.Getwd()
	if err != nil {
		log.Fatal(err)
	}
	out := filepath.Join(os.TempDir(), "jiegetu-webprobe.log")
	f, err := os.Create(out)
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()
	logf := func(s string) {
		f.WriteString(time.Now().Format("15:04:05.000") + " " + s + "\n")
		f.Sync()
		logf2(s)
	}
	p := &Probe{logf: logf, quit: func() { mygo.App.Quit() }}
	mygo.SetFrontend(os.DirFS(pageDir))
	mygo.BindAs("probe", p)
	mygo.App.WhenReady(func() {
		w := mygo.NewWindow(mygo.WindowOptions{
			Title:  "webprobe",
			Width:  560,
			Height: 360,
			URL:    "/index.html",
		})
		if w == nil {
			logf("window creation failed")
			mygo.App.Quit()
			return
		}
		go func() {
			time.Sleep(3 * time.Second)
			logf("visible=" + boolText(w.IsVisible()))
			js := `(async()=>{const out=[];for(const m of ['probe.ping','probe.Ping','Probe.ping','Probe.Ping','probe.report']){try{out.push(m+'='+JSON.stringify(await window.mygo.call(m,'x')))}catch(e){out.push(m+'!'+e)}}return out.join(' | ')})()`
			v, err := w.Page().Eval(js)
			logf("direct call -> " + describe(v) + " err=" + errText(err))
			for _, js := range []string{"1+1", "typeof window.mygo", "document.body.innerText"} {
				v, err := w.Page().Eval(js)
				logf("eval " + js + " -> " + describe(v) + " err=" + errText(err))
			}
		}()
		go func() {
			time.Sleep(12 * time.Second)
			logf("timeout waiting for the page")
			mygo.App.Quit()
		}()
	})
	logf("starting, page dir " + pageDir)
	if err := mygo.App.Run(); err != nil {
		logf("run error: " + err.Error())
	}
}

func logf2(s string) { log.Print(s) }

func boolText(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

func describe(v any) string { return fmt.Sprint(v) }

func errText(err error) string {
	if err == nil {
		return "nil"
	}
	return err.Error()
}
