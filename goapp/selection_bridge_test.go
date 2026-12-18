package main

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/egoist/mygo"
)

// selectionBridgeMethodCount 是桥要转发的导出方法数（selectionService 现有 25 个）。
// 服务新增方法而桥没跟上时，方法集比对会先报出来；这个数只是把「少了哪个」说清楚。
const selectionBridgeMethodCount = 25

// TestSelectionBridgeMethodSet 比对桥与服务的导出方法集：
// 名字一致、桥多一个 context.Context 首参数、其余参数与返回值原样不变。
func TestSelectionBridgeMethodSet(t *testing.T) {
	serviceType := reflect.TypeOf(&selectionService{})
	bridgeType := reflect.TypeOf(&selectionBridge{})
	ctxType := reflect.TypeOf((*context.Context)(nil)).Elem()

	covered := make(map[string]bool, selectionBridgeMethodCount)
	for i := 0; i < serviceType.NumMethod(); i++ {
		method := serviceType.Method(i)
		bridgeMethod, ok := bridgeType.MethodByName(method.Name)
		if !ok {
			t.Fatalf("桥缺少方法 %s", method.Name)
		}
		covered[method.Name] = true
		want, got := method.Type, bridgeMethod.Type
		if got.In(0) != bridgeType {
			t.Fatalf("%s 的接收者不是 *selectionBridge", method.Name)
		}
		if got.NumIn() != want.NumIn()+1 {
			t.Fatalf("%s 的参数个数 %d，服务这边 %d，桥只该多一个 context", method.Name, got.NumIn()-1, want.NumIn()-1)
		}
		if got.In(1) != ctxType {
			t.Fatalf("%s 的第一个参数必须是 context.Context", method.Name)
		}
		for j := 1; j < want.NumIn(); j++ {
			if got.In(j+1) != want.In(j) {
				t.Fatalf("%s 第 %d 个参数是 %v，服务这边是 %v", method.Name, j, got.In(j+1), want.In(j))
			}
		}
		if got.NumOut() != want.NumOut() {
			t.Fatalf("%s 返回 %d 个值，服务这边 %d 个", method.Name, got.NumOut(), want.NumOut())
		}
		for j := 0; j < want.NumOut(); j++ {
			if got.Out(j) != want.Out(j) {
				t.Fatalf("%s 第 %d 个返回值是 %v，服务这边是 %v", method.Name, j+1, got.Out(j), want.Out(j))
			}
		}
	}
	if len(covered) != selectionBridgeMethodCount {
		t.Fatalf("selectionService 导出方法 %d 个，应为 %d 个：多半是服务加了方法，桥要跟着补", len(covered), selectionBridgeMethodCount)
	}
	// 桥不能有服务没有的方法：那多半是漏在外面、绕过校验的旁路。
	for i := 0; i < bridgeType.NumMethod(); i++ {
		name := bridgeType.Method(i).Name
		if !covered[name] {
			t.Fatalf("桥多出方法 %s，服务没有这个方法", name)
		}
	}
	// 不嵌入：嵌入会把原方法提升到桥上，校验被绕开。
	structType := bridgeType.Elem()
	if structType.NumField() != 1 || structType.Field(0).Anonymous || structType.Field(0).Type != reflect.TypeOf(&selectionService{}) {
		t.Fatalf("selectionBridge 只该有一个非嵌入字段 service *selectionService，实际 %d 个字段", structType.NumField())
	}
}

// stubSelectionBridgeCaller 换掉来源识别，测完恢复。
func stubSelectionBridgeCaller(t *testing.T, fn func(context.Context) *mygo.Window) {
	t.Helper()
	previous := selectionBridgeCallerWindow
	selectionBridgeCallerWindow = fn
	t.Cleanup(func() { selectionBridgeCallerWindow = previous })
}

