// Command hotkeyprobe 试注册几个候选快捷键，打印每个的结果，然后立刻注销并退出。
// 只读系统注册状态，不截屏、不写设置。
package main

import (
	"fmt"
	"os"
	"time"

	"github.com/egoist/mygo"
)

func main() {
	candidates := os.Args[1:]
	if len(candidates) == 0 {
		candidates = []string{"F3", "F2", "F4", "F6", "F1", "Ctrl+Alt+F3", "Ctrl+Shift+F3"}
	}
	type result struct {
		acc string
		err error
	}
	results := make(chan result, len(candidates))
	mygo.App.WhenReady(func() {
		for _, acc := range candidates {
			err := mygo.GlobalShortcut.RegisterWith(acc, mygo.GlobalShortcutOptions{Description: "hotkeyprobe"}, func() {})
			results <- result{acc: acc, err: err}
			if err == nil {
				mygo.GlobalShortcut.Unregister(acc)
			}
		}
		time.Sleep(200 * time.Millisecond)
		mygo.App.Quit()
	})
	go func() {
		for i := 0; i < len(candidates); i++ {
			r := <-results
			if r.err != nil {
				fmt.Printf("%s: 失败 %v\n", r.acc, r.err)
			} else {
				fmt.Printf("%s: 可用\n", r.acc)
			}
		}
	}()
	if err := mygo.App.Run(); err != nil {
		fmt.Println("run error:", err)
	}
}
