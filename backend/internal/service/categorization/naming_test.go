package categorization

import (
	"strings"
	"testing"
)

func TestNormalizeCSVDisplayNameAcceptsLongNames(t *testing.T) {
	long := strings.Repeat("Northwind Regional Payroll ", 6)
	got := NormalizeCSVDisplayName(long)
	if got == "" || got != strings.TrimSpace(long) {
		t.Fatalf("long readable name rejected or changed: %q", got)
	}
	for _, bad := range []string{"", "   ", "line\nbreak", "tab\there", "control\x00char", string([]byte{0xff})} {
		if got := NormalizeCSVDisplayName(bad); got != "" {
			t.Errorf("unsafe name %q was accepted as %q", bad, got)
		}
	}
}
