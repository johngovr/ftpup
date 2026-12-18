package web

import "testing"

func TestPanelURL(t *testing.T) {
	got := PanelURL(4321, "abc")
	want := "http://127.0.0.1:4321/?token=abc"
	if got != want {
		t.Fatalf("PanelURL = %q, want %q", got, want)
	}
}
