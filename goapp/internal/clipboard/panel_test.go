package clipboard

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const fixedMillis = int64(1796220000000)

func fixedNow() func() int64 {
	return func() int64 { return fixedMillis }
}

func textRow(id int64, order int, text string) ManifestRow {
	return ManifestRow{ID: id, PanelOrder: order, Kind: "text", Text: text}
}

func TestBuildPanelManifestKeepsHolesAndLastOccupied(t *testing.T) {
	manifest, err := BuildPanelManifest([]ManifestRow{
		textRow(2, 2, "乙"),
		textRow(4, 4, "丁"),
	}, fixedNow())
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Version != PanelVersion || manifest.UpdatedAt != fixedMillis {
		t.Fatalf("版本/时间戳不对：%+v", manifest)
	}
	if len(manifest.Slots) != 4 {
		t.Fatalf("应排到最后的占用格位 4，实际 %d", len(manifest.Slots))
	}
	wantKinds := []string{"empty", "text", "empty", "text"}
	wantIDs := []int64{0, 2, 0, 4}
	for i, want := range wantKinds {
		if manifest.Slots[i].Kind != want || manifest.Slots[i].ID != wantIDs[i] {
			t.Fatalf("第 %d 格 = %+v，want kind=%s id=%d", i+1, manifest.Slots[i], want, wantIDs[i])
		}
	}

	withTrailingHole, err := BuildPanelManifest([]ManifestRow{
		textRow(2, 2, "乙"),
		{ID: 5, PanelOrder: 5, Kind: "image"},
	}, fixedNow())
	if err != nil {
		t.Fatal(err)
	}
	if len(withTrailingHole.Slots) != 5 {
		t.Fatalf("末尾被跳过的格子仍要保留到 5，实际 %d", len(withTrailingHole.Slots))
	}
	if withTrailingHole.Slots[4].Kind != "empty" {
		t.Fatal("拿不出图的图片行应留成空洞")
	}
}

func TestBuildPanelManifestSampleShape(t *testing.T) {
	rows := make([]ManifestRow, 0, 9)
	texts := []string{
		"继续哈",
		"看不懂，你帮我用大白话讲一下哈",
		"请参考图1人物动作神态，给图2人物做一个一样的表情包",
		"", // 第 4 格是图片
		"稍等一下哈，我马上看",
		"这个不太行，再改一版",
		"好啦可以了，谢谢",
		"我先去吃个饭，回来再说",
		"收到，马上办",
	}
	for i, text := range texts {
		order := i + 1
		if order == 4 {
			rows = append(rows, ManifestRow{ID: 4, PanelOrder: order, Kind: "files",
				Files:     []string{`D:\pics\sample.png`},
				ImagePath: `D:\pics\sample.png`})
			continue
		}
		rows = append(rows, textRow(int64(order), order, text))
	}
	manifest, err := BuildPanelManifest(rows, fixedNow())
	if err != nil {
		t.Fatal(err)
	}
	if len(manifest.Slots) != 9 {
		t.Fatalf("样本应为九格，实际 %d", len(manifest.Slots))
	}
	image := manifest.Slots[3]
	if image.Kind != "image" || image.File != `D:\pics\sample.png` || image.Text != "" {
		t.Fatalf("图片格形状不对：%+v", image)
	}
	if manifest.Slots[0].Kind != "text" || manifest.Slots[0].Text != "继续哈" || manifest.Slots[0].File != "" {
		t.Fatalf("文字格形状不对：%+v", manifest.Slots[0])
	}
}

func TestBuildPanelManifestNilWhenNothingFillable(t *testing.T) {
	manifest, err := BuildPanelManifest(nil, fixedNow())
	if err != nil || manifest != nil {
		t.Fatalf("空输入应 nil,nil：%+v,%v", manifest, err)
	}
	manifest, err = BuildPanelManifest([]ManifestRow{{ID: 1, PanelOrder: 1, Kind: "image"}}, fixedNow())
	if err != nil || manifest != nil {
		t.Fatalf("无可填充格应 nil,nil：%+v,%v", manifest, err)
	}
	manifest, err = BuildPanelManifest([]ManifestRow{textRow(1, 1, "")}, fixedNow())
	if err != nil || manifest != nil {
		t.Fatalf("空白文字应 nil,nil：%+v,%v", manifest, err)
	}
}

func TestBuildPanelManifestRejectsBadOrders(t *testing.T) {
	cases := []struct {
		name string
		rows []ManifestRow
	}{
		{"零格位", []ManifestRow{textRow(1, 0, "x")}},
		{"十格位", []ManifestRow{textRow(1, 10, "x")}},
		{"负格位", []ManifestRow{textRow(1, -1, "x")}},
		{"重复格位", []ManifestRow{textRow(1, 1, "甲"), textRow(2, 1, "乙")}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			manifest, err := BuildPanelManifest(tc.rows, fixedNow())
			if err == nil || manifest != nil {
				t.Fatalf("非法格位应报错：%+v,%v", manifest, err)
			}
		})
	}
}

