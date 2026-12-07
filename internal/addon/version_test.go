package addon

import "testing"

func TestNewer(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"1.7.0", "1.6.0", true},
		{"1.10.0", "1.9.2", true},
		{"v1.6.1", "1.6", true},
		{"1.6", "1.6.0", false},
		{"1.6.0", "1.6.0", false},
		{"1.5.9", "1.6.0", false},
		{"1.7.0", "", true}, // a .toc without a version is older than any release
		{"1.7.0-beta", "1.7.0", false},
		{"", "1.0.0", false},
	}
	for _, c := range cases {
		if got := Newer(c.a, c.b); got != c.want {
			t.Errorf("Newer(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}
