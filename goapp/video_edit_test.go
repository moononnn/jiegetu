package main

import "testing"

func TestNormalizeVideoEditKeepsWholeClip(t *testing.T) {
	plan, err := normalizeVideoEdit(5000, 0, 5000, []videoSpan{}, nil)
	if err != nil {
		t.Fatalf("空删除列表不该报错：%v", err)
	}
	if !plan.NoOp || len(plan.Spans) != 1 || plan.TotalMs != 5000 {
		t.Fatalf("整段保留算错了：%+v", plan)
	}
}

func TestNormalizeVideoEditCutsAndMerges(t *testing.T) {
	// 两段删除：1000-2000 与 2001-2500 相邻 1ms 内应当合并成 1000-2500。
	plan, err := normalizeVideoEdit(5000, 0, 5000, []videoSpan{{StartMs: 2001, EndMs: 2500}, {StartMs: 1000, EndMs: 2000}}, nil)
	if err != nil {
		t.Fatalf("归一化失败：%v", err)
	}
	want := []videoSpan{{StartMs: 0, EndMs: 1000}, {StartMs: 2500, EndMs: 5000}}
	if len(plan.Spans) != len(want) {
		t.Fatalf("片段数 = %d, want %d（%+v）", len(plan.Spans), len(want), plan.Spans)
	}
	for i := range want {
		if plan.Spans[i] != want[i] {
			t.Fatalf("第 %d 段 = %+v, want %+v", i, plan.Spans[i], want[i])
		}
	}
	if plan.TotalMs != 3500 {
		t.Fatalf("总时长 = %d, want 3500", plan.TotalMs)
	}
	if plan.NoOp {
		t.Fatal("有删除时不该是 noOp")
	}
}

func TestNormalizeVideoEditClampsToKeepRange(t *testing.T) {
	// 删除区间超出保留范围时被夹住，不会越界。
	plan, err := normalizeVideoEdit(6000, 1000, 5000, []videoSpan{{StartMs: 0, EndMs: 1500}, {StartMs: 4500, EndMs: 7000}}, nil)
	if err != nil {
		t.Fatalf("归一化失败：%v", err)
	}
	want := []videoSpan{{StartMs: 1500, EndMs: 4500}}
	if len(plan.Spans) != 1 || plan.Spans[0] != want[0] {
		t.Fatalf("片段 = %+v, want %+v", plan.Spans, want)
	}
}

func TestNormalizeVideoEditRejects(t *testing.T) {
	cases := []struct {
		name                 string
		duration, start, end int
		cuts                 []videoSpan
		remove               *videoSpan
		wantCode             string
	}{
		{"时长非法", 0, 0, 0, nil, nil, "timeline-invalid"},
		{"范围倒置", 5000, 3000, 2000, nil, nil, "timeline-invalid"},
		{"全删光", 5000, 0, 5000, []videoSpan{{StartMs: 0, EndMs: 5000}}, nil, "timeline-too-short"},
		{"删除段与单段删除同时给", 5000, 0, 5000, []videoSpan{{StartMs: 10, EndMs: 20}}, &videoSpan{StartMs: 30, EndMs: 40}, "timeline-invalid"},
		{"单段删除越界", 5000, 1000, 4000, nil, &videoSpan{StartMs: 500, EndMs: 2000}, "timeline-invalid"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := normalizeVideoEdit(tc.duration, tc.start, tc.end, tc.cuts, tc.remove)
			if err == nil {
				t.Fatalf("应当被拒")
			}
			e, ok := err.(*videoEditError)
			if !ok || e.Code != tc.wantCode {
				t.Fatalf("错误码 = %v, want %s", err, tc.wantCode)
			}
		})
	}
}

func TestNormalizeVideoEditTooManyCuts(t *testing.T) {
	cuts := make([]videoSpan, 0, videoMaxCuts+1)
	for i := 0; i < videoMaxCuts+1; i++ {
		start := i*100 + 10
		cuts = append(cuts, videoSpan{StartMs: start, EndMs: start + 10})
	}
	_, err := normalizeVideoEdit(10000, 0, 10000, cuts, nil)
	e, ok := err.(*videoEditError)
	if !ok || e.Code != "timeline-too-many-cuts" {
		t.Fatalf("应当因为删段过多被拒，得到 %v", err)
	}
}
