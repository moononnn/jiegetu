// Package clipboard 是截个图便签墙/剪贴板历史的纯规则模型。
//
// 本刀只迁移：格式白名单与归一、原样文本（UTF-8 与旧 UTF-16LE）、去重指纹、
// 文本/链接分类，以及面板条目对文字/URL/纯图/单图片文件的判定。
// HTML/RTF 摘要、CF_HTML 读写、分页/配额/清理排序等仍未迁移，这里不提供桩接口。
package clipboard

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

const (
	DedupeVersion     = "v1"
	MaxRawTotal       = 256 * 1024 * 1024
	MaxFileItems      = 1024
	MaxFileChars      = 262144
	MaxThumbFileItems = 8
	PanelMax          = 9
	PanelTextMax      = 500
	PanelVersion      = 1
)

var formatOrder = []string{"text", "html", "rtf", "png", "dib", "files"}

var formats = map[string]Format{
	"text":  {Name: "CF_UNICODETEXT", Kind: "text", Limit: 16 * 1024 * 1024},
	"html":  {Name: "CF_HTML", Kind: "text", Limit: 16 * 1024 * 1024},
	"rtf":   {Name: "RTF", Kind: "text", Limit: 16 * 1024 * 1024},
	"png":   {Name: "PNG", Kind: "image", Limit: 148 * 1024 * 1024},
	"dib":   {Name: "DIB", Kind: "image", Limit: 148 * 1024 * 1024},
	"files": {Name: "CF_HDROP", Kind: "files", Limit: 262144},
}

var imageFileExts = []string{".png", ".jpg", ".jpeg", ".gif", ".bmp", ".webp", ".ico"}

// Format 是一种受支持格式的白名单信息。
type Format struct {
	Name  string
	Kind  string
	Limit int64
}

// FormatOf 返回格式白名单项；未知键报错，绝不伪造支持。
func FormatOf(key string) (Format, error) {
	format, ok := formats[key]
	if !ok {
		return Format{}, errors.New("不支持的剪贴板格式")
	}
	return format, nil
}

// Entry 是合成输入项：Bytes 与 Paths 至少给一种；两者都给时按旧实现优先 Bytes。
type Entry struct {
	Key   string
	Bytes []byte
	Paths []string
}

// Normalized 是归一后的条目，顺序由 formatOrder 固定。
type Normalized struct {
	Key   string
	Size  int
	Bytes []byte
	Paths []string
}

// NormalizeEntries 校验并稳定排序原始负载：白名单、真实字节/路径、非空、
// 单格式与总量上限。调用方不能靠输入顺序决定存储顺序。
func NormalizeEntries(entries []Entry) ([]Normalized, error) {
	if len(entries) == 0 {
		return nil, errors.New("剪贴板内容为空")
	}
	if len(entries) > len(formatOrder) {
		return nil, errors.New("格式数量超过上限")
	}
	seen := make(map[string]struct{}, len(entries))
	total := 0
	list := make([]Normalized, 0, len(entries))
	for _, entry := range entries {
		format, err := FormatOf(entry.Key)
		if err != nil {
			return nil, err
		}
		if _, dup := seen[entry.Key]; dup {
			return nil, fmt.Errorf("剪贴板格式重复：%s", entry.Key)
		}
		seen[entry.Key] = struct{}{}
		switch {
		case entry.Bytes != nil:
			size := len(entry.Bytes)
			if size < 1 {
				return nil, fmt.Errorf("%s 内容为空", format.Name)
			}
			if int64(size) > format.Limit {
				return nil, fmt.Errorf("%s 超出 %d 字节上限", format.Name, format.Limit)
			}
			total += size
			list = append(list, Normalized{Key: entry.Key, Size: size, Bytes: entry.Bytes})
		case entry.Paths != nil:
			paths := entry.Paths
			if len(paths) == 0 {
				return nil, errors.New("文件列表为空")
			}
			if len(paths) > MaxFileItems {
				return nil, fmt.Errorf("文件列表超过 %d 项上限", MaxFileItems)
			}
			chars := 0
			for _, item := range paths {
				if item == "" || strings.ContainsRune(item, 0) {
					return nil, errors.New("文件路径无效")
				}
				chars += utf8.RuneCountInString(item) + 1
			}
			if chars > MaxFileChars {
				return nil, errors.New("文件路径总长度超出上限")
			}
			total += chars
			list = append(list, Normalized{Key: "files", Size: chars, Paths: append([]string(nil), paths...)})
		default:
			return nil, fmt.Errorf("%s 缺少内容", format.Name)
		}
	}
	if total > MaxRawTotal {
		return nil, errors.New("这条内容总大小超出上限")
	}
	order := func(key string) int {
		for i, name := range formatOrder {
			if name == key {
				return i
			}
		}
		return len(formatOrder)
	}
	sort.SliceStable(list, func(i, j int) bool { return order(list[i].Key) < order(list[j].Key) })
	return list, nil
}

