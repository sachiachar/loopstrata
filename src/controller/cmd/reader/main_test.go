package main

import (
	"net/netip"
	"slices"
	"testing"
)

// The reader doesn't start without the list of the cluster's own public addresses, or with a wrong one. `none` says that there are none.
//
// Rule: docs/CONTROLLER.md#reading-what-an-org-points-to
func TestParseRanges(t *testing.T) {
	got, err := parseRanges(" 45.79.0.1/32, 2001:db8::1/32 ,")
	if want := []netip.Prefix{netip.MustParsePrefix("45.79.0.1/32"), netip.MustParsePrefix("2001:db8::/32")}; err != nil || !slices.Equal(got, want) {
		t.Errorf("%v %v", got, err)
	}
	// It fails closed: without the setting, the reader doesn't start. "none" says that there are no such ranges.
	if got, err := parseRanges("none"); err != nil || got != nil {
		t.Errorf("none: %v %v", got, err)
	}
	for _, wrong := range []string{"", " ", ",", "45.79.0.1", "example.net/32", "10.0.0.0/33", "none,45.79.0.1/32", "SET-AT-INSTALLATION"} {
		if _, err := parseRanges(wrong); err == nil {
			t.Errorf("%s: no error", wrong)
		}
	}
}
