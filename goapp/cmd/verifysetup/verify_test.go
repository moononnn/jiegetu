package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// fixture 在 t.TempDir() 里搭一棵假的已安装工作树：
// root/stage 是安装目录，root/manifest.json 是清单（默认不含 NSIS 卸载器）。
type fixture struct {
	t            *testing.T
	root         string
	stage        string
	manifestPath string
	digest       string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	root := t.TempDir()
	f := &fixture{
		t:            t,
		root:         root,
		stage:        filepath.Join(root, "stage"),
		manifestPath: filepath.Join(root, "manifest.json"),
	}
	if err := os.MkdirAll(f.stage, 0o755); err != nil {
		t.Fatalf("建 stage 目录失败：%v", err)
	}
	f.set(AppExeName, "fake go exe bytes")
	f.set(MarkerName, MarkerContent)
	f.set(RendererIndexHTML, "<html><body>hi</body></html>")
	f.set("renderer/app.js", "console.log('hi')\n")
	f.set(UninstallFileName, "fake nsis uninstaller")
	f.writeManifest(f.stageEntries())
	return f
}

func (f *fixture) set(rel, content string) {
	f.t.Helper()
	full := filepath.Join(f.stage, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		f.t.Fatalf("建目录失败 %s：%v", full, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		f.t.Fatalf("写文件失败 %s：%v", full, err)
	}
}

func (f *fixture) remove(rel string) {
	f.t.Helper()
	if err := os.Remove(filepath.Join(f.stage, filepath.FromSlash(rel))); err != nil {
		f.t.Fatalf("删文件失败 %s：%v", rel, err)
	}
}

func (f *fixture) manifestJSON(entries []manifestEntry) []byte {
	f.t.Helper()
	data, err := json.Marshal(entries)
	if err != nil {
		f.t.Fatalf("序列化清单失败：%v", err)
	}
	return data
}

func (f *fixture) writeManifest(entries []manifestEntry) {
	f.t.Helper()
	f.writeManifestBytes(f.manifestJSON(entries))
}

func (f *fixture) writeManifestBytes(data []byte) {
	f.t.Helper()
	if err := os.WriteFile(f.manifestPath, data, 0o644); err != nil {
		f.t.Fatalf("写清单失败：%v", err)
	}
	sum := sha256.Sum256(data)
	f.digest = hex.EncodeToString(sum[:])
}

// stageEntries 快照当前 stage 里的文件（排除 NSIS 卸载器），按路径排序。
func (f *fixture) stageEntries() []manifestEntry {
	f.t.Helper()
	var entries []manifestEntry
	err := filepath.WalkDir(f.stage, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(f.stage, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel == UninstallFileName {
			return nil
		}
		sum, err := fileSHA256(path)
		if err != nil {
			return err
		}
		entries = append(entries, manifestEntry{Path: rel, Sha256: sum})
		return nil
	})
	if err != nil {
		f.t.Fatalf("快照 stage 失败：%v", err)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })
	return entries
}

func (f *fixture) verify() error {
	return verify(f.stage, f.manifestPath, f.digest)
}

func (f *fixture) run() (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	code = run([]string{f.stage, f.manifestPath, f.digest}, &out, &errOut)
	return code, out.String(), errOut.String()
}

func withPath(entries []manifestEntry, from, to string) []manifestEntry {
	out := append([]manifestEntry(nil), entries...)
	for i := range out {
		if out[i].Path == from {
			out[i].Path = to
		}
	}
	return out
}

func withoutPath(entries []manifestEntry, path string) []manifestEntry {
	out := make([]manifestEntry, 0, len(entries))
	for _, entry := range entries {
		if entry.Path == path {
			continue
		}
		out = append(out, entry)
	}
	return out
}

func TestVerifyAcceptsValidStage(t *testing.T) {
	f := newFixture(t)
	if err := f.verify(); err != nil {
		t.Fatalf("期望校验通过，实际：%v", err)
	}
	code, stdout, stderr := f.run()
	if code != 0 {
		t.Fatalf("期望退出码 0，实际 %d（stderr：%s）", code, stderr)
	}
	if !strings.Contains(stdout, "校验通过") {
		t.Fatalf("期望 stdout 含“校验通过”，实际：%q", stdout)
	}
}

func TestVerifyAcceptsUppercaseDigest(t *testing.T) {
	f := newFixture(t)
	if err := verify(f.stage, f.manifestPath, strings.ToUpper(f.digest)); err != nil {
		t.Fatalf("大写 hex 也应接受，实际：%v", err)
	}
}

