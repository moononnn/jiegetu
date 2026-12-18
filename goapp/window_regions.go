package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// 智能选区基线快照：只调用旧 helper 的 --window-regions，解析几何行。
// 不读取/保存窗口文字或标题，不打印原始错误载荷，不做视觉区域细节查询。
const (
	windowRegionsTimeout       = 800 * time.Millisecond
	windowRegionsStdoutLimit   = 65536
	windowRegionsMaxRows       = 128
	windowRegionsMaxPerRow     = 128
	windowRegionsMaxTotal      = 256
	windowRegionsMinElement    = 8
	windowRegionsMaxSpan       = 4_000_000
	windowRegionsMaxCoord      = 1_000_000
	windowRegionsRectJSONLimit = 512
	// 细节查询复用基准输出的上限与数量上限；只是超时更短、目标最多两个根窗口。
	windowRegionDetailTimeout  = 650 * time.Millisecond
	windowRegionDetailMaxRoots = 2
)

var windowRegionsNativeKeyRE = regexp.MustCompile(`^[0-9a-f]{8}:[0-9a-f]{8}:[0-9a-f]{16}$`)

// queryWindowRegions 用已知旧 helper 取当前进程的所有窗口几何行。
// 800ms 超时；stdout 硬上限 65536，超限即中止，不在内存里拼无限数据。
func queryWindowRegions(ctx context.Context, helper string) ([]windowRegion, error) {
	if ctx == nil {
		return nil, errors.New("窗口区域：上下文为空")
	}
	if helper == "" {
		return nil, errors.New("窗口区域：helper 为空")
	}
	if !filepath.IsAbs(helper) {
		return nil, errors.New("窗口区域：helper 必须是绝对路径")
	}
	ctx, cancel := context.WithTimeout(ctx, windowRegionsTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, helper, "--window-regions", strconv.Itoa(os.Getpid()))
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, errors.New("窗口区域：无法建立输出管道")
	}
	if err := cmd.Start(); err != nil {
		return nil, errors.New("窗口区域：无法启动 helper")
	}
	data, readErr := io.ReadAll(io.LimitReader(stdout, windowRegionsStdoutLimit+1))
	if readErr != nil || len(data) > windowRegionsStdoutLimit {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if ctx.Err() != nil {
			return nil, errors.New("窗口区域：查询超时")
		}
		return nil, errors.New("窗口区域：输出超限或读取失败")
	}
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return nil, errors.New("窗口区域：查询超时")
	}
	if waitErr != nil {
		return nil, errors.New("窗口区域：查询失败")
	}
	return parseWindowRegions(data)
}

