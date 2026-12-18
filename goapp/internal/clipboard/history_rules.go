package clipboard

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const (
	// PageSize 是历史列表固定每页条数。
	PageSize = 50
	// MaxPreviewChars 是列表预览的安全截断上限。
	MaxPreviewChars = 2000
)

const maxSafeInteger = int64(9007199254740991)

func isSafeInteger(value int64) bool {
	return value >= 0 && value <= maxSafeInteger
}

func isSafeSigned(value int64) bool {
	return value >= -maxSafeInteger && value <= maxSafeInteger
}

// NormalizeQuery 规范化 SQLite LIKE 查询：去首尾空白、限长、转义通配符；
// 非字符串或空查询返回 false。
func NormalizeQuery(value any) (string, bool) {
	text, ok := value.(string)
	if !ok {
		return "", false
	}
	text = strings.TrimFunc(text, isLegacyWhitespace)
	if text == "" {
		return "", false
	}
	text = clipRunes(text, 200)
	replacer := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return replacer.Replace(text), true
}

func clipRunes(text string, max int) string {
	remaining := max
	for i := range text {
		if remaining == 0 {
			return text[:i]
		}
		remaining--
	}
	return text
}

// PageWindowResult 与旧 pageWindow 的返回字段一致。
type PageWindowResult struct {
	Page     int   `json:"page"`
	PageSize int   `json:"pageSize"`
	Pages    int   `json:"pages"`
	Offset   int   `json:"offset"`
	Total    int64 `json:"total"`
}

// PageWindow 固定每页条数，越界夹回最后一页；总数无效或非安全整数报错。
func PageWindow(total int64, requested any) (PageWindowResult, error) {
	if !isSafeInteger(total) {
		return PageWindowResult{}, fmt.Errorf("总数无效")
	}
	pages := int((total + PageSize - 1) / PageSize)
	if pages < 1 {
		pages = 1
	}
	page := 1
	switch value := requested.(type) {
	case nil:
	case int:
		if candidate := int64(value); candidate >= 1 && isSafeInteger(candidate) {
			page = min(int(candidate), pages)
		}
	case int64:
		if value >= 1 && isSafeInteger(value) {
			page = min(int(value), pages)
		}
	case int32:
		if value >= 1 {
			page = min(int(value), pages)
		}
	case uint:
		if value >= 1 && uint64(value) <= uint64(maxSafeInteger) {
			page = min(int(value), pages)
		}
	case uint64:
		if value >= 1 && value <= uint64(maxSafeInteger) {
			page = min(int(value), pages)
		}
	case float64:
		if value >= 1 && value == math.Trunc(value) && value <= float64(maxSafeInteger) {
			page = min(int(value), pages)
		}
	case float32:
		asFloat := float64(value)
		if asFloat >= 1 && asFloat == math.Trunc(asFloat) && asFloat <= float64(maxSafeInteger) {
			page = min(int(asFloat), pages)
		}
	case json.Number:
		parsed, err := value.Float64()
		if err == nil && parsed >= 1 && parsed == math.Trunc(parsed) && parsed <= float64(maxSafeInteger) {
			page = min(int(parsed), pages)
		}
	}
	return PageWindowResult{Page: page, PageSize: PageSize, Pages: pages,
		Offset: (page - 1) * PageSize, Total: total}, nil
}

// QuotaQuery 只统计唯一 blob 的真实字节与条数，两项独立。
type QuotaQuery struct {
	Bytes           int64
	Count           int64
	MaxStorageBytes int64
	MaxHistoryItems int64
}

type QuotaStatus struct {
	Full      bool
	OverBytes int64
	OverItems int64
	FreeBytes int64
	FreeItems int64
}