func TestBuildPanelManifestImageRules(t *testing.T) {
	manifest, err := BuildPanelManifest([]ManifestRow{
		{ID: 1, PanelOrder: 1, Kind: "image", ImagePath: `C:\pics\a.png`},
	}, fixedNow())
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Slots[0].File != `C:\pics\a.png` {
		t.Fatalf("纯图应写绝对路径：%+v", manifest.Slots[0])
	}

	if _, err := BuildPanelManifest([]ManifestRow{
		{ID: 1, PanelOrder: 1, Kind: "image", ImagePath: `pics/a.png`},
	}, fixedNow()); err == nil {
		t.Fatal("相对图片路径必须拒绝")
	}

	manifest, err = BuildPanelManifest([]ManifestRow{
		{ID: 1, PanelOrder: 1, Kind: "files", Files: []string{`C:\a.PNG`, `C:\b.jpg`}, ImagePath: `C:\a.PNG`},
	}, fixedNow())
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Slots[0].Kind != "image" || manifest.Slots[0].File != `C:\a.PNG` {
		t.Fatalf("全图片文件行应走图片格：%+v", manifest.Slots[0])
	}

	manifest, err = BuildPanelManifest([]ManifestRow{
		{ID: 1, PanelOrder: 1, Kind: "files", Files: []string{`C:\a.png`, `C:\b.txt`}, ImagePath: `C:\a.png`},
		textRow(2, 2, "乙"),
	}, fixedNow())
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Slots[0].Kind != "empty" || manifest.Slots[1].Text != "乙" {
		t.Fatalf("混合文件不能当图片格：%+v", manifest.Slots)
	}

	if manifest, err = BuildPanelManifest([]ManifestRow{
		{ID: 1, PanelOrder: 1, Kind: "files", Files: []string{`C:\a.png`, `C:\b.txt`}},
	}, fixedNow()); err != nil || manifest != nil {
		t.Fatalf("只有不可用文件行应 nil,nil：%+v,%v", manifest, err)
	}

	manifest, err = BuildPanelManifest([]ManifestRow{
		{ID: 1, PanelOrder: 1, Kind: "text", Text: "好", ImagePath: `相对路径.png`},
	}, fixedNow())
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Slots[0].Text != "好" {
		t.Fatalf("非图片行不该校验 ImagePath：%+v", manifest.Slots[0])
	}
}

func TestBuildPanelManifestTextNormalization(t *testing.T) {
	manifest, err := BuildPanelManifest([]ManifestRow{textRow(1, 1, "a\r\nb\rc")}, fixedNow())
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Slots[0].Text != "a\nb\nc" {
		t.Fatalf("换行未统一：%q", manifest.Slots[0].Text)
	}
	long := strings.Repeat("字", PanelTextMax+1)
	manifest, err = BuildPanelManifest([]ManifestRow{textRow(1, 1, long)}, fixedNow())
	if err != nil || manifest != nil {
		t.Fatalf("超长文字应无可用格：%+v,%v", manifest, err)
	}
}

func TestPublishRejectsInvalidManifestBeforeCreatingDirectory(t *testing.T) {
	for _, bad := range []Manifest{
		{Version: 2, Slots: []Slot{{ID: 1, Kind: "text", Text: "旧"}}},
		{Version: 1, Slots: []Slot{{Kind: "empty"}}},
		{Version: 1, Slots: []Slot{{ID: 1, Kind: "image", File: "relative.png"}}},
		{Version: 1, Slots: []Slot{{ID: 1, Kind: "text", Text: "a\rb"}}},
	} {
		dir := filepath.Join(t.TempDir(), "尚未创建")
		if err := PublishPanel(dir, &bad); err == nil {
			t.Fatalf("接受坏清单：%+v", bad)
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("校验失败不该创建目录：%v", err)
		}
	}
}

func TestPublishPanelNilDoesNothing(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "nested", "Jiegetu-Go-Preview")
	if err := PublishPanel(dir, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("nil manifest 不得建目录：%v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, PanelFileName)); !os.IsNotExist(err) {
		t.Fatalf("nil manifest 不得写文件：%v", err)
	}
	if err := PublishPanel("相对目录", nil); err != nil {
		t.Fatalf("nil manifest 应直接返回：%v", err)
	}
}