// parseWindowRegions 复刻 main/win-capture.cjs 的协议校验：单数组、字段白名单、
// 物理整坐标与范围、Z 序不变、blocked/client nil 语义、nativeKey 校验但不下发、
// regions 上限/去重/包含。
func parseWindowRegions(data []byte) ([]windowRegion, error) {
	if len(data) == 0 || len(data) > windowRegionsStdoutLimit {
		return nil, errors.New("窗口区域：返回长度异常")
	}
	var raw []map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, errors.New("窗口区域：返回无法解析")
	}
	if raw == nil {
		return nil, errors.New("窗口区域：返回格式不符")
	}
	if len(raw) > windowRegionsMaxRows {
		return nil, errors.New("窗口区域：数量异常")
	}
	rows := make([]windowRegion, 0, len(raw))
	nativeKeys := map[string]struct{}{}
	total := 0
	for i, row := range raw {
		blocked := false
		hasNativeKey := false
		detailRoot := false
		switch strings.Join(sortedKeys(row), ",") {
		case "blocked,bounds,client":
			var b bool
			if err := json.Unmarshal(row["blocked"], &b); err != nil || !b {
				return nil, fmt.Errorf("窗口区域：第 %d 行阻挡标记异常", i)
			}
			blocked = true
		case "bounds,client", "bounds,client,regions":
		case "bounds,client,nativeKey", "bounds,client,nativeKey,regions":
			hasNativeKey = true
		case "bounds,client,detailRoot,nativeKey", "bounds,client,detailRoot,nativeKey,regions":
			var marked bool
			if err := json.Unmarshal(row["detailRoot"], &marked); err != nil || !marked {
				return nil, fmt.Errorf("窗口区域：第 %d 行细节根标记异常", i)
			}
			detailRoot = true
			hasNativeKey = true
		default:
			return nil, fmt.Errorf("窗口区域：第 %d 行字段异常", i)
		}

		bounds, err := parseWindowRect(row["bounds"])
		if err != nil {
			return nil, fmt.Errorf("窗口区域：第 %d 行边界异常", i)
		}
		var client image.Rectangle
		if string(bytes.TrimSpace(row["client"])) != "null" {
			client, err = parseWindowRect(row["client"])
			if err != nil {
				return nil, fmt.Errorf("窗口区域：第 %d 行客户区异常", i)
			}
			if !rectInsideRect(client, bounds) {
				return nil, fmt.Errorf("窗口区域：第 %d 行客户区越界", i)
			}
		}
		var nativeKey string
		if hasNativeKey {
			if err := json.Unmarshal(row["nativeKey"], &nativeKey); err != nil || !windowRegionsNativeKeyRE.MatchString(nativeKey) {
				return nil, fmt.Errorf("窗口区域：第 %d 行身份标识异常", i)
			}
			if _, dup := nativeKeys[nativeKey]; dup {
				return nil, fmt.Errorf("窗口区域：第 %d 行身份标识重复", i)
			}
			nativeKeys[nativeKey] = struct{}{}
		}

		out := windowRegion{bounds: bounds, client: client, blocked: blocked, nativeKey: nativeKey, detailRoot: detailRoot}
		if !blocked {
			if rawRegions, ok := row["regions"]; ok {
				var items []json.RawMessage
				if err := json.Unmarshal(rawRegions, &items); err != nil || items == nil || len(items) > windowRegionsMaxPerRow {
					return nil, fmt.Errorf("窗口区域：第 %d 行元素区域数组异常", i)
				}
				container := bounds
				if !client.Empty() {
					container = client
				}
				seen := map[image.Rectangle]struct{}{}
				for _, item := range items {
					r, err := parseWindowRect(item)
					if err != nil {
						return nil, fmt.Errorf("窗口区域：第 %d 行元素区域异常", i)
					}
					if r.Dx() < windowRegionsMinElement || r.Dy() < windowRegionsMinElement {
						return nil, fmt.Errorf("窗口区域：第 %d 行元素区域过小", i)
					}
					if !rectInsideRect(r, container) {
						return nil, fmt.Errorf("窗口区域：第 %d 行元素区域越界", i)
					}
					if _, dup := seen[r]; dup {
						continue
					}
					seen[r] = struct{}{}
					out.elements = append(out.elements, r)
					total++
					if total > windowRegionsMaxTotal {
						return nil, errors.New("窗口区域：元素区域总数超限")
					}
				}
			}
		}
		rows = append(rows, out)
	}
	return rows, nil
}

func parseWindowRect(raw json.RawMessage) (image.Rectangle, error) {
	if len(raw) == 0 || len(raw) > windowRegionsRectJSONLimit {
		return image.Rectangle{}, errors.New("矩形长度异常")
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return image.Rectangle{}, errors.New("矩形无法解析")
	}
	if len(m) != 4 {
		return image.Rectangle{}, errors.New("矩形字段异常")
	}
	var v [4]int
	for i, key := range []string{"x", "y", "width", "height"} {
		field, ok := m[key]
		if !ok {
			return image.Rectangle{}, errors.New("矩形字段异常")
		}
		if bytes.Equal(bytes.TrimSpace(field), []byte("null")) || json.Unmarshal(field, &v[i]) != nil {
			return image.Rectangle{}, errors.New("矩形非整数")
		}
	}
	x, y, w, h := v[0], v[1], v[2], v[3]
	if x < -windowRegionsMaxCoord || x > windowRegionsMaxCoord || y < -windowRegionsMaxCoord || y > windowRegionsMaxCoord ||
		w < 1 || h < 1 || w > windowRegionsMaxSpan || h > windowRegionsMaxSpan {
		return image.Rectangle{}, errors.New("矩形范围异常")
	}
	return image.Rect(x, y, x+w, y+h), nil
}

