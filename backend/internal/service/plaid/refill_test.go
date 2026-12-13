package plaid

import (
	"encoding/json"
	"testing"

	"github.com/gregwym/offbook/backend/internal/model"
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
		{`{"amount":11.250000000000000002,"date":"2026-12-01","pending":false}`, false},
		{`{"amount":11.250000000000000001,"date":"2026-12-02","pending":false}`, false},
		{`{"amount":11.250000000000000001,"date":"2026-12-01","pending":true}`, false},
	} {
		digest, err := providerPayloadDigest(json.RawMessage(tc.old), nil)
		if err != nil {
			t.Fatal(err)
		}
		if same, err := matchesBankRevision(incoming, digest); err != nil || same != tc.same {
			t.Fatalf("same = %t for %s: %v", same, tc.old, err)
		}
	}
}

func TestRefillUniqueMatch(t *testing.T) {
	a, b := "a", "b"
	first, second := int64(1), int64(2)
	entries := []model.Transaction{{ID: first, PlaidTransactionID: &a}, {ID: second, PlaidTransactionID: &b}}
	aliases := []transactionLink{
		{ExternalID: "linked", CanonicalID: &a, TransactionID: &first},
		{ExternalID: "conflict", CanonicalID: &a, TransactionID: &second},
		{ExternalID: "a", TransactionID: &second},
		{ExternalID: "unreviewed"},
	}
	rows := []PlaidTransaction{{PlaidTransactionID: "linked"}, {PlaidTransactionID: "conflict"}, {PlaidTransactionID: "unreviewed"}, {PlaidTransactionID: "a"}, {PlaidTransactionID: "b"}}
	matched := uniqueRefillEntries(entries, aliases, rows)
	if len(matched) != 2 || matched["linked"].ID != first || matched["b"].ID != second {
		t.Fatal("expected only one verified alias and one direct match")
	}
	rows = append(rows, rows[0])
	if len(uniqueRefillEntries(entries, aliases, rows)) != 1 {
		t.Fatal("accepted multiple provider records for the same entry")
	}
	if len(uniqueRefillEntries(entries, aliases[:1], rows[:4])) != 0 {
		t.Fatal("alias and provider ID both claim the same ledger entry")
	}
}
