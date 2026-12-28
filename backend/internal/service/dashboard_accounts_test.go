package service

import (
	"testing"
	"time"
)

func TestReportedOn(t *testing.T) {
	server := time.Local
	t.Cleanup(func() { time.Local = server })
	time.Local = time.FixedZone("west", -8*60*60)
	for name, tc := range map[string]struct {
		at   time.Time
		want string
	}{
		"a whole day":            {time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC), "2026-12-24"},
		"evening on the server":  {time.Date(2026, 12, 25, 2, 30, 0, 0, time.UTC), "2026-12-24"},
		"midday on the server":   {time.Date(2026, 12, 24, 12, 0, 0, 0, time.Local), "2026-12-24"},
		"whole day, local clock": {time.Date(2026, 12, 23, 16, 0, 0, 0, time.Local), "2026-12-24"},
	} {
		if got := reportedOn(tc.at); got != tc.want {
			t.Errorf("%s: got %s, want %s", name, got, tc.want)
		}
	}
}