func TestVerifyAcceptsUninstallListedInManifest(t *testing.T) {
	f := newFixture(t)
	entries := f.stageEntries()
	sum, err := fileSHA256(filepath.Join(f.stage, UninstallFileName))
	if err != nil {
		t.Fatalf("计算卸载器摘要失败：%v", err)
	}
	entries = append(entries, manifestEntry{Path: UninstallFileName, Sha256: sum})
	sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })
	f.writeManifest(entries)
	if err := f.verify(); err != nil {
		t.Fatalf("清单列出卸载器也应接受，实际：%v", err)
	}
}

func TestVerifyAllowsEmptyDirectories(t *testing.T) {
	f := newFixture(t)
	if err := os.MkdirAll(filepath.Join(f.stage, "assets", "empty"), 0o755); err != nil {
		t.Fatalf("建空目录失败：%v", err)
	}
	if err := f.verify(); err != nil {
		t.Fatalf("空目录不该导致失败：%v", err)
	}
}

func TestVerifyDoesNotTouchStage(t *testing.T) {
	f := newFixture(t)
	before := snapshotTree(t, f.root)
	if err := f.verify(); err != nil {
		t.Fatalf("期望校验通过，实际：%v", err)
	}
	after := snapshotTree(t, f.root)
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("校验不应写盘或改时间戳：\n前：%v\n后：%v", before, after)
	}
}

