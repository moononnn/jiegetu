package main

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// 测试二进制可被 queryWindowRegions 当假 helper 重新拉起：从文件读 payload，
// 可选记录 args、延迟、溢出，绝不执行真实窗口扫描。
func init() {
	if payload, ok := os.LookupEnv("GOAPP_FAKE_WR_PAYLOAD"); ok {
		os.Exit(runFakeWindowRegionsHelper(payload))
	}
}

func runFakeWindowRegionsHelper(payloadPath string) int {
	args := os.Args[1:]
	if argsPath := os.Getenv("GOAPP_FAKE_WR_ARGS"); argsPath != "" {
		_ = os.WriteFile(argsPath, []byte(strings.Join(args, "\n")), 0o644)
	}
	if ms := os.Getenv("GOAPP_FAKE_WR_DELAY_MS"); ms != "" {
		if n, err := strconv.Atoi(ms); err == nil {
			time.Sleep(time.Duration(n) * time.Millisecond)
		}
	}
	if len(args) > 0 && args[0] == "--window-regions-msaa" {
		if detail := os.Getenv("GOAPP_FAKE_WR_DETAIL_PAYLOAD"); detail != "" {
			payloadPath = detail
		}
	}
	data, err := os.ReadFile(payloadPath)
	if err != nil {
		return 3
	}
	if os.Getenv("GOAPP_FAKE_WR_OVERFLOW") != "" {
		data = append(data, bytes.Repeat([]byte(" "), 70000)...)
	}
	_, _ = os.Stdout.Write(data)
	return 0
}

func fakeWindowRegionsHelper(t *testing.T, payload string) (exe, argsPath string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "payload.json")
	if err := os.WriteFile(p, []byte(payload), 0o644); err != nil {
		t.Fatal(err)
	}
	argsPath = filepath.Join(t.TempDir(), "args.txt")
	t.Setenv("GOAPP_FAKE_WR_PAYLOAD", p)
	t.Setenv("GOAPP_FAKE_WR_ARGS", argsPath)
	return exe, argsPath
}

