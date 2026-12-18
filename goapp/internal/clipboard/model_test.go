package clipboard

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"
	"unicode/utf16"
)

func decodeHex(t *testing.T, value string) []byte {
	t.Helper()
	bytes, err := hex.DecodeString(value)
	if err != nil {
		t.Fatal(err)
	}
	return bytes
}

func utf16LE(text string) []byte {
	units := utf16.Encode([]rune(text))
	out := make([]byte, 0, len(units)*2)
	for _, unit := range units {
		out = append(out, byte(unit), byte(unit>>8))
	}
	return out
}

func terminatedUTF16(text string) []byte {
	return append(utf16LE(text), 0, 0)
}

func TestDecodeTextBytes(t *testing.T) {
	cases := []struct {
		name string
		in   []byte
		want string
	}{
		{"空", nil, ""},
		{"ASCII", utf16LE("Hello"), "Hello"},
		{"中文", utf16LE("你好，世界"), "你好，世界"},
		{"emoji 代理对", utf16LE("a😀b"), "a😀b"},
		{"尾部单 0 被当半对终止符", append(utf16LE("A"), 0), ""},
		{"尾部双 0 去终止符", append(utf16LE("A"), 0, 0), "A"},
		{"尾部四 0 去两对", append(utf16LE("A"), 0, 0, 0, 0), "A"},
		{"中间 NUL 保留", []byte{0x61, 0, 0, 0, 0x62, 0}, "a\x00b"},
		{"前导 00 00 后内容", append([]byte{0, 0}, utf16LE("x")...), "\x00x"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := DecodeTextBytes(tc.in); got != tc.want {
				t.Fatalf("DecodeTextBytes = %q, want %q", got, tc.want)
			}
		})
	}

	// 已知与旧 JS 的差异：旧 Buffer.toString('utf16le') 保留孤立代理项，
	// Go 无法用合法 UTF-8 表示它们，这里统一成 U+FFFD。
	for name, in := range map[string][]byte{
		"孤立高代理": {0x00, 0xd8},
		"孤立低代理": {0x00, 0xdc},
	} {
		t.Run(name, func(t *testing.T) {
			if got := DecodeTextBytes(in); got != "�" {
				t.Fatalf("孤立代理项应归一为 U+FFFD，得到 %q", got)
			}
		})
	}
}

func TestEncodeTextBytesRoundTrip(t *testing.T) {
	for _, text := range []string{"", "A", "你好", "😀", "a\nb", "a\r\nb", "\x00中段"} {
		if got := DecodeTextBytes(EncodeTextBytes(text)); got != text {
			t.Fatalf("往返 %q 失败：%q", text, got)
		}
	}
	want := "4100" + "0000" // "A" 的 UTF-16LE + 终止符
	if got := hex.EncodeToString(EncodeTextBytes("A")); got != want {
		t.Fatalf("EncodeTextBytes(A) = %s, want %s", got, want)
	}
}

func TestTextOf(t *testing.T) {
	normalized, err := NormalizeEntries([]Entry{
		{Key: "text", Bytes: terminatedUTF16("第一行\r\n第二行")},
		{Key: "html", Bytes: []byte("<p>你好</p>")},
		{Key: "files", Paths: []string{`C:\a.png`, `D:\b.txt`}},
	})
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		key  string
		want string
		ok   bool
	}{
		{"text", "第一行\r\n第二行", true},
		{"html", "<p>你好</p>", true},
		{"files", "C:\\a.png\r\nD:\\b.txt", true},
		{"rtf", "", false},
	}
	for _, tc := range cases {
		got, ok := TextOf(normalized, tc.key)
		if ok != tc.ok || got != tc.want {
			t.Fatalf("TextOf(%q) = (%q,%v), want (%q,%v)", tc.key, got, ok, tc.want, tc.ok)
		}
	}
}

func TestTextOfUTF8LossyMatchesWhatWG(t *testing.T) {
	cases := []struct {
		hex  string
		want string
	}{
		{"", ""},
		{"e4b8", "�"},
		{"e08080", "���"},
		{"eda080", "���"},
		{"f09f98", "�"},
		{"f09f9880", "😀"},
		{"f4908080", "����"},
		{"c328", "�("},
		{"ff41", "�A"},
		{"ffd800", "��\x00"},
	}
	for _, tc := range cases {
		normalized := []Normalized{{Key: "html", Size: len(decodeHex(t, tc.hex)), Bytes: decodeHex(t, tc.hex)}}
		got, ok := TextOf(normalized, "html")
		if !ok || got != tc.want {
			t.Fatalf("TextOf(html %s) = (%q,%v), want (%q,true)", tc.hex, got, ok, tc.want)
		}
	}
}