func sortedKeys(m map[string]json.RawMessage) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func rectInsideRect(r, container image.Rectangle) bool {
	return r.Min.X >= container.Min.X && r.Min.Y >= container.Min.Y &&
		r.Max.X <= container.Max.X && r.Max.Y <= container.Max.Y
}

// sameNullableRect 复刻原版 sameNullableRect：空客户区只与空客户区相等。
func sameNullableRect(a, b image.Rectangle) bool {
	if a.Empty() || b.Empty() {
		return a.Empty() && b.Empty()
	}
	return a == b
}

// nativeKeyPID 取 nativeKey 前 8 位十六进制进程标识；解析失败返回 0。
func nativeKeyPID(key string) int {
	if len(key) < 8 {
		return 0
	}
	v, err := strconv.ParseUint(key[:8], 16, 32)
	if err != nil {
		return 0
	}
	return int(v)
}

// windowRegionDetailTargets 按基准快照的前后顺序挑出最多两个已标记的细节根窗口。
// 与原版一致：未阻挡、detailRoot、有 nativeKey 且有客户区。
func windowRegionDetailTargets(rows []windowRegion) []windowRegion {
	var targets []windowRegion
	for _, row := range rows {
		if row.blocked || !row.detailRoot || row.nativeKey == "" || row.client.Empty() {
			continue
		}
		targets = append(targets, row)
		if len(targets) == windowRegionDetailMaxRoots {
			break
		}
	}
	return targets
}

// queryWindowRegionDetails 只对已标记的根窗口发起一次有界 MSAA 细节查询。
// 参数与 main/win-capture.cjs 的 queryWindowRegionDetails 对齐：
// --window-regions-msaa <pid> <key> <bounds x y w h> <client x y w h> ...
// 任何进程失败（超时、中止、非零退出、输出超限）都不信任 stdout。
func queryWindowRegionDetails(ctx context.Context, helper string, pid int, targets []windowRegion) ([]windowRegion, error) {
	if ctx == nil {
		return nil, errors.New("窗口细节：上下文为空")
	}
	if helper == "" {
		return nil, errors.New("窗口细节：helper 为空")
	}
	if !filepath.IsAbs(helper) {
		return nil, errors.New("窗口细节：helper 必须是绝对路径")
	}
	if pid <= 0 || pid > 0xFFFFFFFF {
		return nil, errors.New("窗口细节：进程标识无效")
	}
	if len(targets) < 1 || len(targets) > windowRegionDetailMaxRoots {
		return nil, errors.New("窗口细节：目标数量无效")
	}
	args := []string{"--window-regions-msaa", strconv.Itoa(pid)}
	keys := map[string]struct{}{}
	for _, target := range targets {
		if !target.detailRoot || !windowRegionsNativeKeyRE.MatchString(target.nativeKey) {
			return nil, errors.New("窗口细节：目标标记或身份异常")
		}
		if target.client.Empty() {
			return nil, errors.New("窗口细节：目标缺少客户区")
		}
		if _, dup := keys[target.nativeKey]; dup {
			return nil, errors.New("窗口细节：目标身份重复")
		}
		keys[target.nativeKey] = struct{}{}
		if nativeKeyPID(target.nativeKey) == pid {
			return nil, errors.New("窗口细节：目标属于本应用")
		}
		if !rectInsideRect(target.client, target.bounds) {
			return nil, errors.New("窗口细节：目标客户区越界")
		}
		args = append(args,
			target.nativeKey,
			strconv.Itoa(target.bounds.Min.X), strconv.Itoa(target.bounds.Min.Y),
			strconv.Itoa(target.bounds.Dx()), strconv.Itoa(target.bounds.Dy()),
			strconv.Itoa(target.client.Min.X), strconv.Itoa(target.client.Min.Y),
			strconv.Itoa(target.client.Dx()), strconv.Itoa(target.client.Dy()),
		)
	}

	ctx, cancel := context.WithTimeout(ctx, windowRegionDetailTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, helper, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, errors.New("窗口细节：无法建立输出管道")
	}
	if err := cmd.Start(); err != nil {
		return nil, errors.New("窗口细节：无法启动 helper")
	}
	data, readErr := io.ReadAll(io.LimitReader(stdout, windowRegionsStdoutLimit+1))
	if readErr != nil || len(data) > windowRegionsStdoutLimit {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if ctx.Err() != nil {
			return nil, errors.New("窗口细节：查询超时")
		}
		return nil, errors.New("窗口细节：输出超限或读取失败")
	}
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return nil, errors.New("窗口细节：查询超时")
	}
	if waitErr != nil {
		return nil, errors.New("窗口细节：查询失败")
	}
	return parseWindowRegionDetails(data)
}