func fakeWindowRegionDetailHelper(t *testing.T, payload string) (exe, argsPath string) {
	t.Helper()
	exe, argsPath = fakeWindowRegionsHelper(t, `[]`)
	p := filepath.Join(t.TempDir(), "detail.json")
	if err := os.WriteFile(p, []byte(payload), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOAPP_FAKE_WR_DETAIL_PAYLOAD", p)
	return exe, argsPath
}

func TestQueryWindowRegionsProtocolAndPick(t *testing.T) {
	payload := `[
	  {"bounds":{"x":-10,"y":0,"width":30,"height":30},"client":null,"nativeKey":"00000001:00000002:0000000000000003","regions":[{"x":-5,"y":5,"width":20,"height":20},{"x":-5,"y":5,"width":20,"height":20},{"x":10,"y":10,"width":9,"height":8}]},
	  {"bounds":{"x":20,"y":10,"width":50,"height":40},"client":{"x":22,"y":12,"width":46,"height":36},"blocked":true},
	  {"bounds":{"x":20,"y":10,"width":50,"height":40},"client":{"x":20,"y":10,"width":50,"height":40}}
	]`
	exe, argsPath := fakeWindowRegionsHelper(t, payload)
	rows, err := queryWindowRegions(context.Background(), exe)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 {
		t.Fatalf("rows = %d", len(rows))
	}
	if rows[0].blocked || rows[0].bounds != image.Rect(-10, 0, 20, 30) || !rows[0].client.Empty() {
		t.Fatalf("row0 = %+v", rows[0])
	}
	// 重复区域去重，保留优先级顺序。
	if len(rows[0].elements) != 2 ||
		rows[0].elements[0] != image.Rect(-5, 5, 15, 25) ||
		rows[0].elements[1] != image.Rect(10, 10, 19, 18) {
		t.Fatalf("row0 elements = %v", rows[0].elements)
	}
	if !rows[1].blocked || rows[1].client != image.Rect(22, 12, 68, 48) {
		t.Fatalf("row1 = %+v", rows[1])
	}
	if rows[2].blocked || rows[2].bounds != rows[2].client {
		t.Fatalf("row2 = %+v", rows[2])
	}

	gotArgs, err := os.ReadFile(argsPath)
	if err != nil {
		t.Fatal(err)
	}
	wantArgs := strings.Join([]string{"--window-regions", strconv.Itoa(os.Getpid())}, "\n")
	if string(gotArgs) != wantArgs {
		t.Fatalf("args = %q，应为 %q", gotArgs, wantArgs)
	}

	// 下游对拍：blocked 行不穿透；前排行命中元素。
	frame := image.Rect(-10, 0, 70, 50)
	if _, ok := pickWindowRegion(frame, image.Pt(40, 20), rows, 100, 100); ok {
		t.Fatal("blocked 行不应穿透")
	}
	got, ok := pickWindowRegion(frame, image.Pt(5, 5), rows, 100, 100)
	if !ok || got != image.Rect(5, 5, 25, 25) {
		t.Fatalf("元素命中 = %v %t", got, ok)
	}
}

func TestParseWindowRegionsAcceptsEmpty(t *testing.T) {
	rows, err := parseWindowRegions([]byte("[]"))
	if err != nil || len(rows) != 0 {
		t.Fatalf("err=%v rows=%v", err, rows)
	}
}

func TestParseWindowRegionsRejects(t *testing.T) {
	bounds := `{"x":0,"y":0,"width":10,"height":10}`
	row := func(extra string) string { return `{"bounds":` + bounds + `,"client":null` + extra + `}` }
	cases := []struct {
		name    string
		payload string
	}{
		{"null", "null"},
		{"对象", `{"bounds":{}}`},
		{"行非对象", `[null]`},
		{"字段缺失", `[{"bounds":` + bounds + `}]`},
		{"未知字段", "[" + row(`,"x":1`) + "]"},
		{"nativeKey 非法", "[" + row(`,"nativeKey":"zz"`) + "]"},
		{"nativeKey 重复", "[" + row(`,"nativeKey":"00000001:00000002:0000000000000003"`) + "," + row(`,"nativeKey":"00000001:00000002:0000000000000003"`) + "]"},
		{"client 越界", `[{"bounds":` + bounds + `,"client":{"x":5,"y":5,"width":10,"height":10}}]`},
		{"blocked 非 true", `[{"bounds":` + bounds + `,"client":null,"blocked":false}]`},
		{"blocked 带 regions", `[{"bounds":` + bounds + `,"client":null,"blocked":true,"regions":[]}]`},
		{"detailRoot 非 true", `[{"bounds":` + bounds + `,"client":null,"detailRoot":false,"nativeKey":"00000001:00000002:0000000000000003"}]`},
		{"元素过小", `[{"bounds":{"x":-100,"y":-100,"width":200,"height":200},"client":null,"regions":[{"x":0,"y":0,"width":7,"height":8}]}]`},
		{"元素越界", `[{"bounds":{"x":-100,"y":-100,"width":200,"height":200},"client":null,"regions":[{"x":-200,"y":0,"width":10,"height":10}]}]`},
		{"矩形宽度 0", `[{"bounds":{"x":0,"y":0,"width":0,"height":10},"client":null}]`},
		{"坐标越界", `[{"bounds":{"x":1000001,"y":0,"width":10,"height":10},"client":null}]`},
		{"最小整数坐标越界", `[{"bounds":{"x":-9223372036854775808,"y":0,"width":10,"height":10},"client":null}]`},
		{"坐标 null 不能当零", `[{"bounds":{"x":null,"y":0,"width":10,"height":10},"client":null}]`},
		{"元素数组不能为 null", "[" + row(`,"regions":null`) + "]"},
		{"尺寸越界", `[{"bounds":{"x":0,"y":0,"width":4000001,"height":10},"client":null}]`},
		{"非整数坐标", `[{"bounds":{"x":0.5,"y":0,"width":10,"height":10},"client":null}]`},
		{"行数超限", repeatSimpleRows(129)},
		{"每行区域超限", repeatRegionRows(1, 129)},
		{"区域总数超限", repeatRegionRows(3, 128)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := parseWindowRegions([]byte(tc.payload)); err == nil {
				t.Fatal("应拒绝")
			}
		})
	}
}

func repeatSimpleRows(n int) string {
	row := `{"bounds":{"x":0,"y":0,"width":10,"height":10},"client":null}`
	return "[" + strings.Repeat(row+",", n-1) + row + "]"
}

