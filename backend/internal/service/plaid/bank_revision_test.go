package plaid

import (
	"encoding/json"
	"testing"
)

func TestBankRevision(t *testing.T) {
	base := `{"amount":11.250000000000000001,"date":"2026-12-01","pending":false`
	incoming := json.RawMessage(base + `,"original_description":"fixture"}`)
	for _, tc := range []struct {
		old  string
		same bool
	}{
		{base + "}", true},
		{base + `,"original_description":null}`, true},
		{base + `,"original_description":""}`, true},
		{string(incoming), true},
		{base + `,"original_description":"earlier"}`, true},
		{`{"amount":11.250000000000000002,"date":"2026-12-01","pending":false}`, false},
		{`{"amount":11.250000000000000001,"date":"2026-12-02","pending":false}`, false},
		{`{"amount":11.250000000000000001,"date":"2026-12-01","pending":true}`, false},
	} {
		if same, err := matchesBankRevision(incoming, json.RawMessage(tc.old)); err != nil || same != tc.same {
			t.Fatalf("same = %t for %s: %v", same, tc.old, err)
		}
	}
}