// parseWindowRegionDetails 复刻原版细节协议校验：字段恰好 bounds,client,nativeKey,regions，
// 身份合法且不重复，客户区在边界内，元素在客户区内、不小于 8、不等于客户区，数量受限。
func parseWindowRegionDetails(data []byte) ([]windowRegion, error) {
	if len(data) == 0 || len(data) > windowRegionsStdoutLimit {
		return nil, errors.New("窗口细节：返回长度异常")
	}
	var raw []map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, errors.New("窗口细节：返回无法解析")
	}
	if raw == nil {
		return nil, errors.New("窗口细节：返回格式不符")
	}
	if len(raw) > windowRegionDetailMaxRoots {
		return nil, errors.New("窗口细节：数量异常")
	}
	rows := make([]windowRegion, 0, len(raw))
	keys := map[string]struct{}{}
	total := 0
	for i, row := range raw {
		if strings.Join(sortedKeys(row), ",") != "bounds,client,nativeKey,regions" {
			return nil, fmt.Errorf("窗口细节：第 %d 行字段异常", i)
		}
		var key string
		if err := json.Unmarshal(row["nativeKey"], &key); err != nil || !windowRegionsNativeKeyRE.MatchString(key) {
			return nil, fmt.Errorf("窗口细节：第 %d 行身份异常", i)
		}
		if _, dup := keys[key]; dup {
			return nil, fmt.Errorf("窗口细节：第 %d 行身份重复", i)
		}
		keys[key] = struct{}{}
		bounds, err := parseWindowRect(row["bounds"])
		if err != nil {
			return nil, fmt.Errorf("窗口细节：第 %d 行边界异常", i)
		}
		client, err := parseWindowRect(row["client"])
		if err != nil {
			return nil, fmt.Errorf("窗口细节：第 %d 行客户区异常", i)
		}
		if !rectInsideRect(client, bounds) {
			return nil, fmt.Errorf("窗口细节：第 %d 行客户区越界", i)
		}
		var items []json.RawMessage
		if err := json.Unmarshal(row["regions"], &items); err != nil || items == nil || len(items) > windowRegionsMaxPerRow {
			return nil, fmt.Errorf("窗口细节：第 %d 行元素数组异常", i)
		}
		seen := map[image.Rectangle]struct{}{}
		var elements []image.Rectangle
		for _, item := range items {
			r, err := parseWindowRect(item)
			if err != nil {
				return nil, fmt.Errorf("窗口细节：第 %d 行元素异常", i)
			}
			if r.Dx() < windowRegionsMinElement || r.Dy() < windowRegionsMinElement || !rectInsideRect(r, client) {
				return nil, fmt.Errorf("窗口细节：第 %d 行元素越界或过小", i)
			}
			if r == client {
				return nil, fmt.Errorf("窗口细节：第 %d 行元素等于客户区", i)
			}
			if _, dup := seen[r]; dup {
				continue
			}
			seen[r] = struct{}{}
			elements = append(elements, r)
			total++
			if total > windowRegionsMaxTotal {
				return nil, errors.New("窗口细节：元素总数超限")
			}
		}
		rows = append(rows, windowRegion{bounds: bounds, client: client, nativeKey: key, elements: elements})
	}
	return rows, nil
}