func repeatRegionRows(rows, perRow int) string {
	regionList := "["
	for i := 0; i < perRow; i++ {
		if i > 0 {
			regionList += ","
		}
		regionList += `{"x":` + strconv.Itoa(i*10) + `,"y":0,"width":10,"height":10}`
	}
	regionList += "]"
	row := `{"bounds":{"x":-2000,"y":-2000,"width":4000,"height":4000},"client":null,"regions":` + regionList + `}`
	return "[" + strings.Repeat(row+",", rows-1) + row + "]"
}

func TestQueryWindowRegionsOverflow(t *testing.T) {
	exe, _ := fakeWindowRegionsHelper(t, `[]`)
	t.Setenv("GOAPP_FAKE_WR_OVERFLOW", "1")
	if _, err := queryWindowRegions(context.Background(), exe); err == nil {
		t.Fatal("输出超限应报错")
	}
}

func TestQueryWindowRegionsTimeout(t *testing.T) {
	exe, _ := fakeWindowRegionsHelper(t, `[]`)
	t.Setenv("GOAPP_FAKE_WR_DELAY_MS", "2000")
	start := time.Now()
	if _, err := queryWindowRegions(context.Background(), exe); err == nil {
		t.Fatal("超时应报错")
	}
	if elapsed := time.Since(start); elapsed > 1500*time.Millisecond {
		t.Fatalf("未及时超时：%v", elapsed)
	}
}

func TestQueryWindowRegionsEmptyPayload(t *testing.T) {
	exe, _ := fakeWindowRegionsHelper(t, "")
	if _, err := queryWindowRegions(context.Background(), exe); err == nil {
		t.Fatal("空输出应报错")
	}
}

func TestQueryWindowRegionsBadHelper(t *testing.T) {
	if _, err := queryWindowRegions(context.Background(), ""); err == nil {
		t.Fatal("空 helper 应报错")
	}
	if _, err := queryWindowRegions(context.Background(), "relative.exe"); err == nil {
		t.Fatal("相对 helper 应报错")
	}
}

func TestQueryWindowRegionDetailsProtocol(t *testing.T) {
	detail := `[{"nativeKey":"0000000a:00000001:0000000000000001","bounds":{"x":0,"y":0,"width":100,"height":80},"client":{"x":2,"y":3,"width":96,"height":74},"regions":[{"x":5,"y":6,"width":20,"height":16},{"x":5,"y":6,"width":20,"height":16},{"x":30,"y":10,"width":9,"height":8}]}]`
	exe, argsPath := fakeWindowRegionDetailHelper(t, detail)
	targets := []windowRegion{{
		bounds: image.Rect(0, 0, 100, 80), client: image.Rect(2, 3, 98, 77),
		nativeKey: "0000000a:00000001:0000000000000001", detailRoot: true,
	}}
	rows, err := queryWindowRegionDetails(context.Background(), exe, os.Getpid(), targets)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || len(rows[0].elements) != 2 ||
		rows[0].elements[0] != image.Rect(5, 6, 25, 22) ||
		rows[0].elements[1] != image.Rect(30, 10, 39, 18) {
		t.Fatalf("details = %+v", rows)
	}
	if rows[0].nativeKey != targets[0].nativeKey {
		t.Fatalf("nativeKey = %q", rows[0].nativeKey)
	}
	gotArgs, err := os.ReadFile(argsPath)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Join([]string{
		"--window-regions-msaa", strconv.Itoa(os.Getpid()),
		targets[0].nativeKey, "0", "0", "100", "80", "2", "3", "96", "74",
	}, "\n")
	if string(gotArgs) != want {
		t.Fatalf("args = %q，应为 %q", gotArgs, want)
	}
}

