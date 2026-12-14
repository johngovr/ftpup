package uploader

import (
	"testing"
)

func TestCrossedThresholds(t *testing.T) {
	tests := []struct {
		name string
		prev int
		cur  int
		want []int
	}{
		{name: "none", prev: 0, cur: 9, want: nil},
		{name: "first", prev: 0, cur: 10, want: []int{10}},
		{name: "jump over several", prev: 9, cur: 51, want: []int{10, 25, 50}},
		{name: "single step", prev: 25, cur: 26, want: nil},
		{name: "complete", prev: 90, cur: 100, want: []int{100}},
		{name: "capped before", prev: 100, cur: 100, want: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := crossedThresholds(tt.prev, tt.cur, progressThresholds)
			if len(got) != len(tt.want) {
				t.Fatalf("crossedThresholds(%d, %d) = %v, want %v", tt.prev, tt.cur, got, tt.want)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Fatalf("crossedThresholds(%d, %d) = %v, want %v", tt.prev, tt.cur, got, tt.want)
				}
			}
		})
	}
}

func TestPercentOf(t *testing.T) {
	tests := []struct {
		read, total int64
		want        int
	}{
		{read: 0, total: 100, want: 0},
		{read: 25, total: 100, want: 25},
		{read: 100, total: 100, want: 100},
		{read: 150, total: 100, want: 100},
		{read: 5, total: 0, want: 0},
		{read: 5, total: -1, want: 0},
	}
	for _, tt := range tests {
		if got := percentOf(tt.read, tt.total); got != tt.want {
			t.Errorf("percentOf(%d, %d) = %d, want %d", tt.read, tt.total, got, tt.want)
		}
	}
}

func TestFormatRate(t *testing.T) {
	tests := []struct {
		rate float64
		want string
	}{
		{rate: 0, want: "0B/s"},
		{rate: 512, want: "512B/s"},
		{rate: 2048, want: "2.0KB/s"},
		{rate: 3 * (1 << 20), want: "3.0MB/s"},
	}
	for _, tt := range tests {
		if got := formatRate(tt.rate); got != tt.want {
			t.Errorf("formatRate(%v) = %q, want %q", tt.rate, got, tt.want)
		}
	}
}
