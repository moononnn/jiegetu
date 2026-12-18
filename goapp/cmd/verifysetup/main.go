// Command verifysetup 只读校验截个图 Go 版的安装 staging 目录。
//
// 用法：verifysetup.exe <stage绝对目录> <manifest绝对文件> <manifestSha256>
//
// 只做校验：不安装、不写盘、不联网、不清理任何东西。校验通过退出码 0，
// 任何一项不通过都返回非 0，并在 stderr 写明失败原因。
package main

import (
	"fmt"
	"io"
	"os"
)

const usage = `用法：verifysetup.exe <stage绝对目录> <manifest绝对文件> <manifestSha256>

只读校验 Go 版安装目录：stage 全树（含祖先）不得有链接/重解析点；清单与文件
一一对应且 sha256 相符；必需文件、安装记号与 NSIS 卸载器必须存在。
不安装、不写盘、不联网。通过返回 0，否则返回非 0。
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run 是 main 的可测试入口：返回进程退出码。
func run(args []string, stdout, stderr io.Writer) int {
	if len(args) != 3 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	if err := verify(args[0], args[1], args[2]); err != nil {
		fmt.Fprintf(stderr, "verifysetup: 校验失败：%v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "verifysetup: 校验通过：%s\n", args[0])
	return 0
}