func TestQueryWindowRegionDetailsRejectsTargets(t *testing.T) {
	exe, _ := fakeWindowRegionDetailHelper(t, `[]`)
	valid := windowRegion{bounds: image.Rect(0, 0, 10, 10), client: image.Rect(0, 0, 10, 10), nativeKey: "0000000a:00000001:0000000000000001", detailRoot: true}
	cases := []struct {
		name    string
		pid     int
		targets []windowRegion
	}{
		{"空目标", os.Getpid(), nil},
		{"三个目标", os.Getpid(), []windowRegion{valid, valid, valid}},
		{"未标记", os.Getpid(), []windowRegion{{bounds: valid.bounds, client: valid.client, nativeKey: valid.nativeKey}}},
		{"无客户区", os.Getpid(), []windowRegion{{bounds: valid.bounds, nativeKey: valid.nativeKey, detailRoot: true}}},
		{"身份重复", os.Getpid(), []windowRegion{valid, valid}},
		{"属于本应用", os.Getpid(), []windowRegion{{bounds: valid.bounds, client: valid.client, nativeKey: fmt.Sprintf("%08x:00000001:0000000000000001", os.Getpid()), detailRoot: true}}},
		{"客户区越界", os.Getpid(), []windowRegion{{bounds: image.Rect(0, 0, 10, 10), client: image.Rect(5, 5, 20, 20), nativeKey: valid.nativeKey, detailRoot: true}}},
		{"进程标识无效", 0, []windowRegion{valid}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := queryWindowRegionDetails(context.Background(), exe, tc.pid, tc.targets); err == nil {
				t.Fatal("应拒绝")
			}
		})
	}
	if _, err := queryWindowRegionDetails(context.Background(), "", os.Getpid(), []windowRegion{valid}); err == nil {
		t.Fatal("空 helper 应报错")
	}
	if _, err := queryWindowRegionDetails(context.Background(), "relative.exe", os.Getpid(), []windowRegion{valid}); err == nil {
		t.Fatal("相对 helper 应报错")
	}
}

func detailRow(key, extra string) string {
	return `{"nativeKey":"` + key + `","bounds":{"x":0,"y":0,"width":100,"height":80},"client":{"x":2,"y":3,"width":96,"height":74}` + extra + `}`
}

func TestParseWindowRegionDetailsRejects(t *testing.T) {
	key := "0000000a:00000001:0000000000000001"
	otherKey := "0000000b:00000001:0000000000000002"
	thirdKey := "0000000c:00000001:0000000000000003"
	cases := []struct {
		name    string
		payload string
	}{
		{"空", ""},
		{"null", "null"},
		{"对象", `{}`},
		{"字段缺失", `[{"nativeKey":"` + key + `","bounds":{"x":0,"y":0,"width":100,"height":80},"client":{"x":2,"y":3,"width":96,"height":74}}]`},
		{"未知字段", `[` + detailRow(key, `,"regions":[],"x":1`) + `]`},
		{"身份非法", `[{"nativeKey":"zz","bounds":{"x":0,"y":0,"width":100,"height":80},"client":{"x":2,"y":3,"width":96,"height":74},"regions":[]}]`},
		{"身份重复", `[` + detailRow(key, `,"regions":[]`) + `,` + detailRow(key, `,"regions":[]`) + `]`},
		{"客户区为空", `[{"nativeKey":"` + key + `","bounds":{"x":0,"y":0,"width":100,"height":80},"client":null,"regions":[]}]`},
		{"客户区越界", `[{"nativeKey":"` + key + `","bounds":{"x":0,"y":0,"width":100,"height":80},"client":{"x":5,"y":5,"width":100,"height":100},"regions":[]}]`},
		{"区域非数组", `[` + detailRow(key, `,"regions":{}`) + `]`},
		{"区域为 null", `[` + detailRow(key, `,"regions":null`) + `]`},
		{"区域过小", `[` + detailRow(key, `,"regions":[{"x":5,"y":5,"width":7,"height":8}]`) + `]`},
		{"区域越界", `[` + detailRow(key, `,"regions":[{"x":90,"y":70,"width":20,"height":20}]`) + `]`},
		{"区域等于客户区", `[` + detailRow(key, `,"regions":[{"x":2,"y":3,"width":96,"height":74}]`) + `]`},
		{"行数超限", `[` + detailRow(key, `,"regions":[]`) + `,` + detailRow(otherKey, `,"regions":[]`) + `,` + detailRow(thirdKey, `,"regions":[]`) + `]`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := parseWindowRegionDetails([]byte(tc.payload)); err == nil {
				t.Fatal("应拒绝")
			}
		})
	}
}