func TestNormalizeEntriesValidationAndStableOrder(t *testing.T) {
	text, _ := FormatOf("text")
	png, _ := FormatOf("png")

	mixed, err := NormalizeEntries([]Entry{
		{Key: "png", Bytes: []byte{1, 2}},
		{Key: "text", Bytes: terminatedUTF16("hi")},
		{Key: "dib", Bytes: []byte{3}},
		{Key: "html", Bytes: []byte("x")},
	})
	if err != nil {
		t.Fatal(err)
	}
	order := []string{"text", "html", "png", "dib"}
	for i, want := range order {
		if mixed[i].Key != want {
			t.Fatalf("稳定顺序第 %d 项 = %q, want %q", i, mixed[i].Key, want)
		}
	}
	if mixed[0].Size != len(terminatedUTF16("hi")) {
		t.Fatalf("size = %d", mixed[0].Size)
	}

	if _, err := NormalizeEntries(nil); err == nil || err.Error() != "剪贴板内容为空" {
		t.Fatalf("空列表错误 = %v", err)
	}
	if _, err := NormalizeEntries([]Entry{{Key: "TEXT", Bytes: []byte("a")}}); err == nil || err.Error() != "不支持的剪贴板格式" {
		t.Fatalf("大小写键错误 = %v", err)
	}
	if _, err := NormalizeEntries([]Entry{
		{Key: "text", Bytes: []byte{1}},
		{Key: "text", Bytes: []byte{2}},
	}); err == nil || !strings.Contains(err.Error(), "重复") {
		t.Fatalf("重复键错误 = %v", err)
	}
	if _, err := NormalizeEntries([]Entry{{Key: "text", Bytes: []byte{}}}); err == nil || !strings.Contains(err.Error(), "内容为空") {
		t.Fatalf("空字节错误 = %v", err)
	}
	if _, err := NormalizeEntries([]Entry{{Key: "text"}}); err == nil || !strings.Contains(err.Error(), "缺少内容") {
		t.Fatalf("缺内容错误 = %v", err)
	}
	if _, err := NormalizeEntries([]Entry{{Key: "files", Paths: []string{}}}); err == nil || !strings.Contains(err.Error(), "文件列表为空") {
		t.Fatalf("空文件列表错误 = %v", err)
	}
	if _, err := NormalizeEntries([]Entry{{Key: "files", Paths: []string{"a\x00b"}}}); err == nil || !strings.Contains(err.Error(), "文件路径无效") {
		t.Fatalf("NUL 路径错误 = %v", err)
	}
	oversized := make([]byte, text.Limit+1)
	if _, err := NormalizeEntries([]Entry{{Key: "text", Bytes: oversized}}); err == nil || !strings.Contains(err.Error(), "字节上限") {
		t.Fatalf("单格式超限错误 = %v", err)
	}
	_ = png

	// 两者都给时按旧行为优先字节。
	both, err := NormalizeEntries([]Entry{{Key: "files", Bytes: []byte("a"), Paths: []string{`C:\a.png`}}})
	if err != nil || len(both) != 1 || both[0].Paths != nil || string(both[0].Bytes) != "a" {
		t.Fatalf("bytes/paths 同时存在时应优先 bytes：%+v, %v", both, err)
	}
}

