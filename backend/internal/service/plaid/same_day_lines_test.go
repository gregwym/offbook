package plaid_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/crypto"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	plaidsvc "github.com/gregwym/offbook/backend/internal/service/plaid"
)

// A statement line belongs to the bank record with the closest name, whichever
// of two equal charges the bank lists first.
func TestSyncTransactions_EqualChargesOfOneDay(t *testing.T) {
	const bankAccount, itemID = "pacct-equal-charges", "item-equal-charges"
	charge := func(id, name string) map[string]any {
		return map[string]any{"transaction_id": id, "account_id": bankAccount, "amount": 5, "iso_currency_code": "USD", "name": name, "date": "2026-10-10", "pending": false}
	}
	parking, transit := charge("ptx-parking", "CITY PARKING 0042"), charge("ptx-transit", "METRO TRANSIT FARE")
	for _, tc := range []struct {
		name  string
		syncs [][]map[string]any
		want  map[string]string // bank record linked to the statement line, and the one booked
	}{
		{"parking first", [][]map[string]any{{parking, transit}}, map[string]string{"linked": "ptx-parking", "booked": "METRO TRANSIT FARE"}},
		{"transit first", [][]map[string]any{{transit, parking}}, map[string]string{"linked": "ptx-parking", "booked": "METRO TRANSIT FARE"}},
		// Nothing with a closer name is waiting, so another wording still links.
		{"one after the other", [][]map[string]any{{transit}, {transit, parking}}, map[string]string{"linked": "ptx-transit", "booked": "CITY PARKING 0042"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := openPlaidTestDB(t)
			uid := seedPlaidTestUser(t, g)
			account := model.Account{UserID: uid, Name: "Card", InstitutionSlug: "ins_test", AccountType: "credit_card", Currency: "USD", PlaidAccountID: new(bankAccount), IsActive: true}
			if err := g.Create(&account).Error; err != nil {
				t.Fatal(err)
			}
			if err := g.First(&account, account.ID).Error; err != nil {
				t.Fatal(err)
			}
			line := model.Transaction{UserID: uid, AccountID: account.ID, AssetID: account.PrimaryQuoteAssetID, Kind: model.KindFlow, Source: "csv",
				Amount: decimal.NewFromInt(-5), Description: new("City Parking"), TransactionDate: time.Date(2026, 10, 10, 0, 0, 0, 0, time.UTC)}
			if err := g.Create(&line).Error; err != nil {
				t.Fatal(err)
			}
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				resp := map[string]any{"added": []any{}, "modified": []any{}, "removed": []any{}, "has_more": false, "request_id": "r", "next_cursor": "end"}
				if r.URL.Path == "/transactions/sync" && calls < len(tc.syncs) {
					resp["added"] = tc.syncs[calls]
					calls++
					resp["next_cursor"] = "c" + string(rune('0'+calls))
				}
				_ = json.NewEncoder(w).Encode(resp)
			}))
			t.Cleanup(srv.Close)
			client, _ := plaidsvc.NewSDKClient(plaidsvc.Config{ClientID: "cid", Secret: "csec", Env: srv.URL})
			box, _ := crypto.NewSecretBox(newTestKey())
			token, _ := box.Encrypt([]byte("access-sandbox-fake"))
			items := repository.NewPlaidItemRepository(g)
			if err := items.Create(t.Context(), &model.PlaidItem{UserID: uid, PlaidItemID: itemID, AccessTokenEnc: token, Status: "active"}); err != nil {
				t.Fatal(err)
			}
			svc := plaidsvc.NewService(client, box, items, repository.NewAccountRepository(g), repository.NewTransactionRepository(g), repository.NewPlaidSyncErrorRepository(g),
				repository.NewAssetRepository(g), repository.NewPositionRepository(g), g)
			for range tc.syncs {
				if _, err := svc.SyncTransactions(t.Context(), uid, itemID); err != nil {
					t.Fatal(err)
				}
			}
			var links []service.ActivityEvidence
			if err := g.Where("account_id = ? AND withdrawn_at IS NULL", account.ID).Find(&links).Error; err != nil || len(links) != 1 {
				t.Fatalf("%d links, %v", len(links), err)
			}
			if links[0].SourceKey != tc.want["linked"] || links[0].TransactionID == nil || *links[0].TransactionID != line.ID {
				t.Errorf("the statement line belongs to %s, want %s", links[0].SourceKey, tc.want["linked"])
			}
			var booked []string
			if err := g.Model(&model.Transaction{}).Where("account_id = ? AND source = 'plaid'", account.ID).Pluck("description", &booked).Error; err != nil || len(booked) != 1 || booked[0] != tc.want["booked"] {
				t.Errorf("booked %v, want only %s (%v)", booked, tc.want["booked"], err)
			}
		})
	}
}