// mergeWindowRegionDetails 把细节行并回基准快照：只认基准里已标记的根，
// 几何必须与基准一致，新增元素去重并受每行/总数上限约束。
func mergeWindowRegionDetails(baseRows, details []windowRegion) ([]windowRegion, error) {
	if len(baseRows) > windowRegionsMaxRows {
		return nil, errors.New("窗口细节合并：基准数量异常")
	}
	if len(details) > windowRegionDetailMaxRoots {
		return nil, errors.New("窗口细节合并：数量异常")
	}
	allKeys := map[string]struct{}{}
	targets := map[string]int{}
	total := 0
	for index, row := range baseRows {
		if row.blocked {
			continue
		}
		if row.nativeKey != "" {
			if !windowRegionsNativeKeyRE.MatchString(row.nativeKey) {
				return nil, errors.New("窗口细节合并：基准身份异常")
			}
			if _, dup := allKeys[row.nativeKey]; dup {
				return nil, errors.New("窗口细节合并：基准身份重复")
			}
			allKeys[row.nativeKey] = struct{}{}
			if row.detailRoot && !row.client.Empty() {
				targets[row.nativeKey] = index
			}
		}
		total += len(row.elements)
	}
	output := baseRows
	copied := false
	detailKeys := map[string]struct{}{}
	for _, detail := range details {
		if detail.nativeKey == "" {
			return nil, errors.New("窗口细节合并：细节身份异常")
		}
		if _, dup := detailKeys[detail.nativeKey]; dup {
			return nil, errors.New("窗口细节合并：细节身份重复")
		}
		detailKeys[detail.nativeKey] = struct{}{}
		index, ok := targets[detail.nativeKey]
		if !ok {
			return nil, errors.New("窗口细节合并：没有对应根窗口")
		}
		base := baseRows[index]
		if base.bounds != detail.bounds || !sameNullableRect(base.client, detail.client) {
			return nil, errors.New("窗口细节合并：几何已变化")
		}
		if len(detail.elements) > windowRegionsMaxPerRow {
			return nil, errors.New("窗口细节合并：区域异常")
		}
		container := base.client
		if container.Empty() {
			container = base.bounds
		}
		seen := make(map[image.Rectangle]struct{}, len(base.elements)+len(detail.elements))
		for _, r := range base.elements {
			seen[r] = struct{}{}
		}
		var additions []image.Rectangle
		for _, item := range detail.elements {
			if item.Dx() < windowRegionsMinElement || item.Dy() < windowRegionsMinElement || !rectInsideRect(item, container) {
				return nil, errors.New("窗口细节合并：元素越界或过小")
			}
			if item == container {
				return nil, errors.New("窗口细节合并：元素等于客户区")
			}
			if _, dup := seen[item]; dup {
				continue
			}
			seen[item] = struct{}{}
			if len(base.elements)+len(additions) < windowRegionsMaxPerRow && total+len(additions) < windowRegionsMaxTotal {
				additions = append(additions, item)
			}
		}
		if len(additions) > 0 {
			if !copied {
				output = append([]windowRegion(nil), baseRows...)
				copied = true
			}
			merged := output[index]
			merged.elements = append(append([]image.Rectangle(nil), base.elements...), additions...)
			output[index] = merged
			total += len(additions)
		}
	}
	return output, nil
}