func TestVerifyRejectsBrokenStages(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, f *fixture)
		want  string
	}{
		{
			name:  "清单摘要不符",
			setup: func(t *testing.T, f *fixture) { f.digest = strings.Repeat("0", 64) },
			want:  "清单文件 sha256 不符",
		},
		{
			name:  "摘要参数位数不对",
			setup: func(t *testing.T, f *fixture) { f.digest = "abc123" },
			want:  "manifestSha256 参数不合规",
		},
		{
			name:  "摘要参数含非十六进制",
			setup: func(t *testing.T, f *fixture) { f.digest = strings.Repeat("z", 64) },
			want:  "非十六进制",
		},
		{
			name: "清单带 BOM",
			setup: func(t *testing.T, f *fixture) {
				data := append([]byte{0xEF, 0xBB, 0xBF}, f.manifestJSON(f.stageEntries())...)
				f.writeManifestBytes(data)
			},
			want: "BOM",
		},
		{
			name: "清单不是数组",
			setup: func(t *testing.T, f *fixture) {
				f.writeManifestBytes([]byte(`{"path":"renderer/index.html","sha256":"x"}`))
			},
			want: "JSON 数组",
		},
		{
			name:  "清单是空数组",
			setup: func(t *testing.T, f *fixture) { f.writeManifestBytes([]byte("[]")) },
			want:  "空数组",
		},
		{
			name:  "清单 JSON 残缺",
			setup: func(t *testing.T, f *fixture) { f.writeManifestBytes([]byte(`[{"path":"a"`)) },
			want:  "JSON 数组",
		},
		{
			name: "清单缺主程序",
			setup: func(t *testing.T, f *fixture) {
				f.writeManifest(withoutPath(f.stageEntries(), AppExeName))
			},
			want: "清单缺少必需项",
		},
		{
			name: "清单缺安装记号",
			setup: func(t *testing.T, f *fixture) {
				f.writeManifest(withoutPath(f.stageEntries(), MarkerName))
			},
			want: "清单缺少必需项",
		},
		{
			name: "清单缺前端入口",
			setup: func(t *testing.T, f *fixture) {
				f.writeManifest(withoutPath(f.stageEntries(), RendererIndexHTML))
			},
			want: "清单缺少必需项",
		},
		{
			name: "路径含反斜杠",
			setup: func(t *testing.T, f *fixture) {
				f.writeManifest(withPath(f.stageEntries(), "renderer/app.js", `renderer\app.js`))
			},
			want: "不能含反斜杠",
		},
		{
			name: "路径是绝对路径",
			setup: func(t *testing.T, f *fixture) {
				f.writeManifest(withPath(f.stageEntries(), "renderer/app.js", "/renderer/app.js"))
			},
			want: "不能是绝对路径",
		},
		{
			name: "路径带盘符",
			setup: func(t *testing.T, f *fixture) {
				f.writeManifest(withPath(f.stageEntries(), "renderer/app.js", "C:/Windows/app.js"))
			},
			want: "冒号",
		},
		{
			name: "路径穿越",
			setup: func(t *testing.T, f *fixture) {
				f.writeManifest(withPath(f.stageEntries(), "renderer/app.js", "../app.js"))
			},
			want: "路径段",
		},
		{
			name: "路径含当前目录段",
			setup: func(t *testing.T, f *fixture) {
				f.writeManifest(withPath(f.stageEntries(), "renderer/app.js", "./app.js"))
			},
			want: "路径段",
		},
		{
			name: "路径含备用数据流",
			setup: func(t *testing.T, f *fixture) {
				f.writeManifest(withPath(f.stageEntries(), "renderer/app.js", "renderer/app.js:evil"))
			},
			want: "冒号",
		},
		{
			name: "路径段尾随空格",
			setup: func(t *testing.T, f *fixture) {
				f.writeManifest(withPath(f.stageEntries(), "renderer/app.js", "renderer /app.js"))
			},
			want: "空格",
		},
		{
			name: "路径段尾随点",
			setup: func(t *testing.T, f *fixture) {
				f.writeManifest(withPath(f.stageEntries(), "renderer/app.js", "renderer./app.js"))
			},
			want: "不能以点结尾",
		},
		{
			name: "路径段是 Windows 保留名",
			setup: func(t *testing.T, f *fixture) {
				f.writeManifest(withPath(f.stageEntries(), "renderer/app.js", "con.txt"))
			},
			want: "保留名",
		},
		{
			name: "清单大小写重名",
			setup: func(t *testing.T, f *fixture) {
				entries := f.stageEntries()
				sum, err := fileSHA256(filepath.Join(f.stage, "renderer", "app.js"))
				if err != nil {
					t.Fatalf("计算摘要失败：%v", err)
				}
				entries = append(entries, manifestEntry{Path: "Renderer/app.js", Sha256: sum})
				f.writeManifest(entries)
			},
			want: "大小写重名",
		},
		{
			name:  "stage 里有多余文件",
			setup: func(t *testing.T, f *fixture) { f.set("extra.txt", "not in manifest") },
			want:  "多余文件",
		},
		{
			name:  "清单里的文件在磁盘上不存在",
			setup: func(t *testing.T, f *fixture) { f.remove("renderer/app.js") },
			want:  "不存在",
		},
		{
			name: "清单与磁盘大小写不一致",
			setup: func(t *testing.T, f *fixture) {
				f.writeManifest(withPath(f.stageEntries(), "renderer/app.js", "Renderer/app.js"))
			},
			want: "大小写不一致",
		},
		{
			name:  "文件内容与清单不符",
			setup: func(t *testing.T, f *fixture) { f.set("renderer/app.js", "tampered\n") },
			want:  "文件 sha256 不符",
		},
		{
			name: "安装记号只用了 LF",
			setup: func(t *testing.T, f *fixture) {
				f.set(MarkerName, "jiegetu-go-installed-v1\n")
				f.writeManifest(f.stageEntries())
			},
			want: "安装记号内容不符",
		},
		{
			name: "安装记号带多余字节",
			setup: func(t *testing.T, f *fixture) {
				f.set(MarkerName, MarkerContent+"\r\n")
				f.writeManifest(f.stageEntries())
			},
			want: "安装记号内容不符",
		},
		{
			name:  "缺少 NSIS 卸载器",
			setup: func(t *testing.T, f *fixture) { f.remove(UninstallFileName) },
			want:  "缺少 NSIS 生成的卸载器",
		},
		{
			name:  "卸载器是空文件",
			setup: func(t *testing.T, f *fixture) { f.set(UninstallFileName, "") },
			want:  "卸载器是空文件",
		},
		{
			name: "主程序是空文件",
			setup: func(t *testing.T, f *fixture) {
				f.set(AppExeName, "")
				f.writeManifest(f.stageEntries())
			},
			want: "必需文件是空文件",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			c.setup(t, f)
			err := f.verify()
			if err == nil {
				t.Fatalf("期望校验失败，实际通过")
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Fatalf("期望错误信息含 %q，实际：%v", c.want, err)
			}
		})
	}
}

func TestVerifyRejectsBadStagePath(t *testing.T) {
	f := newFixture(t)

	if err := verify("stage", f.manifestPath, f.digest); err == nil {
		t.Fatalf("相对 stage 路径应被拒绝")
	} else if !strings.Contains(err.Error(), "绝对路径") {
		t.Fatalf("期望提示绝对路径，实际：%v", err)
	}

	if err := verify(filepath.Join(f.root, "nope"), f.manifestPath, f.digest); err == nil {
		t.Fatalf("不存在的 stage 应被拒绝")
	}

	file := filepath.Join(f.root, "not-a-dir")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatalf("写文件失败：%v", err)
	}
	if err := verify(file, f.manifestPath, f.digest); err == nil {
		t.Fatalf("stage 是文件时应被拒绝")
	}

	if err := verify(f.stage, "manifest.json", f.digest); err == nil {
		t.Fatalf("相对清单路径应被拒绝")
	} else if !strings.Contains(err.Error(), "清单必须是绝对路径") {
		t.Fatalf("期望提示清单绝对路径，实际：%v", err)
	}

	if err := verify(f.stage, filepath.Join(f.root, "missing.json"), f.digest); err == nil {
		t.Fatalf("不存在的清单应被拒绝")
	}
}