func TestPublishPanelExactShapeAndReaderCompatibility(t *testing.T) {
	dir := t.TempDir()
	manifest, err := BuildPanelManifest([]ManifestRow{
		textRow(1, 1, "继续哈"),
		textRow(3, 3, "第一行\n第二行"),
		{ID: 4, PanelOrder: 4, Kind: "image", ImagePath: `C:\pics\a.png`},
	}, fixedNow())
	if err != nil {
		t.Fatal(err)
	}
	if err := PublishPanel(dir, manifest); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, PanelFileName))
	if err != nil {
		t.Fatal(err)
	}
	expectedExact := "{\n  \"version\": 1,\n  \"updatedAt\": 1796220000000,\n  \"slots\": [\n    {\n      \"id\": 1,\n      \"kind\": \"text\",\n      \"text\": \"继续哈\"\n    },\n    {\n      \"kind\": \"empty\"\n    },\n    {\n      \"id\": 3,\n      \"kind\": \"text\",\n      \"text\": \"第一行\\n第二行\"\n    },\n    {\n      \"id\": 4,\n      \"kind\": \"image\",\n      \"file\": \"C:\\\\pics\\\\a.png\"\n    }\n  ]\n}\n"
	if string(raw) != expectedExact {
		t.Fatalf("JSON 形状不符：\n%s\nwant\n%s", raw, expectedExact)
	}

	// 按便签墙 readPanel 的语义读回：空位占位置、file 优先、多行原文保留。
	var list struct {
		Version int `json:"version"`
		Slots   []struct {
			ID   int64  `json:"id"`
			Kind string `json:"kind"`
			Text string `json:"text"`
			File string `json:"file"`
		} `json:"slots"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatal(err)
	}
	if list.Version != 1 || len(list.Slots) != 4 {
		t.Fatalf("读者看到 version=%d slots=%d", list.Version, len(list.Slots))
	}
	if list.Slots[0].Text != "继续哈" || list.Slots[0].File != "" {
		t.Fatalf("文字格读取不对：%+v", list.Slots[0])
	}
	if list.Slots[1].Kind != "empty" || list.Slots[1].Text != "" || list.Slots[1].File != "" {
		t.Fatalf("空洞未占位：%+v", list.Slots[1])
	}
	if list.Slots[2].Text != "第一行\n第二行" {
		t.Fatalf("多行文字被改：%q", list.Slots[2].Text)
	}
	if list.Slots[3].File != `C:\pics\a.png` || list.Slots[3].Text != "" {
		t.Fatalf("图片格读取不对：%+v", list.Slots[3])
	}
}

func TestPublishPanelOverwriteFailureKeepsPreviousAndCleansTemp(t *testing.T) {
	dir := t.TempDir()
	first, err := BuildPanelManifest([]ManifestRow{textRow(1, 1, "旧内容")}, fixedNow())
	if err != nil {
		t.Fatal(err)
	}
	if err := PublishPanel(dir, first); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(filepath.Join(dir, PanelFileName))
	if err != nil {
		t.Fatal(err)
	}

	original := renameFile
	t.Cleanup(func() { renameFile = original })
	renameFile = func(string, string) error { return errors.New("发布失败") }

	second, err := BuildPanelManifest([]ManifestRow{textRow(1, 1, "新内容")}, fixedNow())
	if err != nil {
		t.Fatal(err)
	}
	if err := PublishPanel(dir, second); err == nil {
		t.Fatal("rename 失败应报错")
	}
	after, err := os.ReadFile(filepath.Join(dir, PanelFileName))
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("失败后上一份清单被改动")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".tmp") {
			t.Fatalf("失败后留下临时文件：%s", entry.Name())
		}
	}

	renameFile = original
	if err := PublishPanel(dir, second); err != nil {
		t.Fatal(err)
	}
	final, err := os.ReadFile(filepath.Join(dir, PanelFileName))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(final), "新内容") {
		t.Fatal("修好后应能覆盖上一份")
	}
}

func TestPublishPanelKeepsHTMLCharactersVerbatim(t *testing.T) {
	dir := t.TempDir()
	manifest, err := BuildPanelManifest([]ManifestRow{textRow(1, 1, "a<b&c>d")}, fixedNow())
	if err != nil {
		t.Fatal(err)
	}
	if err := PublishPanel(dir, manifest); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, PanelFileName))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"text": "a<b&c>d"`) {
		t.Fatalf("HTML 字符不应被 Go 默认转义：%s", raw)
	}
}

func TestPublishPanelRejectsRelativeDir(t *testing.T) {
	manifest, err := BuildPanelManifest([]ManifestRow{textRow(1, 1, "x")}, fixedNow())
	if err != nil {
		t.Fatal(err)
	}
	relative := "clipboard-panel-relative-should-not-exist"
	if err := PublishPanel(relative, manifest); err == nil {
		t.Fatal("相对目录必须拒绝")
	}
	if _, err := os.Stat(relative); !os.IsNotExist(err) {
		t.Fatalf("相对目录不得落盘：%v", err)
	}
}

func TestPublishPanelSuccessLeavesNoTemp(t *testing.T) {
	dir := t.TempDir()
	manifest, err := BuildPanelManifest([]ManifestRow{
		textRow(1, 1, "甲"),
		{ID: 9, PanelOrder: 9, Kind: "image", ImagePath: `C:\pics\i.png`},
	}, fixedNow())
	if err != nil {
		t.Fatal(err)
	}
	if err := PublishPanel(dir, manifest); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != PanelFileName {
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		t.Fatalf("目录应只有清单：%v", names)
	}
}
