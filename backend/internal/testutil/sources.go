package testutil

import (
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
)

// BankID picks the entries that bank IDs stand for, and BankCash the cash
// sides of trades.
const (
	BankID   = "id IN (SELECT transaction_id FROM source_records WHERE source = 'plaid' AND current AND source_key IN (?))"
	BankCash = "id IN (SELECT cash_transaction_id FROM source_records WHERE source = 'plaid' AND current AND source_key IN (?))"
)

// SeedBankRecord makes an entry one that a bank reported.
func SeedBankRecord(t testing.TB, g *gorm.DB, entry *model.Transaction, bankID string) *model.SourceRecord {
	t.Helper()
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	row := &model.SourceRecord{
		UserID: entry.UserID, AccountID: &entry.AccountID, Source: model.SourcePlaid, SourceKey: bankID, Digest: "seed", Current: true,
		Product: "bank", Event: "added", BookedDate: entry.TransactionDate.Format(time.DateOnly), AssetID: entry.AssetID, Amount: entry.Amount,
		Outcome: model.SourceBooked, TransactionID: &entry.ID, FirstSeenAt: at, LastSeenAt: at,
	}
	if err := g.Create(row).Error; err != nil {
		t.Fatalf("seed bank record %s: %v", bankID, err)
	}
	return row
}

// BankIDOf is the bank ID that stands for an entry, or "".
func BankIDOf(t testing.TB, g *gorm.DB, entry int64) string {
	t.Helper()
	var id string
	if err := g.Model(&model.SourceRecord{}).Select("source_key").
		Where("source = 'plaid' AND current AND ? IN (transaction_id, cash_transaction_id)", entry).Limit(1).Scan(&id).Error; err != nil {
		t.Fatal(err)
	}
	return id
}
