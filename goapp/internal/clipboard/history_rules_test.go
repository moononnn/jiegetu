package clipboard

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestNormalizeQuery(t *testing.T) {
	cases := []struct {
		name string
		in   any
		want string
		ok   bool
	}{
		{"空白", "  ", "", false},
		{"非字符串", 42, "", false},
		{"nil", nil, "", false},
		{"转义通配符", `a%_b\c`, `a\%\_b\\c`, true},
		{"去首尾", " 你好 ", "你好", true},
		{"纯空白 unicode", "\u00a0\t", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := NormalizeQuery(tc.in)
			if ok != tc.ok || got != tc.want {
				t.Fatalf("NormalizeQuery(%v) = (%q,%v), want (%q,%v)", tc.in, got, ok, tc.want, tc.ok)
			}
		})
	}
	long := strings.Repeat("字", 201)
	got, ok := NormalizeQuery(long)
	if !ok || len([]rune(got)) != 200 {
		t.Fatalf("超长查询应截到 200 字：%v,%d", ok, len([]rune(got)))
	}
}

func TestPageWindow(t *testing.T) {
	first, err := PageWindow(120, 1)
	if err != nil {
		t.Fatal(err)
	}
	wantFirst := PageWindowResult{Page: 1, PageSize: PageSize, Pages: 3, Offset: 0, Total: 120}
	if first != wantFirst {
		t.Fatalf("第一页 = %+v, want %+v", first, wantFirst)
	}
	last, _ := PageWindow(120, 99)
	if last.Page != 3 || last.Offset != 100 {
		t.Fatalf("越界页 = %+v", last)
	}
	zero, _ := PageWindow(0, 2)
	if zero.Page != 1 || zero.Pages != 1 || zero.Offset != 0 || zero.Total != 0 {
		t.Fatalf("零总数 = %+v", zero)
	}
	cases := []struct {
		requested any
		wantPage  int
	}{
		{nil, 1}, {0, 1}, {-3, 1}, {"2", 1}, {"abc", 1},
		{2, 2}, {int64(3), 3}, {float64(2), 2}, {float64(2.5), 1},
		{json.Number("2"), 2}, {uint(2), 2}, {int32(3), 3},
	}
	for _, tc := range cases {
		got, err := PageWindow(120, tc.requested)
		if err != nil {
			t.Fatalf("requested %#v 报错：%v", tc.requested, err)
		}
		if got.Page != tc.wantPage {
			t.Fatalf("requested %#v -> page %d, want %d", tc.requested, got.Page, tc.wantPage)
		}
	}
	if _, err := PageWindow(-1, 1); err == nil || err.Error() != "总数无效" {
		t.Fatalf("负数总数错误 = %v", err)
	}
	overSafe := int64(maxSafeInteger) + 1
	if _, err := PageWindow(overSafe, 1); err == nil || err.Error() != "总数无效" {
		t.Fatalf("超安全整数总数错误 = %v", err)
	}
}

func TestQuotaState(t *testing.T) {
	state, err := QuotaState(QuotaQuery{Bytes: 10, Count: 99, MaxStorageBytes: 100, MaxHistoryItems: 100})
	if err != nil {
		t.Fatal(err)
	}
	want := QuotaStatus{Full: false, FreeBytes: 90, FreeItems: 1}
	if state != want {
		t.Fatalf("配额 = %+v, want %+v", state, want)
	}
	over, _ := QuotaState(QuotaQuery{Bytes: 150, Count: 120, MaxStorageBytes: 100, MaxHistoryItems: 100})
	wantOver := QuotaStatus{Full: true, OverBytes: 50, OverItems: 20, FreeBytes: 0, FreeItems: 0}
	if over != wantOver {
		t.Fatalf("超限 = %+v, want %+v", over, wantOver)
	}
	invalid := []QuotaQuery{
		{Bytes: -1, Count: 0, MaxStorageBytes: 1, MaxHistoryItems: 1},
		{Bytes: 0, Count: -2, MaxStorageBytes: 1, MaxHistoryItems: 1},
		{Bytes: 0, Count: 0, MaxStorageBytes: -1, MaxHistoryItems: 1},
		{Bytes: 0, Count: 0, MaxStorageBytes: 1, MaxHistoryItems: -1},
		{Bytes: maxSafeInteger + 1, Count: 0, MaxStorageBytes: 1, MaxHistoryItems: 1},
	}
	for _, query := range invalid {
		if _, err := QuotaState(query); err == nil || err.Error() != "配额参数无效" {
			t.Fatalf("非法配额 %+v 应报错，得到 %v", query, err)
		}
	}
}

