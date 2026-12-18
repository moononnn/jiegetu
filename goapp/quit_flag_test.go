package main

import "testing"

// TestHasQuitFlag 认单横线、双横线和大小写无关的场景，别把普通参数当退出请求。
func TestHasQuitFlag(t *testing.T) {
	cases := []struct {
		args []string
		want bool
	}{
		{[]string{"--quit"}, true},
		{[]string{"-quit"}, true},
		{[]string{"--ui", "C:\\root", "--quit"}, true},
		{[]string{"--capture-selfcheck"}, false},
		{[]string{"--ui", "C:\\quit"}, false},
		{[]string{"--quit=1"}, false},
		{nil, false},
	}
	for _, tc := range cases {
		if got := hasQuitFlag(tc.args); got != tc.want {
			t.Fatalf("hasQuitFlag(%v) = %v, want %v", tc.args, got, tc.want)
		}
	}
}
