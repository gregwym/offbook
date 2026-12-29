package plaid_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/crypto"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
	plaidsvc "github.com/gregwym/offbook/backend/internal/service/plaid"
	"github.com/gregwym/offbook/backend/internal/testutil/statementfile"
)

// A card statement took one of two reports of a purchase out of the ledger.
// Whatever the bank sends about it afterwards does not bring it back, and
// undoing the import does, unless the bank took the report back itself.
func TestService_SyncTransactions_LeftOutByStatement(t *testing.T) {
	const account = "pacct-left-out"
	purchase := func(id, day, name string) map[string]any {
		return map[string]any{"transaction_id": id, "account_id": account, "amount": 46.00, "iso_currency_code": "USD", "name": name, "date": day, "pending": false}
	}
	repeat := purchase("ptx-b", "2026-10-07", "Shoe Shop")
	for _, tc := range []struct {
		name   string
		update map[string]any
		undone int64
	}{
		{"nothing new", map[string]any{}, 2},
		{"sent again", map[string]any{"added": []any{repeat}}, 2},
		{"changed", map[string]any{"modified": []any{purchase("ptx-b", "2026-10-07", "Shoe Shop Main St")}}, 2},
		{"replayed", map[string]any{"added": []any{purchase("ptx-a", "2026-10-04", "Shoe Shop"), repeat}}, 2},
		{"taken back", map[string]any{"removed": []any{map[string]any{"transaction_id": "ptx-b"}}}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := openPlaidTestDB(t)
			ctx, userID := t.Context(), seedPlaidTestUser(t, g)
			ok := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			id := account
			acct := &model.Account{UserID: userID, Name: "Card", InstitutionSlug: "ins_test", AccountType: "credit_card", Currency: "USD", PlaidAccountID: &id, IsActive: true}
			ok(g.Create(acct).Error)
			t.Cleanup(func() {
				for _, m := range []any{&model.SourceRecord{}, &model.Position{}, &model.BalanceAnchor{}, &model.AccountBalanceObservation{}, &model.Transaction{}, &model.IngestionJob{}} {
					g.Unscoped().Where("user_id = ?", userID).Delete(m)
				}
				g.Unscoped().Delete(&model.Account{}, acct.ID)
			})
			next := map[string]any{"added": []any{purchase("ptx-a", "2026-10-04", "Shoe Shop"), repeat}}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				resp := map[string]any{"added": []any{}, "modified": []any{}, "removed": []any{}, "has_more": false, "request_id": "r", "next_cursor": "c"}
				for k, v := range next {
					resp[k] = v
				}
				_ = json.NewEncoder(w).Encode(resp)
			}))
			t.Cleanup(srv.Close)
			client, _ := plaidsvc.NewSDKClient(plaidsvc.Config{ClientID: "cid", Secret: "csec", Env: srv.URL})
			box, _ := crypto.NewSecretBox(newTestKey())
			items, accounts, entries := repository.NewPlaidItemRepository(g), repository.NewAccountRepository(g), repository.NewTransactionRepository(g)
			enc, _ := box.Encrypt([]byte("access-sandbox-fake"))
			ok(items.Create(ctx, &model.PlaidItem{UserID: userID, PlaidItemID: "item-left-out", AccessTokenEnc: enc, Status: "active"}))
			bank := plaidsvc.NewService(client, box, items, accounts, entries, repository.NewPlaidSyncErrorRepository(g), repository.NewAssetRepository(g), repository.NewPositionRepository(g), g)
			sync := func() {
				t.Helper()
				_, err := bank.SyncTransactions(ctx, userID, "item-left-out")
				ok(err)
			}
			shows := func(when string, want int64) {
				t.Helper()
				var live int64
				ok(g.Model(&model.Transaction{}).Where("account_id = ? AND kind = 'flow'", acct.ID).Count(&live).Error)
				if live != want {
					t.Errorf("%s: %d entries count, want %d", when, live, want)
				}
			}
			sync()
			shows("after the first sync", 2)

			files := service.NewTransactionService(entries, accounts, repository.NewCategoryRepository(g)).
				WithJobRepo(repository.NewIngestionJobRepository(g)).WithStatementPositions(g, repository.NewAssetRepository(g))
			job := importOctober(t, files, userID, acct.ID)
			shows("after the statement", 1)

			next = tc.update
			sync()
			shows("after the update", 1)
			sync()
			shows("after a sync without news", 1)
			_, err := files.UndoImport(ctx, userID, job)
			ok(err)
			shows("after undo", tc.undone)
			sync()
			shows("after undo and a sync", tc.undone)
			keepsRecords(t, g, acct.ID)
		})
	}
}

func importOctober(t *testing.T, files *service.TransactionService, userID, accountID int64) int64 {
	t.Helper()
	closing, day, _ := ingestion.ParseClosingBalance("-46", "2026-10-31")
	read := func() *ingestion.Extraction {
		return &ingestion.Extraction{Source: "pdf", ClosingBalance: &closing, ClosingBalanceAt: &day,
			Rows:      []ingestion.ParsedRow{ingestion.NewRow(1, "2026-10-04", "-46", "Shoe Shop", 1)},
			Statement: &ingestion.StatementMetadata{AccountType: "credit_card", PeriodStart: "2026-10-01", Summary: ingestion.StatementSummary{Net: "-46"}}}
	}
	doc := ingestion.Document{Filename: "october.pdf", MIME: "application/pdf", Data: []byte("synthetic october")}
	preview, err := statementfile.Import(t.Context(), files, service.ImportReview{}, userID, accountID, doc, read(), false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if n := preview.NotListed; n == nil || len(n.Entries) != 1 || !n.Entries[0].LeaveOut {
		t.Fatalf("not listed: %+v", preview.NotListed)
	}
	done, err := statementfile.Import(t.Context(), files, service.ImportReview{Version: preview.Version}, userID, accountID, doc, read(), true, nil)
	if err != nil {
		t.Fatal(err)
	}
	return *done.JobID
}

// keepsRecords checks that what the bank sent about both is still there.
func keepsRecords(t *testing.T, g *gorm.DB, accountID int64) {
	t.Helper()
	var keys int64
	if err := g.Model(&model.SourceRecord{}).Where("account_id = ? AND source = 'plaid'", accountID).Distinct("source_key").Count(&keys).Error; err != nil {
		t.Fatal(err)
	}
	if keys != 2 {
		t.Errorf("%d of the bank's records are kept, want 2", keys)
	}
}