func TestDedupeKeyStableAndSensitive(t *testing.T) {
	items := func(entries ...Entry) []Normalized {
		normalized, err := NormalizeEntries(entries)
		if err != nil {
			t.Fatal(err)
		}
		return normalized
	}
	reorderedA := items(Entry{Key: "png", Bytes: []byte{1, 2}}, Entry{Key: "text", Bytes: terminatedUTF16("hi")})
	reorderedB := items(Entry{Key: "text", Bytes: terminatedUTF16("hi")}, Entry{Key: "png", Bytes: []byte{1, 2}})
	if DedupeKey(reorderedA) != DedupeKey(reorderedB) {
		t.Fatal("同集合不同到达顺序必须同指纹")
	}
	textItem := DedupeKey(items(Entry{Key: "text", Bytes: terminatedUTF16("hi")}))
	htmlItem := DedupeKey(items(Entry{Key: "html", Bytes: []byte("hi")}))
	if textItem == htmlItem {
		t.Fatal("text 与 html 不能同指纹")
	}
	if DedupeKey(items(Entry{Key: "files", Paths: []string{`C:\a.png`, `C:\b.png`}})) ==
		DedupeKey(items(Entry{Key: "files", Paths: []string{`C:\b.png`, `C:\a.png`}})) {
		t.Fatal("文件顺序参与指纹，不能合并")
	}
	if DedupeKey(items(Entry{Key: "files", Paths: []string{`C:\A.png`}})) ==
		DedupeKey(items(Entry{Key: "files", Paths: []string{`c:\a.png`}})) {
		t.Fatal("路径大小写不归一")
	}
	if DedupeKey(items(Entry{Key: "png", Bytes: []byte{1, 2}})) ==
		DedupeKey(items(Entry{Key: "png", Bytes: []byte{1, 3}})) {
		t.Fatal("同尺寸不同字节不能同指纹")
	}

	// 指纹算法本身与旧实现一致：sha256(version|key:size:sha256(bytes))。
	body := terminatedUTF16("hi")
	sum := sha256.Sum256(body)
	parts := strings.Join([]string{DedupeVersion, fmt.Sprintf("text:%d:%s", len(body), hex.EncodeToString(sum[:]))}, "|")
	wantSum := sha256.Sum256([]byte(parts))
	if got := DedupeKey(items(Entry{Key: "text", Bytes: body})); got != hex.EncodeToString(wantSum[:]) {
		t.Fatalf("指纹 = %s, want %s", got, hex.EncodeToString(wantSum[:]))
	}
}