// DedupeKey 用格式名 + 实际字节指纹生成带版本的去重键；路径不做大小写/分隔符归一。
func DedupeKey(normalized []Normalized) string {
	parts := make([]string, 0, len(normalized)+1)
	parts = append(parts, DedupeVersion)
	for _, item := range normalized {
		if item.Paths != nil {
			parts = append(parts, "files:"+strings.Join(item.Paths, "\x00"))
			continue
		}
		sum := sha256.Sum256(item.Bytes)
		parts = append(parts, fmt.Sprintf("%s:%d:%s", item.Key, item.Size, hex.EncodeToString(sum[:])))
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "|")))
	return hex.EncodeToString(sum[:])
}

// TextOf 取指定格式的可展示文本：文件列表用 CRLF 连接；text 键按旧 UTF-16LE
// 契约解码，其他格式按 UTF-8 容错解码。找不到返回 false。
func TextOf(normalized []Normalized, key string) (string, bool) {
	for _, item := range normalized {
		if item.Key != key {
			continue
		}
		if item.Paths != nil {
			return strings.Join(item.Paths, "\r\n"), true
		}
		if item.Key == "text" {
			return DecodeTextBytes(item.Bytes), true
		}
		return decodeUTF8Lossy(item.Bytes), true
	}
	return "", false
}

// DecodeTextBytes 解 CF_UNICODETEXT：去掉尾部成对的 0x00 0x00，内容不 trim、不替换。
func DecodeTextBytes(data []byte) string {
	end := len(data)
	for end >= 2 && data[end-1] == 0 && data[end-2] == 0 {
		end -= 2
	}
	units := make([]uint16, 0, end/2)
	for i := 0; i+1 < end; i += 2 {
		units = append(units, uint16(data[i])|uint16(data[i+1])<<8)
	}
	return string(utf16.Decode(units))
}

// EncodeTextBytes 生成本工具自己的 text 负载：UTF-16LE + 终止符。
func EncodeTextBytes(text string) []byte {
	units := utf16.Encode([]rune(text))
	out := make([]byte, 0, len(units)*2+2)
	for _, unit := range units {
		out = append(out, byte(unit), byte(unit>>8))
	}
	return append(out, 0, 0)
}

func decodeUTF8Lossy(data []byte) string {
	var builder strings.Builder
	builder.Grow(len(data))
	for i := 0; i < len(data); {
		c := data[i]
		if c < 0x80 {
			builder.WriteByte(c)
			i++
			continue
		}
		need := 0
		cp := rune(0)
		lo, hi := byte(0x80), byte(0xbf)
		switch {
		case c >= 0xc2 && c <= 0xdf:
			need, cp = 1, rune(c&0x1f)
		case c == 0xe0:
			need, cp, lo = 2, rune(c&0x0f), 0xa0
		case c >= 0xe1 && c <= 0xec:
			need, cp = 2, rune(c&0x0f)
		case c == 0xed:
			need, cp, hi = 2, rune(c&0x0f), 0x9f
		case c >= 0xee && c <= 0xef:
			need, cp = 2, rune(c&0x0f)
		case c == 0xf0:
			need, cp, lo = 3, rune(c&0x07), 0x90
		case c >= 0xf1 && c <= 0xf3:
			need, cp = 3, rune(c&0x07)
		case c == 0xf4:
			need, cp, hi = 3, rune(c&0x07), 0x8f
		default:
			builder.WriteRune(utf8.RuneError)
			i++
			continue
		}
		consumed := 1
		valid := true
		for k := 0; k < need; k++ {
			j := i + 1 + k
			if j >= len(data) {
				valid = false
				consumed = len(data) - i
				break
			}
			cc := data[j]
			cl, ch := byte(0x80), byte(0xbf)
			if k == 0 {
				cl, ch = lo, hi
			}
			if cc < cl || cc > ch {
				valid = false
				consumed = 1 + k
				break
			}
			cp = cp<<6 | rune(cc&0x3f)
			consumed++
		}
		if valid {
			builder.WriteRune(cp)
		} else {
			builder.WriteRune(utf8.RuneError)
		}
		i += consumed
	}
	return builder.String()
}