// TestSelectionBridgeRejectsWithoutCaller 覆盖「父页不能误操作子页」的几种来源：
// 没有来源窗、来源窗不是当前选区窗、会话已结束。每个方法都必须在转发前被拒。
func TestSelectionBridgeRejectsWithoutCaller(t *testing.T) {
	selectionWin := &mygo.Window{}
	cases := []struct {
		name   string
		shell  *webShell
		caller func(context.Context) *mygo.Window
	}{
		{
			name:   "没有进行中的截图",
			shell:  &webShell{},
			caller: func(context.Context) *mygo.Window { return &mygo.Window{} },
		},
		{
			name:   "会话已建但窗口没了",
			shell:  &webShell{sel: &webSelectionSession{}},
			caller: func(context.Context) *mygo.Window { return &mygo.Window{} },
		},
		{
			name:   "来源窗还没建",
			shell:  &webShell{sel: &webSelectionSession{}},
			caller: func(context.Context) *mygo.Window { return nil },
		},
		{
			name:   "来源是别的窗（父层选区页）",
			shell:  &webShell{sel: &webSelectionSession{win: selectionWin}},
			caller: func(context.Context) *mygo.Window { return &mygo.Window{} },
		},
	}
	ctx := context.Background()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stubSelectionBridgeCaller(t, tc.caller)
			bridge := &selectionBridge{service: &selectionService{shell: tc.shell}}
			live := tc.shell.sel

			// 点名几个关键方法：签名错了在编译期就断。
			if _, err := bridge.Init(ctx); !errors.Is(err, errSelectionBridgeRejected) {
				t.Fatalf("Init 应拒绝，返回 %v", err)
			}
			if bridge.Ready(ctx) {
				t.Fatal("Ready 应拒绝")
			}
			if regions := bridge.WindowRegionsDetailed(ctx); regions != nil {
				t.Fatalf("WindowRegionsDetailed 应拒绝，返回 %v", regions)
			}
			if result, err := bridge.Commit(ctx, frameRect{Width: 10, Height: 10}, "copy", "", false, 100, 100); result.OK || !errors.Is(err, errSelectionBridgeRejected) {
				t.Fatalf("Commit 应拒绝，返回 %+v / %v", result, err)
			}
			if bridge.Diagnostic(ctx, "selection-bridge-test", map[string]any{"n": 1}) {
				t.Fatal("Diagnostic 应拒绝")
			}
			// Cancel 最危险：转发出去就是把这一轮截图关掉。
			if bridge.Cancel(ctx, "cancelled") {
				t.Fatal("Cancel 应拒绝")
			}
			if exited, err := bridge.RequestExit(ctx, "", "esc"); exited || !errors.Is(err, errSelectionBridgeRejected) {
				t.Fatalf("RequestExit 应拒绝，返回 %v / %v", exited, err)
			}
			if source, err := bridge.EditSource(ctx, frameRect{Width: 10, Height: 10}, "", "", 100, 100); source.Token != "" || !errors.Is(err, errSelectionBridgeRejected) {
				t.Fatalf("EditSource 应拒绝，返回 %+v / %v", source, err)
			}
			if started, err := bridge.BeginScroll(ctx, frameRect{Width: 10, Height: 10}, 100, 100); started || !errors.Is(err, errSelectionBridgeRejected) {
				t.Fatalf("BeginScroll 应拒绝，返回 %v / %v", started, err)
			}
			if frame, err := bridge.NativeFrame(ctx, "token"); frame.Fresh || !errors.Is(err, errSelectionBridgeRejected) {
				t.Fatalf("NativeFrame 应拒绝，返回 %+v / %v", frame, err)
			}
			if image, err := bridge.PreviewImage(ctx, "token"); image.DataURL != "" || !errors.Is(err, errSelectionBridgeRejected) {
				t.Fatalf("PreviewImage 应拒绝，返回 %+v / %v", image, err)
			}

			// 剩下的方法走一遍反射，省得以后新增的漏了校验。
			assertSelectionBridgeRejected(t, bridge, ctx)

			// 拒绝不能动会话，也不能漏占门闩。
			if tc.shell.sel != live {
				t.Fatal("被拒的调用改动了当前会话")
			}
			if calls := tc.shell.layers.calls; calls != 0 {
				t.Fatalf("被拒的调用占了门闩，calls = %d", calls)
			}
		})
	}
}

// TestSelectionBridgeForwardsCurrentWindow 确认来源就是当前选区窗时照常转发，
// 转发期间门闩计数 +1，调用结束回到原值。
func TestSelectionBridgeForwardsCurrentWindow(t *testing.T) {
	live := &webSelectionSession{win: &mygo.Window{}}
	shell := &webShell{sel: live}
	stubSelectionBridgeCaller(t, func(context.Context) *mygo.Window { return live.win })
	bridge := &selectionBridge{service: &selectionService{shell: shell}}

	// 冻结帧缺席：服务自己会拒（没有正在进行的截图），但这条错误来自服务，不是桥的拒绝。
	if _, err := bridge.Init(context.Background()); err == nil || errors.Is(err, errSelectionBridgeRejected) {
		t.Fatalf("当前选区窗的 Init 应转发给服务，实际 %v", err)
	}
	if calls := shell.layers.calls; calls != 0 {
		t.Fatalf("转发结束后门闩没放开，calls = %d", calls)
	}
}

// assertSelectionBridgeRejected 用反射把桥的每个方法都按「无来源」调一遍：
// 有错误返回的必须是拒绝错误，只返回一个值的必须是零值（Cancel 返回 true 就说明转发出去了）。
func assertSelectionBridgeRejected(t *testing.T, bridge *selectionBridge, ctx context.Context) {
	t.Helper()
	value := reflect.ValueOf(bridge)
	typ := value.Type()
	for i := 0; i < typ.NumMethod(); i++ {
		method := typ.Method(i)
		if method.Type.In(1) != reflect.TypeOf((*context.Context)(nil)).Elem() {
			t.Fatalf("%s 的第一个参数不是 context.Context", method.Name)
		}
		in := []reflect.Value{reflect.ValueOf(ctx)}
		for j := 2; j < method.Type.NumIn(); j++ {
			in = append(in, reflect.Zero(method.Type.In(j)))
		}
		out := value.Method(i).Call(in)
		switch len(out) {
		case 1:
			if !out[0].IsZero() {
				t.Fatalf("%s 在没有来源时返回了 %v，本该在转发前被拒", method.Name, out[0])
			}
		case 2:
			err, _ := out[1].Interface().(error)
			if !errors.Is(err, errSelectionBridgeRejected) {
				t.Fatalf("%s 应返回拒绝错误，实际 %v", method.Name, err)
			}
			if !out[0].IsZero() {
				t.Fatalf("%s 被拒时结果不是零值：%v", method.Name, out[0])
			}
		default:
			t.Fatalf("%s 返回了 %d 个值", method.Name, len(out))
		}
	}
}