func TestVerifyRejectsLinkedPaths(t *testing.T) {
	f := newFixture(t)

	t.Run("stage 里的目录链接", func(t *testing.T) {
		outside := filepath.Join(f.root, "outside-dir")
		if err := os.MkdirAll(outside, 0o755); err != nil {
			t.Fatalf("建外部目录失败：%v", err)
		}
		link := filepath.Join(f.stage, "linked-dir")
		linkDir(t, link, outside)
		err := f.verify()
		if err == nil {
			t.Fatalf("stage 里的链接应被拒绝")
		}
		if !strings.Contains(err.Error(), "重解析点") {
			t.Fatalf("期望提示链接/重解析点，实际：%v", err)
		}
	})

	t.Run("stage 自己是链接", func(t *testing.T) {
		linkedStage := filepath.Join(f.root, "stage-link")
		linkDir(t, linkedStage, f.stage)
		err := verify(linkedStage, f.manifestPath, f.digest)
		if err == nil {
			t.Fatalf("stage 是链接时应被拒绝")
		}
		if !strings.Contains(err.Error(), "重解析点") {
			t.Fatalf("期望提示链接/重解析点，实际：%v", err)
		}
	})

	t.Run("祖先目录是链接", func(t *testing.T) {
		realParent := filepath.Join(f.root, "real-parent")
		if err := os.MkdirAll(realParent, 0o755); err != nil {
			t.Fatalf("建目录失败：%v", err)
		}
		linkedParent := filepath.Join(f.root, "linked-parent")
		linkDir(t, linkedParent, realParent)
		if err := os.Rename(f.stage, filepath.Join(realParent, "stage")); err != nil {
			t.Fatalf("移动 stage 失败：%v", err)
		}
		err := verify(filepath.Join(linkedParent, "stage"), f.manifestPath, f.digest)
		if err == nil {
			t.Fatalf("祖先目录是链接时应被拒绝")
		}
		if !strings.Contains(err.Error(), "重解析点") {
			t.Fatalf("期望提示重解析点，实际：%v", err)
		}
	})
}

// linkDir 建一个目录链接：优先用符号链接，权限不足时退到目录联结（junction，
// 普通用户也能建）。两者都是重解析点，正好是要测的对象。
func linkDir(t *testing.T, link, target string) {
	t.Helper()
	if err := os.Symlink(target, link); err == nil {
		return
	}
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Skipf("本机不允许创建目录链接，跳过：%v（%s）", err, strings.TrimSpace(string(out)))
	}
}

func TestRunUsageAndExitCode(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"only-one"}, &out, &errOut); code != 2 {
		t.Fatalf("参数不足时退出码应为 2，实际 %d", code)
	}
	if !strings.Contains(errOut.String(), "用法") {
		t.Fatalf("参数不足时应打印用法，实际：%q", errOut.String())
	}

	f := newFixture(t)
	f.digest = strings.Repeat("0", 64)
	code, _, stderr := f.run()
	if code != 1 {
		t.Fatalf("校验失败时退出码应为 1，实际 %d", code)
	}
	if !strings.Contains(stderr, "校验失败") {
		t.Fatalf("失败时应写明原因，实际：%q", stderr)
	}
}

// snapshotTree 记录目录树里每个文件的摘要、大小与修改时间，用于确认只读。
func snapshotTree(t *testing.T, root string) map[string]string {
	t.Helper()
	snapshot := make(map[string]string)
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if d.IsDir() {
			snapshot[filepath.ToSlash(rel)] = fmt.Sprintf("dir|%s", info.ModTime())
			return nil
		}
		sum, err := fileSHA256(path)
		if err != nil {
			return err
		}
		snapshot[filepath.ToSlash(rel)] = fmt.Sprintf("file|%s|%d|%s", sum, info.Size(), info.ModTime())
		return nil
	})
	if err != nil {
		t.Fatalf("快照目录失败：%v", err)
	}
	return snapshot
}
