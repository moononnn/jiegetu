package clipboard

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// PanelFileName 是便签墙实际读取的清单文件名。
const PanelFileName = "quick-panel.json"

// ManifestRow 是调用方已经解析好的便签墙行，不查数据库、不碰文件系统。
// ImagePath 只接受已确认存在的绝对图片路径，留空表示这一格拿不出图。
type ManifestRow struct {
	ID         int64
	PanelOrder int
	Kind       string
	Text       string
	Files      []string
	ImagePath  string
}

// Slot 的字段名与顺序固定，供便签墙 readPanel 直接反序列化。
type Slot struct {
	ID   int64  `json:"id,omitempty"`
	Kind string `json:"kind"`
	Text string `json:"text,omitempty"`
	File string `json:"file,omitempty"`
}

// Manifest 对应旧 exportPanel 写出的 quick-panel.json 文档形状。
type Manifest struct {
	Version   int    `json:"version"`
	UpdatedAt int64  `json:"updatedAt"`
	Slots     []Slot `json:"slots"`
}

// BuildPanelManifest 按旧 exportPanel 的槽序规则生成清单：
// 只排到最后一个被占用的格位，空洞用 kind=empty 占住，不挤紧；
// 无可填充格子时返回 nil。now 为 nil 时取当前 Unix 毫秒。
func BuildPanelManifest(rows []ManifestRow, now func() int64) (*Manifest, error) {
	if len(rows) == 0 {
		return nil, nil
	}
	if len(rows) > PanelMax {
		return nil, fmt.Errorf("便签墙最多 %d 格", PanelMax)
	}
	byOrder := make(map[int]ManifestRow, len(rows))
	maxOrder := 0
	for _, row := range rows {
		if row.PanelOrder < 1 || row.PanelOrder > PanelMax {
			return nil, fmt.Errorf("便签墙格位无效：%d", row.PanelOrder)
		}
		if _, conflict := byOrder[row.PanelOrder]; conflict {
			return nil, fmt.Errorf("便签墙格位冲突：%d", row.PanelOrder)
		}
		byOrder[row.PanelOrder] = row
		if row.PanelOrder > maxOrder {
			maxOrder = row.PanelOrder
		}
	}

	slots := make([]Slot, 0, maxOrder)
	filled := 0
	for order := 1; order <= maxOrder; order++ {
		row, present := byOrder[order]
		if !present {
			slots = append(slots, Slot{Kind: "empty"})
			continue
		}
		modelRow := PanelRow{Kind: row.Kind, Files: row.Files, Text: row.Text}
		kind, _ := PanelKindOf(modelRow)
		switch kind {
		case "image":
			if row.ImagePath == "" {
				slots = append(slots, Slot{Kind: "empty"})
				continue
			}
			if !panelImagePathOK(row.ImagePath) {
				return nil, fmt.Errorf("便签墙图片路径必须是绝对路径：%s", row.ImagePath)
			}
			slots = append(slots, Slot{ID: row.ID, Kind: "image", File: row.ImagePath})
			filled++
		case "text":
			slots = append(slots, Slot{ID: row.ID, Kind: "text", Text: PanelTextOf(modelRow)})
			filled++
		default:
			slots = append(slots, Slot{Kind: "empty"})
		}
	}
	if filled == 0 {
		return nil, nil
	}
	if now == nil {
		now = time.Now().UnixMilli
	}
	manifest := &Manifest{Version: PanelVersion, UpdatedAt: now(), Slots: slots}
	if err := validateManifest(manifest); err != nil {
		return nil, err
	}
	return manifest, nil
}

func panelImagePathOK(path string) bool {
	return filepath.IsAbs(path) && !strings.ContainsRune(path, 0)
}

func validateManifest(m *Manifest) error {
	if m.Version != PanelVersion || m.UpdatedAt < 0 || len(m.Slots) == 0 || len(m.Slots) > PanelMax {
		return fmt.Errorf("便签墙清单头无效")
	}
	filled := false
	for i, s := range m.Slots {
		ok := false
		switch s.Kind {
		case "empty":
			ok = s.ID == 0 && s.File == "" && s.Text == ""
		case "text":
			row := PanelRow{Kind: "text", Text: s.Text}
			kind, _ := PanelKindOf(row)
			ok = s.ID > 0 && s.File == "" && kind == "text" && PanelTextOf(row) == s.Text
		case "image":
			ok = s.ID > 0 && s.Text == "" && panelImagePathOK(s.File)
		}
		if !ok {
			return fmt.Errorf("便签墙第 %d 格无效", i+1)
		}
		if s.Kind != "empty" {
			filled = true
		}
	}
	if !filled {
		return fmt.Errorf("便签墙清单无可用格子")
	}
	return nil
}

// renameFile 是测试注入点；生产固定为 os.Rename。
var renameFile = os.Rename

// PublishPanel 把清单原子写入调用方给出的绝对隔离目录。
// nil manifest 只返回，不建目录、不写文件、不删任何东西。
func PublishPanel(dir string, manifest *Manifest) error {
	if manifest == nil {
		return nil
	}
	if err := validateManifest(manifest); err != nil {
		return err
	}
	if !filepath.IsAbs(dir) {
		return fmt.Errorf("面板目录必须是绝对路径：%s", dir)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("创建面板目录失败：%w", err)
	}
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(manifest); err != nil {
		return fmt.Errorf("编码面板清单失败：%w", err)
	}
	data := buffer.Bytes()

	target := filepath.Join(dir, PanelFileName)
	temp, err := os.CreateTemp(dir, "."+PanelFileName+"-*.tmp")
	if err != nil {
		return fmt.Errorf("创建面板临时文件失败：%w", err)
	}
	tempName := temp.Name()
	committed := false
	defer func() {
		if !committed {
			_ = temp.Close()
			_ = os.Remove(tempName)
		}
	}()

	if _, err := temp.Write(data); err != nil {
		return fmt.Errorf("写入面板临时文件失败：%w", err)
	}
	if err := temp.Sync(); err != nil {
		return fmt.Errorf("同步面板临时文件失败：%w", err)
	}
	if err := temp.Close(); err != nil {
		return fmt.Errorf("关闭面板临时文件失败：%w", err)
	}
	if err := renameFile(tempName, target); err != nil {
		return fmt.Errorf("发布面板清单失败：%w", err)
	}
	committed = true
	return nil
}