func TestClassify(t *testing.T) {
	cases := []struct {
		name string
		in   []Entry
		want Class
	}{
		{"纯文本", []Entry{{Key: "text", Bytes: terminatedUTF16("你好")}}, Class{Kind: "text", HasText: true}},
		{"纯链接", []Entry{{Key: "text", Bytes: terminatedUTF16("https://example.com/a?b=c")}}, Class{Kind: "link", HasText: true, Link: true}},
		{"纯图", []Entry{{Key: "png", Bytes: []byte{1}}}, Class{Kind: "image", HasImage: true}},
		{"纯文件", []Entry{{Key: "files", Paths: []string{`C:\a.txt`}}}, Class{Kind: "files", HasFiles: true}},
		{"文字加图", []Entry{{Key: "text", Bytes: terminatedUTF16("hi")}, {Key: "png", Bytes: []byte{1}}}, Class{Kind: "image", HasImage: true, HasText: true}},
		{"空白链接否定", []Entry{{Key: "text", Bytes: terminatedUTF16("   ")}}, Class{Kind: "text", HasText: true}},
		{"html 单独链接否定", []Entry{{Key: "html", Bytes: []byte("https://a/b")}}, Class{Kind: "text", HasText: true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			normalized, err := NormalizeEntries(tc.in)
			if err != nil {
				t.Fatal(err)
			}
			if got := Classify(normalized); got != tc.want {
				t.Fatalf("Classify = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestPanelBoundaries(t *testing.T) {
	cases := []struct {
		name     string
		row      PanelRow
		wantKind string
		wantOK   bool
		wantText string
	}{
		{"纯图", PanelRow{Kind: "image"}, "image", true, ""},
		{"普通文字", PanelRow{Kind: "text", Text: "你好\n世界"}, "text", true, "你好\n世界"},
		{"URL", PanelRow{Kind: "link", Text: "https://a/b"}, "text", true, "https://a/b"},
		{"换行转换", PanelRow{Kind: "text", Text: "a\r\nb\rc\nd"}, "text", true, "a\nb\nc\nd"},
		{"空文字", PanelRow{Kind: "text"}, "", false, ""},
		{"纯空白", PanelRow{Kind: "text", Text: " \t\r\n "}, "", false, " \t\n "},
		{"500 字", PanelRow{Kind: "text", Text: strings.Repeat("字", 500)}, "text", true, strings.Repeat("字", 500)},
		{"501 字", PanelRow{Kind: "text", Text: strings.Repeat("字", 501)}, "", false, strings.Repeat("字", 501)},
		{"500 emoji", PanelRow{Kind: "link", Text: strings.Repeat("😀", 500)}, "text", true, strings.Repeat("😀", 500)},
		{"501 emoji", PanelRow{Kind: "link", Text: strings.Repeat("😀", 501)}, "", false, strings.Repeat("😀", 501)},
		{"单图片文件", PanelRow{Kind: "files", Files: []string{`C:\a.PNG`}}, "image", true, ""},
		{"单 gif", PanelRow{Kind: "files", Files: []string{`C:\anim.GIF`}}, "image", true, ""},
		{"两图片", PanelRow{Kind: "files", Files: []string{`C:\a.jpg`, `/tmp/b.jpeg`}}, "image", true, ""},
		{"九张图片", PanelRow{Kind: "files", Files: []string{`0.png`, `1.png`, `2.png`, `3.png`, `4.png`, `5.png`, `6.png`, `7.png`, `8.png`}}, "", false, ""},
		{"混合文件", PanelRow{Kind: "files", Files: []string{`C:\a.png`, `C:\b.docx`}}, "", false, ""},
		{"隐藏扩展名", PanelRow{Kind: "files", Files: []string{`.png`}}, "", false, ""},
		{"未知 kind", PanelRow{Kind: "other", Text: "x"}, "", false, "x"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			kind, ok := PanelKindOf(tc.row)
			if ok != tc.wantOK || kind != tc.wantKind {
				t.Fatalf("PanelKindOf = (%q,%v), want (%q,%v)", kind, ok, tc.wantKind, tc.wantOK)
			}
			if got := PanelTextOf(tc.row); got != tc.wantText {
				t.Fatalf("PanelTextOf = %q, want %q", got, tc.wantText)
			}
		})
	}
}

func TestIsSingleLink(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"http://a", true},
		{"https://example.com/x", true},
		{"HTTP://EXAMPLE.COM/X", true},
		{"ftp://host/file", true},
		{" https://a ", true},
		{"https://例え.jp/パス", true},
		{"", false},
		{"   ", false},
		{"ftps://host/file", false},
		{"http:///nohost", false},
		{"http://", false},
		{"javascript:alert(1)", false},
		{"file:///C:/x", false},
		{"http://a b", false},
		{"http://a\nb", false},
		{"http://a\u0000b", false},
		{"http://a\u0001b", false},
		{"http://a\u007fb", false},
		{"http://a b", false},
		{"http://a　b", false},
		{"http://a\ufeffb", false},
		{"http://a\u200bb", true},
		{"http://a/" + strings.Repeat("b", 3991), true},
		{"http://a/" + strings.Repeat("b", 3992), false},
	}
	for _, tc := range cases {
		if got := IsSingleLink(tc.in); got != tc.want {
			t.Fatalf("IsSingleLink(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestFileKindHelpers(t *testing.T) {
	imageCases := map[string]bool{
		"a.png": true, "a.PNG": true, "a.JpG": true, "a.jpeg": true,
		"a.gif": true, "a.bmp": true, "a.webp": true, "a.ico": true,
		"a.txt": false, "a": false, ".png": false, "a.": false,
		"目录/图.PNG": true, "😀.gif": true, "a.pnG": true, "": false,
	}
	for value, want := range imageCases {
		if got := IsImageFilePath(value); got != want {
			t.Fatalf("IsImageFilePath(%q) = %v, want %v", value, got, want)
		}
	}

	gif, ok := GifFileOf([]string{`C:\anim.GIF`})
	if !ok || gif != `C:\anim.GIF` {
		t.Fatalf("GifFileOf = (%q,%v)", gif, ok)
	}
	if _, ok := GifFileOf([]string{`C:\a.gif`, `C:\b.gif`}); ok {
		t.Fatal("两个 GIF 不能当单 GIF 走动画原文件路径")
	}

	files := ImageFilesOf([]string{`C:\a.png`, `C:\b.JPG`})
	if len(files) != 2 || files[0] != `C:\a.png` || files[1] != `C:\b.JPG` {
		t.Fatalf("ImageFilesOf = %#v", files)
	}
	if got := ImageFilesOf([]string{`C:\a.png`, `C:\b.txt`}); got != nil {
		t.Fatalf("混合文件应返回 nil：%#v", got)
	}
	if got := ImageFilesOf(nil); got != nil {
		t.Fatalf("空列表应返回 nil：%#v", got)
	}
}
