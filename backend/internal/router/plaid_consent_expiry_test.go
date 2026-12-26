package router_test

import (
	"testing"

	"github.com/gregwym/offbook/backend/internal/model"
)

func TestConsentExpiry(t *testing.T) {
	b := newRelinkBank(t)
	c := b.connect(firstConnection())
	shows := func(want any) {
		t.Helper()
		if got := b.listed()[c.id]["consent_expires_at"]; got != want {
			t.Errorf("access expires %v, want %v", got, want)
		}
	}
	shows(nil) // most banks give no date

	c.expires = "2027-01-05T12:00:00Z"
	b.sync(c)
	shows("2027-01-05T12:00:00Z")

	// The owner authorizes the bank again: the sync after it brings the new date.
	b.ok(b.db.Model(&model.PlaidItem{}).Where("plaid_item_id = ?", c.id).Update("last_sync_status", "reauth_required").Error)
	shows("2027-01-05T12:00:00Z")
	c.expires = "2027-07-05T12:00:00Z"
	b.sync(c)
	shows("2027-07-05T12:00:00Z")
	if status := b.listed()[c.id]["last_sync_status"]; status != "ok" {
		t.Errorf("status %v", status)
	}

	c.expires = nil // the bank no longer schedules an end
	b.sync(c)
	shows(nil)
}

// Saving the date must not look like a newer sync result, or a renewed login
// with nothing to import would stay marked as needing one.
func TestConsentExpiryWithARenewedLogin(t *testing.T) {
	b := newRelinkBank(t)
	c := b.connect(&connection{id: "card-only", accounts: []fields{bankAccount("loan", "Fixture Loan", "0500", "loan", "mortgage", 100)}})
	b.ok(b.db.Model(&model.PlaidItem{}).Where("plaid_item_id = ?", c.id).Update("last_sync_status", "reauth_required").Error)
	c.expires = "2027-07-05T12:00:00Z"
	b.sync(c)
	item := b.listed()[c.id]
	if item["last_sync_status"] == "reauth_required" || item["consent_expires_at"] != c.expires {
		t.Errorf("after signing in again: %v", item)
	}
}