func TestCleanupOrder(t *testing.T) {
	ordered, err := CleanupOrder([]CleanupCandidate{
		{ID: 3, LastUsedAt: 30},
		{ID: 1, LastUsedAt: 10},
		{ID: 2, LastUsedAt: 20, Protected: true},
		{ID: 4, LastUsedAt: 30},
	})
	if err != nil {
		t.Fatal(err)
	}
	got := []int64{ordered[0].ID, ordered[1].ID, ordered[2].ID}
	if !reflect.DeepEqual(got, []int64{1, 3, 4}) {
		t.Fatalf("排序 = %v", got)
	}
	// 同时间按 id；缺失/非法 id 不进建议。
	tied, _ := CleanupOrder([]CleanupCandidate{
		{ID: 9, LastUsedAt: 5},
		{ID: -3, LastUsedAt: 5},
		{ID: 7, LastUsedAt: 5},
		{ID: maxSafeInteger + 1, LastUsedAt: 1},
	})
	if len(tied) != 3 || tied[0].ID != -3 || tied[1].ID != 7 || tied[2].ID != 9 {
		t.Fatalf("同时间与非法 id = %+v", tied)
	}
	empty, _ := CleanupOrder(nil)
	if len(empty) != 0 {
		t.Fatalf("空候选 = %+v", empty)
	}
}

func TestHTMLToText(t *testing.T) {
	html := `<html><head><style>p{color:red}</style><script>alert(1)</script></head><body><p>a &amp; b</p><p>第二段</p><img src="http://x/y.png"></body></html>`
	text := HTMLToText(html)
	for _, forbidden := range []string{"alert", "color", "<", "http://x/y.png"} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("不该保留 %q：%q", forbidden, text)
		}
	}
	if !strings.Contains(text, "a & b") || !strings.Contains(text, "第二段") {
		t.Fatalf("正文丢失：%q", text)
	}

	entities := HTMLToText(`&lt;x&gt;&#65;&#x42;&copy;&unknown;&amp;`)
	if entities != "<x>AB&copy;&unknown;&" {
		t.Fatalf("实体解码 = %q", entities)
	}
	if got := HTMLToText("<!-- 注释 -->可见"); strings.Contains(got, "注释") || !strings.Contains(got, "可见") {
		t.Fatalf("注释处理 = %q", got)
	}
	if got := HTMLToText("<div>a</div><div>b</div>"); got != "a\n\nb" {
		t.Fatalf("块级换行 = %q", got)
	}
	if got := HTMLToText("<p>a b</p>"); got != "a b" {
		t.Fatalf("NBSP = %q", got)
	}
	long := HTMLToText(strings.Repeat("字", 2500))
	if len([]rune(long)) != MaxPreviewChars {
		t.Fatalf("预览截断 = %d", len([]rune(long)))
	}
	if got := HTMLToText("<SCRIPT>bad</SCRIPT>ok"); strings.Contains(strings.ToLower(got), "bad") {
		t.Fatalf("大写脚本未清除：%q", got)
	}
}

func TestRTFToText(t *testing.T) {
	rtf := `{\rtf1\ansi{\fonttbl{\f0 宋体;}}\f0 你好\par 第二行\u24352?}`
	text := RTFToText(rtf)
	if !strings.Contains(text, "你好") || !strings.Contains(text, "第二行") {
		t.Fatalf("可见文字丢失：%q", text)
	}
	if strings.Contains(text, "rtf1") || strings.Contains(text, "fonttbl") {
		t.Fatalf("控制字残留：%q", text)
	}
	if got := RTFToText(`\u26085?`); got != "日" {
		t.Fatalf("Unicode 转义 = %q", got)
	}
	if got := RTFToText(`\u999999?x`); got != "x" {
		t.Fatalf("越界 Unicode 应删除：%q", got)
	}
	if got := RTFToText(`\'41\'0a`); got != "A" {
		t.Fatalf("十六进制转义 = %q", got)
	}
	if got := RTFToText(`a\par b`); got != "a\nb" {
		t.Fatalf("\\par = %q", got)
	}
	if got := RTFToText(strings.Repeat("字", 2500)); len([]rune(got)) != MaxPreviewChars {
		t.Fatalf("预览截断 = %d", len([]rune(got)))
	}
}