// IsSingleLink 只认单个 http(s)/ftp 绝对地址且不含空白；不解析 host、不发请求。
func IsSingleLink(text string) bool {
	value := strings.TrimFunc(text, isLegacyWhitespace)
	if value == "" || utf16Length(value) > 4000 || strings.IndexFunc(value, isLegacyWhitespace) >= 0 {
		return false
	}
	lower := strings.ToLower(value)
	okPrefix := false
	for _, prefix := range []string{"http://", "https://", "ftp://"} {
		if strings.HasPrefix(lower, prefix) {
			rest := value[len(prefix):]
			okPrefix = rest != "" && rest[0] != '/'
			break
		}
	}
	if !okPrefix {
		return false
	}
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// Class 是分类结果；主类型 files > image > link > text，混合内容靠标志位说明。
type Class struct {
	Kind     string
	HasImage bool
	HasFiles bool
	HasText  bool
	Link     bool
}

// Classify 按旧优先级分类；link 只在纯文本且整体是一个 URL 时为真。
func Classify(normalized []Normalized) Class {
	hasImage, hasFiles, hasText := false, false, false
	for _, item := range normalized {
		switch item.Key {
		case "png", "dib":
			hasImage = true
		case "files":
			hasFiles = true
		case "text", "html", "rtf":
			hasText = true
		}
	}
	link := !hasImage && !hasFiles && hasText
	if link {
		text, _ := TextOf(normalized, "text")
		link = IsSingleLink(text)
	}
	kind := "text"
	switch {
	case hasFiles:
		kind = "files"
	case hasImage:
		kind = "image"
	case link:
		kind = "link"
	}
	return Class{Kind: kind, HasImage: hasImage, HasFiles: hasFiles, HasText: hasText, Link: link}
}

// PanelRow 是面板导出用到的历史行形状（只读判定，不落库）。
type PanelRow struct {
	Kind  string
	Files []string
	Text  string
}

// PanelKindOf 判断这条能否进面板：纯图直接给图；文件条目只有全是图片才给图；
// 文字/链接要求安全非空且不超长。返回 false 表示这条进不了面板。
func PanelKindOf(row PanelRow) (string, bool) {
	switch row.Kind {
	case "image":
		return "image", true
	case "files":
		paths := row.Files
		if len(paths) > 0 && len(ImageFilesOf(paths)) > 0 {
			return "image", true
		}
		return "", false
	case "text", "link":
		text := PanelTextOf(row)
		if strings.TrimSpace(text) == "" || utf8.RuneCountInString(text) > PanelTextMax {
			return "", false
		}
		return "text", true
	default:
		return "", false
	}
}

// PanelTextOf 给出面板那一格的原文：不截断、不摘要，换行统一成 \n。
func PanelTextOf(row PanelRow) string {
	return strings.ReplaceAll(strings.ReplaceAll(row.Text, "\r\n", "\n"), "\r", "\n")
}

func IsImageFilePath(value string) bool {
	if value == "" {
		return false
	}
	dot := strings.LastIndexByte(value, '.')
	if dot <= 0 || dot == len(value)-1 {
		return false
	}
	ext := strings.ToLower(value[dot:])
	for _, candidate := range imageFileExts {
		if ext == candidate {
			return true
		}
	}
	return false
}

// GifFileOf 只在整条恰是一个 GIF 文件时返回该路径（GIF 需保动画）。
func GifFileOf(paths []string) (string, bool) {
	if len(paths) != 1 {
		return "", false
	}
	file := paths[0]
	if !IsImageFilePath(file) || !strings.EqualFold(file[len(file)-4:], ".gif") {
		return "", false
	}
	return file, true
}

// ImageFilesOf 只在非空、张数不超上限且全是图片时返回这批路径。
func ImageFilesOf(paths []string) []string {
	if len(paths) == 0 || len(paths) > MaxThumbFileItems {
		return nil
	}
	for _, item := range paths {
		if !IsImageFilePath(item) {
			return nil
		}
	}
	return append([]string(nil), paths...)
}

func isLegacyWhitespace(r rune) bool { return r == '\ufeff' || unicode.IsSpace(r) }

// JavaScript String.length counts UTF-16 units, supplementary characters as two.
func utf16Length(value string) int {
	n := 0
	for _, r := range value {
		n++
		if r > 0xffff {
			n++
		}
	}
	return n
}