// QuotaState 同时看字节与条数，返回是否已满、超了多少、还剩多少。
func QuotaState(query QuotaQuery) (QuotaStatus, error) {
	for _, value := range []int64{query.Bytes, query.Count, query.MaxStorageBytes, query.MaxHistoryItems} {
		if !isSafeInteger(value) {
			return QuotaStatus{}, fmt.Errorf("配额参数无效")
		}
	}
	overBytes := max64(0, query.Bytes-query.MaxStorageBytes)
	overItems := max64(0, query.Count-query.MaxHistoryItems)
	return QuotaStatus{
		Full:      overBytes > 0 || overItems > 0,
		OverBytes: overBytes,
		OverItems: overItems,
		FreeBytes: max64(0, query.MaxStorageBytes-query.Bytes),
		FreeItems: max64(0, query.MaxHistoryItems-query.Count),
	}, nil
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

// CleanupCandidate 是待清理候选的最小形状；Protected 永远不进建议。
type CleanupCandidate struct {
	ID         int64
	LastUsedAt int64
	Protected  bool
}

// CleanupOrder 返回清理建议排序：未受保护、最久未用在前，同时间按 id。
// 只给建议，不删除任何数据。
func CleanupOrder(candidates []CleanupCandidate) ([]CleanupCandidate, error) {
	selected := make([]CleanupCandidate, 0, len(candidates))
	for _, item := range candidates {
		if item.Protected || !isSafeSigned(item.ID) {
			continue
		}
		selected = append(selected, item)
	}
	sort.SliceStable(selected, func(i, j int) bool {
		if selected[i].LastUsedAt != selected[j].LastUsedAt {
			return selected[i].LastUsedAt < selected[j].LastUsedAt
		}
		return selected[i].ID < selected[j].ID
	})
	return selected, nil
}

// —— 文档预览：纯字节/字符串操作，不解析远程内容、不执行脚本 ——

var (
	reHTMLComment   = regexp.MustCompile(`(?s)<!--.*?-->`)
	reHTMLVoid      = regexp.MustCompile(`(?is)<(?:script|style|meta|link)\b[^>]*>`)
	reHTMLBlockTag  = regexp.MustCompile(`(?is)</?(?:p|div|br|tr|li|h[1-6])\b[^>]*>`)
	reHTMLAnyTag    = regexp.MustCompile(`(?s)<[^>]*>`)
	reHTMLSpaces    = regexp.MustCompile("[ \t\u00a0]+")
	reHTMLNL        = regexp.MustCompile("\r\n?")
	reHTMLAroundNL  = regexp.MustCompile(" *\n *")
	reHTMLManyNL    = regexp.MustCompile("\n{3,}")
	reRTFHex        = regexp.MustCompile(`\\'([0-9a-fA-F]{2})`)
	reRTFUnicode    = regexp.MustCompile(`\\u(-?[0-9]+)\??`)
	reRTFIgnorable  = regexp.MustCompile(`(?s)\{\\\*.*?\}`)
	reRTFPar        = regexp.MustCompile(`\\par[d]?\b`)
	reRTFCtrlWord   = regexp.MustCompile(`(?i)\\[a-z]+-?[0-9]* ?`)
	reRTFBraces     = regexp.MustCompile(`[{}]`)
	reRTFSpaces     = regexp.MustCompile("[ \t]+")
	reEntityPattern = regexp.MustCompile(`&(?:#([0-9]{1,7})|#[xX]([0-9a-fA-F]{1,6})|([A-Za-z]+));`)
)

var namedEntities = map[string]string{
	"amp": "&", "lt": "<", "gt": ">", "quot": "\"", "apos": "'",
	"nbsp": "\u00a0", "ndash": "\u2013", "mdash": "\u2014",
}

// HTMLToText 把 HTML 抽成安全纯文本预览：脚本/样式/危险块消失，实体解码，
// 标签换成空白，绝不保留远程资源地址，也不把结果交给 innerHTML。
func HTMLToText(html string) string {
	text := reHTMLComment.ReplaceAllString(html, " ")
	text = removeHTMLDangerBlocks(text)
	text = reHTMLVoid.ReplaceAllString(text, " ")
	text = reHTMLBlockTag.ReplaceAllString(text, "\n")
	text = reHTMLAnyTag.ReplaceAllString(text, " ")
	text = decodeHTMLEntities(text)
	return normalizePreviewText(text, true)
}

var htmlDangerTags = []string{"script", "style", "template", "iframe", "object", "embed"}

func removeHTMLDangerBlocks(text string) string {
	lower := asciiToLower(text)
	for {
		found := false
		for _, tag := range htmlDangerTags {
			searchFrom := 0
			for {
				index := strings.Index(lower[searchFrom:], "<"+tag)
				if index < 0 {
					break
				}
				start := searchFrom + index
				after := start + len(tag) + 1
				if !hasWordBoundary(lower, after) {
					searchFrom = start + 1
					continue
				}
				closeIndex := indexClosingTag(lower, start+1, tag)
				if closeIndex < 0 {
					searchFrom = start + 1
					continue
				}
				end := closeIndex + len(tag) + 3 // </tag>
				text = text[:start] + " " + text[end:]
				lower = asciiToLower(text)
				found = true
				break
			}
			if found {
				break
			}
		}
		if !found {
			return text
		}
	}
}

func asciiToLower(value string) string {
	bytes := []byte(value)
	for index, char := range bytes {
		if char >= 'A' && char <= 'Z' {
			bytes[index] = char + ('a' - 'A')
		}
	}
	return string(bytes)
}

func hasWordBoundary(lower string, index int) bool {
	if index >= len(lower) {
		return true
	}
	r := lower[index]
	return !(r == '_' || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'))
}

func indexClosingTag(lower string, from int, tag string) int {
	found := strings.Index(lower[from:], "</"+tag+">")
	if found < 0 {
		return -1
	}
	return from + found
}

func decodeHTMLEntities(text string) string {
	matches := reEntityPattern.FindAllStringSubmatchIndex(text, -1)
	if len(matches) == 0 {
		return text
	}
	var builder strings.Builder
	last := 0
	for _, match := range matches {
		builder.WriteString(text[last:match[0]])
		full := text[match[0]:match[1]]
		switch {
		case match[2] >= 0:
			code, _ := strconv.Atoi(text[match[2]:match[3]])
			if code >= 1 && code <= 0x10ffff && !(code >= 0xd800 && code <= 0xdfff) {
				builder.WriteRune(rune(code))
			} else {
				builder.WriteString(full)
			}
		case match[4] >= 0:
			code, err := strconv.ParseInt(text[match[4]:match[5]], 16, 64)
			if err == nil && code >= 1 && code <= 0x10ffff && !(code >= 0xd800 && code <= 0xdfff) {
				builder.WriteRune(rune(code))
			} else {
				builder.WriteString(full)
			}
		default:
			key := strings.ToLower(text[match[6]:match[7]])
			if value, ok := namedEntities[key]; ok {
				builder.WriteString(value)
			} else {
				builder.WriteString(full)
			}
		}
		last = match[1]
	}
	builder.WriteString(text[last:])
	return builder.String()
}

func normalizePreviewText(text string, nbsp bool) string {
	text = reHTMLNL.ReplaceAllString(text, "\n")
	if nbsp {
		text = reHTMLSpaces.ReplaceAllString(text, " ")
	} else {
		text = reRTFSpaces.ReplaceAllString(text, " ")
	}
	text = reHTMLAroundNL.ReplaceAllString(text, "\n")
	text = reHTMLManyNL.ReplaceAllString(text, "\n\n")
	return clipRunes(strings.TrimFunc(text, isLegacyWhitespace), MaxPreviewChars)
}

// RTFToText 去掉控制字与分组，只留可见文字；不做完整 RTF 渲染。
func RTFToText(rtf string) string {
	text := reRTFHex.ReplaceAllStringFunc(rtf, func(match string) string {
		code, _ := strconv.ParseInt(match[len(match)-2:], 16, 64)
		if code >= 0x20 {
			return string(rune(code))
		}
		return " "
	})
	text = reRTFUnicode.ReplaceAllStringFunc(text, func(match string) string {
		digits := match[2:]
		if strings.HasSuffix(digits, "?") {
			digits = digits[:len(digits)-1]
		}
		code, err := strconv.ParseInt(digits, 10, 64)
		if err != nil || code < 0 || code > 0xffff {
			return ""
		}
		return string(rune(code))
	})
	text = reRTFIgnorable.ReplaceAllString(text, " ")
	text = reRTFPar.ReplaceAllString(text, "\n")
	text = reRTFCtrlWord.ReplaceAllString(text, " ")
	text = reRTFBraces.ReplaceAllString(text, " ")
	return normalizePreviewText(text, false)
}

// CfHtmlHeader 是 CF_HTML 的版本化头部；未写的偏移为 nil。
type CfHtmlHeader struct {
	Version       string
	StartHTML     *int64
	EndHTML       *int64
	StartFragment *int64
	EndFragment   *int64
}

var reCfHtmlHead = regexp.MustCompile(`^Version:([^\r\n]+)\r\n(?:StartHTML:([^\r\n]+)\r\n)?(?:EndHTML:([^\r\n]+)\r\n)?(?:StartFragment:([^\r\n]+)\r\n)?(?:EndFragment:([^\r\n]+)\r\n)?`)

// ReadCfHtmlHeader 读 CF_HTML 版本头并校验数字偏移；坏头明确报错。
func ReadCfHtmlHeader(data []byte) (CfHtmlHeader, error) {
	text := decodeUTF8Lossy(data)
	match := reCfHtmlHead.FindStringSubmatch(text)
	if match == nil {
		return CfHtmlHeader{}, fmt.Errorf("CF_HTML 缺少版本头")
	}
	header := CfHtmlHeader{Version: strings.TrimSpace(match[1])}
	for index, raw := range match[2:6] {
		if raw == "" {
			continue
		}
		value, ok := parseJSNonNegativeInteger(raw)
		if !ok {
			return CfHtmlHeader{}, fmt.Errorf("CF_HTML 偏移无效")
		}
		assigned := value
		switch index {
		case 0:
			header.StartHTML = &assigned
		case 1:
			header.EndHTML = &assigned
		case 2:
			header.StartFragment = &assigned
		case 3:
			header.EndFragment = &assigned
		}
	}
	return header, nil
}

// BuildCfHtml 生成带正确 UTF-8 字节偏移头的 CF_HTML，并自校验片段边界。
func BuildCfHtml(fragment, sourceURL string) ([]byte, error) {
	if utf16Length(fragment) > 16*1024*1024 {
		return nil, fmt.Errorf("CF_HTML 片段过大")
	}
	source := ""
	if regexp.MustCompile(`(?i)^(?:https?|file)://`).MatchString(sourceURL) {
		source = sourceURL
	}
	pad10 := func(value int) string {
		return fmt.Sprintf("%010d", value)
	}
	head := func(start, end, fragStart, fragEnd int) string {
		return "Version:0.9\r\nStartHTML:" + pad10(start) +
			"\r\nEndHTML:" + pad10(end) +
			"\r\nStartFragment:" + pad10(fragStart) +
			"\r\nEndFragment:" + pad10(fragEnd) + "\r\n"
	}
	sourceLine := `<meta http-equiv="Content-Type" content="text/html; charset=utf-8">`
	if source != "" {
		sourceLine += `<base href="` + escapeHTMLAttribute(source) + `">`
	}
	bodyPrefix := "<html><head>" + sourceLine + "</head><body>\r\n<!--StartFragment-->"
	bodySuffix := "<!--EndFragment-->\r\n</body></html>"

	draft := ""
	for round := 0; round < 3; round++ {
		headText := head(0, 0, 0, 0)
		startHTML := len(headText)
		startFragment := startHTML + len(bodyPrefix)
		endFragment := startFragment + len(fragment)
		endHTML := startHTML + len(bodyPrefix) + len(fragment) + len(bodySuffix)
		draft = head(startHTML, endHTML, startFragment, endFragment) + bodyPrefix + fragment + bodySuffix
	}
	result := []byte(draft)
	header, err := ReadCfHtmlHeader(result)
	if err != nil {
		return nil, err
	}
	fragmentBytes := []byte(fragment)
	if header.EndHTML == nil || header.StartFragment == nil || header.EndFragment == nil || header.StartHTML == nil {
		return nil, fmt.Errorf("CF_HTML 偏移自校验失败")
	}
	decoded := result[:*header.EndHTML]
	slice := result[*header.StartFragment:*header.EndFragment]
	if !bytes.Equal(slice, fragmentBytes) || int(*header.EndFragment) > len(decoded) {
		return nil, fmt.Errorf("CF_HTML 偏移自校验失败")
	}
	return result, nil
}

func escapeHTMLAttribute(value string) string {
	value = strings.ReplaceAll(value, "&", "&amp;")
	value = strings.ReplaceAll(value, `"`, "&quot;")
	value = strings.ReplaceAll(value, "<", "&lt;")
	value = strings.ReplaceAll(value, ">", "&gt;")
	return value
}

func parseJSNonNegativeInteger(raw string) (int64, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, true
	}
	lower := strings.ToLower(trimmed)
	negative := false
	digits := lower
	if strings.HasPrefix(digits, "+") {
		digits = digits[1:]
	} else if strings.HasPrefix(digits, "-") {
		negative = true
		digits = digits[1:]
	}
	var value float64
	var err error
	switch {
	case strings.HasPrefix(digits, "0x"):
		var parsed uint64
		parsed, err = strconv.ParseUint(digits[2:], 16, 64)
		value = float64(parsed)
	case strings.HasPrefix(digits, "0b"):
		var parsed uint64
		parsed, err = strconv.ParseUint(digits[2:], 2, 64)
		value = float64(parsed)
	case strings.HasPrefix(digits, "0o"):
		var parsed uint64
		parsed, err = strconv.ParseUint(digits[2:], 8, 64)
		value = float64(parsed)
	default:
		value, err = strconv.ParseFloat(digits, 64)
	}
	if err != nil || math.IsInf(value, 0) || math.IsNaN(value) {
		return 0, false
	}
	if negative {
		value = -value
	}
	if value != math.Trunc(value) || value < 0 || value > math.MaxInt64 {
		return 0, false
	}
	return int64(value), true
}
