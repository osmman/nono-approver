package ui

import (
	"strings"
	"testing"
)

func TestCompareRelease(t *testing.T) {
	for _, tc := range []struct{ installed, tag, expected string }{
		{"0.1.0", "v0.1.0", "latest stable"},
		{"0.9.0", "v0.10.0", "Update available"},
		{"1.0.0", "v0.10.0", "newer than"},
		{"0.1.1", "v0.1.2", "Update available"},
		{"0.1.1", "v1.0.0-rc.1", "Could not compare"},
		{"0.1.1", "v1.0.0\n", "Could not compare"},
		{"unknown", "v1.0.0", "Could not compare"},
	} {
		if got := compareRelease(tc.installed, tc.tag); !strings.Contains(got, tc.expected) {
			t.Errorf("%s vs %q: %s", tc.installed, tc.tag, got)
		}
	}
}
