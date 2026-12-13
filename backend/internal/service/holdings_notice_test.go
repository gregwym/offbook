package service

import (
	"strings"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
)

func TestHoldingsNotice_Scope(t *testing.T) {
	first := model.Account{ID: 1, AccountType: "investment"}
	card := model.Account{ID: 2, AccountType: "credit_card"}
	message := HoldingNoticeLine(first.ID, "SYN", "Missing quantity", time.Time{}) + "\n" +
		HoldingNoticeLine(11, "OTHER", "Conflicting reports", time.Time{})
	for _, tc := range []struct {
		name, status, message string
		account               *model.Account
		holdingsOnly          bool
		want                  string
	}{
		{"unrelated portfolio", "ok_with_errors", message, &model.Account{ID: 3, AccountType: "crypto"}, true, ""},
		{"matching account", "ok_with_errors", message, &first, true, "SYN"},
		{"earlier summary", "ok_with_errors", oldHoldingsError, nil, true, "earlier sync"},
		{"earlier card", "ok_with_errors", oldHoldingsError, &card, true, ""},
		{"transaction error", "ok_with_errors", "1 row(s) failed to import; see Linked Institutions", &card, false, ""},
		{"reauthorization", "reauth_required", message, &card, false, ""},
		{"failure", "error", message, &first, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			item := model.PlaidItem{LastSyncStatus: tc.status, LastSyncError: &tc.message}
			got, only := HoldingsNotice(&item, tc.account)
			if only != tc.holdingsOnly || (got == "") != (tc.want == "") || !strings.Contains(got, tc.want) ||
				strings.Contains(got, "OTHER") || strings.Contains(got, "Last verified") || strings.Contains(got, "Retry") {
				t.Fatalf("notice=%q, holdings only=%t", got, only)
			}
		})
	}
}
