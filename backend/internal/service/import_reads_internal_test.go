package service

import (
	"testing"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

func TestImportVersionChecksumMatchesChecksum(t *testing.T) {
	ext := &ingestion.Extraction{
		Source: "pdf",
		Rows:   []ingestion.ParsedRow{ingestion.NewRow(1, "2026-05-15", "-4.50", "Coffee", 1)},
		Statement: &ingestion.StatementMetadata{
			AccountType: "checking", Currency: "USD", PeriodStart: "2026-05-01", PeriodEnd: "2026-05-31",
		},
	}
	review := ImportReview{Version: "old", Preview: true, Matches: map[int]int64{1: 2}}
	book := accountBook{
		Rows:      []model.Transaction{{ID: 1, UserID: 1, AccountID: 2, AssetID: 3, Kind: model.KindFlow, Amount: decimal.RequireFromString("-4.50")}},
		Aside:     []model.Transaction{{ID: 2, UserID: 1, AccountID: 2, AssetID: 3, Kind: model.KindFlow, Amount: decimal.RequireFromString("-1.00")}},
		Reports:   []model.AccountBalanceObservation{{ID: 4, UserID: 1, AccountID: 2, AssetID: 3}},
		Protected: map[int64]bool{3: true},
		Stocks:    map[int64]bool{},
		Money:     map[int64]bool{},
		Symbols:   map[int64]string{3: "USD"},
	}
	opt := review
	opt.Version, opt.Preview = "", false
	want := checksum(1, 2, "hash", "pdf", ext.Rows, ext.Positions, ext.ClosingBalance, ext.ClosingBalanceAt, opt, book)
	book.encoded = nil
	got := importVersionChecksum(1, 2, "hash", "pdf", ext, opt, book)
	if got != want {
		t.Fatalf("cached checksum = %s, want %s", got, want)
	}
}