func TestMergeWindowRegionDetailsAndPatch(t *testing.T) {
	base := []windowRegion{
		{bounds: image.Rect(0, 0, 100, 80), client: image.Rect(2, 3, 98, 77), nativeKey: "0000000a:00000001:0000000000000001", detailRoot: true, elements: []image.Rectangle{image.Rect(5, 6, 15, 16)}},
		{bounds: image.Rect(200, 0, 300, 80), client: image.Rect(202, 3, 298, 77), blocked: true, nativeKey: "0000000b:00000001:0000000000000002", detailRoot: true},
		{bounds: image.Rect(0, 100, 60, 160), client: image.Rect(1, 101, 59, 159), nativeKey: "0000000c:00000001:0000000000000003", detailRoot: true},
	}
	details := []windowRegion{
		{bounds: base[0].bounds, client: base[0].client, nativeKey: base[0].nativeKey, elements: []image.Rectangle{
			image.Rect(5, 6, 15, 16), image.Rect(20, 20, 40, 40), image.Rect(50, 50, 60, 60),
		}},
		{bounds: base[2].bounds, client: base[2].client, nativeKey: base[2].nativeKey, elements: []image.Rectangle{image.Rect(2, 102, 12, 112)}},
	}
	merged, err := mergeWindowRegionDetails(base, details)
	if err != nil {
		t.Fatal(err)
	}
	if len(merged) != 3 || !merged[1].blocked {
		t.Fatalf("merged = %+v", merged)
	}
	if len(merged[0].elements) != 3 || merged[0].elements[2] != image.Rect(50, 50, 60, 60) {
		t.Fatalf("row0 elements = %v", merged[0].elements)
	}
	if len(merged[2].elements) != 1 || merged[2].elements[0] != image.Rect(2, 102, 12, 112) {
		t.Fatalf("row2 elements = %v", merged[2].elements)
	}
	if len(base[0].elements) != 1 || len(base[2].elements) != 0 {
		t.Fatalf("基准被改动：%+v", base)
	}
	patches := createWindowRegionDetailPatch(base, merged)
	if len(patches) != 2 || patches[0].Index != 0 || patches[1].Index != 2 {
		t.Fatalf("patches = %+v", patches)
	}
	if patches[0].Client == nil || *patches[0].Client != rectToFrameRect(base[0].client) {
		t.Fatalf("patch0 client = %+v", patches[0].Client)
	}
	if len(patches[0].Regions) != 2 || patches[0].Regions[0] != rectToFrameRect(image.Rect(20, 20, 40, 40)) {
		t.Fatalf("patch0 regions = %+v", patches[0].Regions)
	}
	for _, patch := range patches {
		if patch.Index == 1 {
			t.Fatal("阻挡行不应有补丁")
		}
	}
}

func TestMergeWindowRegionDetailsRejects(t *testing.T) {
	base := []windowRegion{{bounds: image.Rect(0, 0, 100, 80), client: image.Rect(2, 3, 98, 77), nativeKey: "0000000a:00000001:0000000000000001", detailRoot: true}}
	unknown := windowRegion{bounds: base[0].bounds, client: base[0].client, nativeKey: "0000000a:00000001:0000000000000009", elements: []image.Rectangle{image.Rect(5, 5, 15, 15)}}
	if _, err := mergeWindowRegionDetails(base, []windowRegion{unknown}); err == nil {
		t.Fatal("未知根应拒绝")
	}
	changed := unknown
	changed.nativeKey = base[0].nativeKey
	changed.bounds = image.Rect(1, 0, 101, 80)
	if _, err := mergeWindowRegionDetails(base, []windowRegion{changed}); err == nil {
		t.Fatal("几何变化应拒绝")
	}
	dup := []windowRegion{
		{bounds: base[0].bounds, client: base[0].client, nativeKey: base[0].nativeKey, elements: []image.Rectangle{image.Rect(5, 5, 15, 15)}},
		{bounds: base[0].bounds, client: base[0].client, nativeKey: base[0].nativeKey, elements: []image.Rectangle{image.Rect(6, 6, 16, 16)}},
	}
	if _, err := mergeWindowRegionDetails(base, dup); err == nil {
		t.Fatal("细节身份重复应拒绝")
	}
	merged, err := mergeWindowRegionDetails(base, nil)
	if err != nil || len(merged) != 1 || len(merged[0].elements) != 0 {
		t.Fatalf("空细节应原样返回：%+v %v", merged, err)
	}
}

