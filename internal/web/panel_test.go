package web

import "testing"

// TestRuntimeInfoURL pins the panel URL built from the bound host: IPv4 keeps
// its literal, IPv6 hosts are bracketed, and an absent host falls back to
// 127.0.0.1.
func TestRuntimeInfoURL(t *testing.T) {
	cases := []struct {
		name string
		info RuntimeInfo
		want string
	}{
		{"ipv4", RuntimeInfo{Host: "127.0.0.1", Port: 4321, Token: "abc"}, "http://127.0.0.1:4321/?token=abc"},
		{"ipv6", RuntimeInfo{Host: "::1", Port: 4321, Token: "abc"}, "http://[::1]:4321/?token=abc"},
		{"fallback", RuntimeInfo{Port: 4321, Token: "abc"}, "http://127.0.0.1:4321/?token=abc"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.info.URL(); got != tc.want {
				t.Fatalf("RuntimeInfo.URL() = %q, want %q", got, tc.want)
			}
		})
	}
}
