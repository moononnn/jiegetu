package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
)

// 离线文字识别：固定 helper、PNG 走 stdin、结果走一行 JSON。主进程不落盘、
// 不联网、不记录识别文本；限制与失败文案对齐旧版 ocr.cjs。

const (
	ocrMaxPNGBytes  = 8 * 1024 * 1024
	ocrMaxEdge      = 2048
	ocrMaxPixels    = 4000000
	ocrMaxTextRunes = 2000
	ocrMaxStdout    = 64 * 1024
	ocrMaxStderr    = 2048
	ocrTimeout      = 6 * time.Second
)

var pngSignature = []byte{137, 80, 78, 71, 13, 10, 26, 10}

// helper 的固定失败码到中文文案。
var ocrFailures = map[string]string{
	"too-large":     "识别图片尺寸超出上限",
	"empty-image":   "识别图片为空",
	"bad-image":     "识别图片格式无效",
	"no-language":   "本机未安装文字识别语言包",
	"text-too-long": "识别文字过长，请缩小选区",
	"timeout":       "文字识别超时",
	"canceled":      "文字识别已取消",
	"bad-arguments": "离线文字识别不可用",
}

const ocrSafeFailure = "文字识别失败，请稍后再试"

type ocrResult struct {
	Text     string `json:"text"`
	Language string `json:"language,omitempty"`
}

// ocrHelperPath 找识别组件：exe 同级、仓库 native/。
func (s *webShell) ocrHelperPath() (string, error) {
	var candidates []string
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		candidates = append(candidates, filepath.Join(dir, "ocr-helper.exe"), filepath.Join(dir, "native", "ocr-helper.exe"))
	}
	candidates = append(candidates, filepath.Join(s.root, "native", "ocr-helper.exe"))
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, nil
		}
	}
	return "", errors.New("离线文字识别组件缺失，暂不能识别")
}

// pngSizeOf 校验 PNG 头并读出真实尺寸；签到之外的字节不信。
func pngSizeOf(bytes []byte) (int, int, error) {
	if len(bytes) < 33 {
		return 0, 0, errors.New("识别图片格式无效")
	}
	if !slices.Equal(bytes[:8], pngSignature) {
		return 0, 0, errors.New("识别图片格式无效")
	}
	if int(uint32(bytes[8])<<24|uint32(bytes[9])<<16|uint32(bytes[10])<<8|uint32(bytes[11])) != 13 {
		return 0, 0, errors.New("识别图片格式无效")
	}
	if string(bytes[12:16]) != "IHDR" {
		return 0, 0, errors.New("识别图片格式无效")
	}
	width := int(uint32(bytes[16])<<24 | uint32(bytes[17])<<16 | uint32(bytes[18])<<8 | uint32(bytes[19]))
	height := int(uint32(bytes[20])<<24 | uint32(bytes[21])<<16 | uint32(bytes[22])<<8 | uint32(bytes[23]))
	if width < 1 || height < 1 {
		return 0, 0, errors.New("识别图片格式无效")
	}
	if width > ocrMaxEdge || height > ocrMaxEdge || width*height > ocrMaxPixels {
		return 0, 0, errors.New("识别图片尺寸超出上限")
	}
	return width, height, nil
}

// runOCRHelper 生产实现：把 PNG 喂给 helper，收一行 JSON。
var runOCRHelper = func(executable string, pngBytes []byte) ([]byte, error) {
	cmd := hideHelper(exec.Command(executable))
	cmd.Stdin = bytes.NewReader(pngBytes)
	stdout := &boundedBuffer{limit: ocrMaxStdout}
	stderr := &boundedBuffer{limit: ocrMaxStderr}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		return nil, errors.New("离线文字识别无法启动")
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			return nil, errors.New(ocrSafeFailure)
		}
		return stdout.Bytes(), nil
	case <-time.After(ocrTimeout):
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		<-done
		return nil, errors.New("文字识别超时")
	}
}

// boundedBuffer 只保留上限内的字节，超出部分丢弃。
type boundedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	if room := b.limit - b.buf.Len(); room > 0 {
		if len(p) > room {
			b.buf.Write(p[:room])
		} else {
			b.buf.Write(p)
		}
	}
	return len(p), nil
}

func (b *boundedBuffer) Bytes() []byte { return b.buf.Bytes() }

// recognize 执行一次识别：校验字节与尺寸，跑 helper，解析结果。
func (s *webShell) recognize(pngBytes []byte, declaredWidth, declaredHeight int) (ocrResult, error) {
	if len(pngBytes) == 0 {
		return ocrResult{}, errors.New("识别图片为空")
	}
	if len(pngBytes) > ocrMaxPNGBytes {
		return ocrResult{}, errors.New("识别图片超出 8 MiB 上限")
	}
	width, height, err := pngSizeOf(pngBytes)
	if err != nil {
		return ocrResult{}, err
	}
	if declaredWidth != width || declaredHeight != height {
		return ocrResult{}, errors.New("识别图片尺寸声明不符")
	}
	// IHDR 之外再用标准解码器核一次，解码尺寸不一致直接拒绝。
	decoded, err := png.Decode(bytes.NewReader(pngBytes))
	if err != nil {
		return ocrResult{}, errors.New("识别图片无法解码")
	}
	if bounds := decoded.Bounds(); bounds.Dx() != width || bounds.Dy() != height {
		return ocrResult{}, errors.New("识别图片内容尺寸不符")
	}
	executable, err := s.ocrHelperPath()
	if err != nil {
		return ocrResult{}, err
	}
	raw, err := runOCRHelper(executable, pngBytes)
	if err != nil {
		return ocrResult{}, err
	}
	return parseOCRReply(raw, width, height)
}

// parseOCRReply 解析 helper 的一行 JSON，失败码翻成固定中文。
func parseOCRReply(raw []byte, width, height int) (ocrResult, error) {
	var reply struct {
		OK       bool   `json:"ok"`
		Reason   string `json:"reason"`
		Text     string `json:"text"`
		Width    int    `json:"width"`
		Height   int    `json:"height"`
		Language string `json:"language"`
	}
	text := strings.TrimSpace(string(raw))
	if text == "" {
		return ocrResult{}, errors.New("识别结果格式异常")
	}
	if err := json.Unmarshal([]byte(text), &reply); err != nil {
		return ocrResult{}, errors.New("识别结果格式异常")
	}
	if !reply.OK {
		if message, ok := ocrFailures[reply.Reason]; ok {
			return ocrResult{}, errors.New(message)
		}
		return ocrResult{}, errors.New(ocrSafeFailure)
	}
	if reply.Width != width || reply.Height != height {
		return ocrResult{}, errors.New("识别结果格式异常")
	}
	if utf8.RuneCountInString(reply.Text) > ocrMaxTextRunes {
		return ocrResult{}, errors.New("识别文字过长，请缩小选区")
	}
	return ocrResult{Text: reply.Text, Language: reply.Language}, nil
}

// copyTextToClipboard 把识别出的文字写进剪贴板。
func copyTextToClipboard(text string) error {
	if strings.TrimSpace(text) == "" {
		return errors.New("没有可复制的文字")
	}
	if utf8.RuneCountInString(text) > ocrMaxTextRunes {
		return errors.New("文字过长，没有复制")
	}
	data := transfer.TextData(text)
	return mygo.Clipboard.Write(data)
}