func regionElement(i int) image.Rectangle {
	x := (i % 200) * 9
	y := (i / 200) * 9
	return image.Rect(x, y, x+8, y+8)
}

func regionElements(offset, n int) []image.Rectangle {
	out := make([]image.Rectangle, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, regionElement(offset+i))
	}
	return out
}

func TestMergeWindowRegionDetailsCaps(t *testing.T) {
	bounds := image.Rect(0, 0, 2000, 2000)
	client := image.Rect(0, 0, 2000, 2000)
	t.Run("每行上限", func(t *testing.T) {
		base := []windowRegion{{bounds: bounds, client: client, nativeKey: "0000000a:00000001:0000000000000001", detailRoot: true, elements: regionElements(0, 10)}}
		details := []windowRegion{{bounds: bounds, client: client, nativeKey: base[0].nativeKey, elements: regionElements(100, 128)}}
		merged, err := mergeWindowRegionDetails(base, details)
		if err != nil {
			t.Fatal(err)
		}
		if len(merged[0].elements) != windowRegionsMaxPerRow {
			t.Fatalf("每行上限 = %d", len(merged[0].elements))
		}
	})
	t.Run("总数上限", func(t *testing.T) {
		base := []windowRegion{
			{bounds: bounds, client: client, nativeKey: "0000000a:00000001:0000000000000001", detailRoot: true, elements: regionElements(0, 10)},
			{bounds: bounds, client: client, nativeKey: "0000000b:00000001:0000000000000002", detailRoot: true, elements: regionElements(200, 190)},
		}
		details := []windowRegion{{bounds: bounds, client: client, nativeKey: base[0].nativeKey, elements: regionElements(500, 128)}}
		merged, err := mergeWindowRegionDetails(base, details)
		if err != nil {
			t.Fatal(err)
		}
		if added := len(merged[0].elements) - len(base[0].elements); added != windowRegionsMaxTotal-200 {
			t.Fatalf("总数上限新增 = %d", added)
		}
	})
}

func TestWindowRegionDetailTargets(t *testing.T) {
	rows := []windowRegion{
		{bounds: image.Rect(0, 0, 10, 10), client: image.Rect(0, 0, 10, 10), nativeKey: "0000000a:00000001:0000000000000001", detailRoot: true},
		{bounds: image.Rect(0, 0, 10, 10), blocked: true, client: image.Rect(0, 0, 10, 10), nativeKey: "0000000b:00000001:0000000000000002", detailRoot: true},
		{bounds: image.Rect(0, 0, 10, 10), nativeKey: "0000000c:00000001:0000000000000003", detailRoot: true},
		{bounds: image.Rect(0, 0, 10, 10), client: image.Rect(0, 0, 10, 10), nativeKey: "0000000d:00000001:0000000000000004", detailRoot: true},
		{bounds: image.Rect(0, 0, 10, 10), client: image.Rect(0, 0, 10, 10), nativeKey: "0000000e:00000001:0000000000000005", detailRoot: true},
	}
	got := windowRegionDetailTargets(rows)
	if len(got) != 2 || got[0].nativeKey != rows[0].nativeKey || got[1].nativeKey != rows[3].nativeKey {
		t.Fatalf("targets = %+v", got)
	}
	if windowRegionDetailTargets(nil) != nil {
		t.Fatal("空表应返回空")
	}
}

func TestQueryWindowRegionDetailsTimeout(t *testing.T) {
	exe, _ := fakeWindowRegionDetailHelper(t, `[]`)
	t.Setenv("GOAPP_FAKE_WR_DELAY_MS", "2000")
	targets := []windowRegion{{bounds: image.Rect(0, 0, 10, 10), client: image.Rect(0, 0, 10, 10), nativeKey: "0000000a:00000001:0000000000000001", detailRoot: true}}
	start := time.Now()
	if _, err := queryWindowRegionDetails(context.Background(), exe, os.Getpid(), targets); err == nil {
		t.Fatal("超时应报错")
	}
	if elapsed := time.Since(start); elapsed > 1500*time.Millisecond {
		t.Fatalf("未及时超时：%v", elapsed)
	}
}