func TestCfHtmlBuildAndRead(t *testing.T) {
	fragment := "<p>中文</p>\n<p>第二行</p>\n<span>emoji 🙂</span>"
	data, err := BuildCfHtml(fragment, "")
	if err != nil {
		t.Fatal(err)
	}
	header, err := ReadCfHtmlHeader(data)
	if err != nil {
		t.Fatal(err)
	}
	if header.Version != "0.9" || header.StartHTML == nil || header.EndHTML == nil ||
		header.StartFragment == nil || header.EndFragment == nil {
		t.Fatalf("头部不完整：%+v", header)
	}
	slice := data[*header.StartFragment:*header.EndFragment]
	if string(slice) != fragment {
		t.Fatalf("片段切片 = %q", slice)
	}
	if strings.HasPrefix(string(data[:*header.StartHTML]), "Version:0.9") != true {
		t.Fatal("版本头不在开头")
	}
	whole := string(data[*header.StartHTML:*header.EndHTML])
	if !strings.HasPrefix(whole, "<html><head>") {
		t.Fatalf("整段开头不对：%q", whole[:min(20, len(whole))])
	}
	if int(*header.EndHTML) > len(data) {
		t.Fatal("EndHTML 越界")
	}

	sourced, err := BuildCfHtml("<p>正文</p>", `https://ex.com/?a=1&b="2"`)
	if err != nil {
		t.Fatal(err)
	}
	sourcedHeader, err := ReadCfHtmlHeader(sourced)
	if err != nil {
		t.Fatal(err)
	}
	if string(sourced[*sourcedHeader.StartFragment:*sourcedHeader.EndFragment]) != "<p>正文</p>" {
		t.Fatal("带来源时片段不对")
	}
	if !strings.Contains(string(sourced), "&amp;") {
		t.Fatal("来源地址未转义")
	}
}

func TestCfHtmlHeaderErrors(t *testing.T) {
	if _, err := ReadCfHtmlHeader([]byte("<p>x</p>")); err == nil || err.Error() != "CF_HTML 缺少版本头" {
		t.Fatalf("缺版本错误 = %v", err)
	}
	if _, err := ReadCfHtmlHeader([]byte("Version:0.9\r\nStartHTML:abc\r\n")); err == nil || err.Error() != "CF_HTML 偏移无效" {
		t.Fatalf("坏偏移错误 = %v", err)
	}
	if _, err := ReadCfHtmlHeader([]byte("Version:0.9\r\nStartHTML:-1\r\n")); err == nil || err.Error() != "CF_HTML 偏移无效" {
		t.Fatalf("负偏移错误 = %v", err)
	}
	if _, err := ReadCfHtmlHeader([]byte("Version:0.9\r\nStartHTML:1.5\r\n")); err == nil || err.Error() != "CF_HTML 偏移无效" {
		t.Fatalf("小数偏移错误 = %v", err)
	}
	header, err := ReadCfHtmlHeader([]byte("Version:0.9\r\n"))
	if err != nil || header.StartHTML != nil {
		t.Fatalf("可选偏移应为 nil：%+v,%v", header, err)
	}
	header, err = ReadCfHtmlHeader([]byte("Version: 0.9 \r\nStartHTML: 0x10 \r\n"))
	if err != nil || header.StartHTML == nil || *header.StartHTML != 16 {
		t.Fatalf("JS 数字解析失败：%+v,%v", header, err)
	}
}

func TestCfHtmlRejectsOversizedFragment(t *testing.T) {
	big := strings.Repeat("a", 16*1024*1024+1)
	if _, err := BuildCfHtml(big, ""); err == nil || err.Error() != "CF_HTML 片段过大" {
		t.Fatalf("超大片段错误 = %v", err)
	}
}
