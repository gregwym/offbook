package plaid_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ai"
	"github.com/gregwym/offbook/backend/internal/testutil/planstatement"
)

// planBook is an account at a bank that holds what the statement closes with,
// and reports the last release days as totals before tax.
type planBook struct {
	*shareBook
	statement *planstatement.Statement
	extractor *ai.OpenAIExtractor
	reported  []map[string]any
	now       time.Time
}

func newPlanBook(t *testing.T, style planstatement.Style, ticker string, bankFirst bool) *planBook {
	t.Helper()
	s := planstatement.New(style)
	b := &planBook{statement: s, now: time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)}
	server := httptest.NewServer(&planstatement.Model{Statement: s})
	t.Cleanup(server.Close)
	b.extractor = ai.NewOpenAIExtractor(ai.OpenAIConfig{BaseURL: server.URL}, "invented", nil, true)
	security := portfolioSecurity("st-stock", ticker, "equity")
	security["name"] = style.Company
	held := portfolioHolding("sharetotal-account", "st-stock", 0, 60, 0)
	held["quantity"] = json.Number(s.Closing.String())
	held["institution_value"] = json.Number(s.Closing.Mul(decimal.NewFromInt(60)).String())
	for i, d := range s.Bank {
		b.reported = append(b.reported, map[string]any{
			"investment_transaction_id": fmt.Sprintf("bank-%d", i), "account_id": "sharetotal-account", "security_id": "st-stock",
			"date": d.Day.Format(time.DateOnly), "name": "Distribution", "type": "transfer", "subtype": "transfer",
			"quantity": d.Shares, "amount": 0, "price": 0, "fees": 0, "iso_currency_code": "USD",
		})
	}
	if bankFirst {
		b.shareBook = newShareBookOf(t, b.now, security, held, b.reported...)
	} else {
		b.shareBook = newShareBookOf(t, b.now, security, held)
	}
	return b
}

// read uploads the statement and has it read.
func (b *planBook) read(again bool) (*service.ImportJobView, error) {
	b.t.Helper()
	ctx, doc, consent := b.t.Context(), b.statement.Document(), b.now
	view, _, err := b.svc.StartStatementExtraction(ctx, b.uid, b.account.ID, 0, doc, &consent, "v1", again)
	if err != nil {
		return nil, err
	}
	if _, err := b.svc.CompleteExtraction(ctx, b.uid, view.ID, doc, b.extractor); err != nil {
		b.t.Fatal(err)
	}
	if view, err = b.svc.GetImportJob(ctx, b.uid, view.ID); err != nil {
		b.t.Fatal(err)
	}
	return view, nil
}

// asks fails when the preview needs anything from the owner.
func (b *planBook) asks(p *service.ImportResult) {
	b.t.Helper()
	if p.ErrorCount > 0 || p.ReviewCount > 0 {
		b.t.Errorf("preview has %d errors and %d rows to review", p.ErrorCount, p.ReviewCount)
	}
	for _, r := range p.Rows {
		if r.Status == service.ImportReviewRow || r.Status == service.ImportError || r.Early {
			b.t.Errorf("line %d (%s %s %s) is %s, early %t: %s", r.Line, r.Date.Format(time.DateOnly), r.Description, r.Amount, r.Status, r.Early, r.Error)
		}
	}
	for _, c := range p.Changes {
		if c.Blocked != "" {
			b.t.Errorf("opening of asset %d is blocked: %s", c.AssetID, c.Blocked)
		}
	}
	for _, a := range p.Assets {
		if a.NeedsConfirmation {
			b.t.Errorf("asks for the ticker of %s", a.Name)
		}
	}
	for _, h := range p.Positions {
		if h.Error != "" || h.Effect == nil || h.Effect.Kind != "" {
			b.t.Errorf("holding %s %s: error %q, effect %+v, changes %+v", h.Symbol, h.Quantity, h.Error, h.Effect, p.Changes)
		}
	}
	if len(p.Statement.Issues) > 0 {
		b.t.Errorf("issues = %+v", p.Statement.Issues)
	}
}

func (b *planBook) save(job int64, p *service.ImportResult) *service.ImportResult {
	b.t.Helper()
	res, err := b.svc.Reviewing(service.ImportReview{Version: p.Version}).CommitJob(b.t.Context(), b.uid, job, nil)
	if err != nil {
		b.t.Fatalf("save: %v", err)
	}
	return res
}

func (b *planBook) sync() {
	b.t.Helper()
	if err := b.f.sync(b.now); err != nil {
		b.t.Fatal(err)
	}
}

// settled checks that the account agrees with the statement and the bank.
func (b *planBook) settled(when string) {
	b.t.Helper()
	stock := b.stock.ID
	fold, err := b.transactions.FoldQuantity(b.t.Context(), b.uid, b.account.ID, stock)
	if err != nil || !fold.Equal(b.statement.Closing) {
		b.t.Errorf("%s: shares = %s, err %v, want %s", when, fold, err, b.statement.Closing)
	}
	for asset, d := range reconciliationDifferences(b.t, b.db, b.uid, b.account.ID) {
		if !d.IsZero() {
			b.t.Errorf("%s: asset %d differs by %s", when, asset, d)
		}
	}
	var waiting int64
	if err := b.db.Model(&model.SourceRecord{}).Where("account_id = ? AND current AND outcome = ?", b.account.ID, model.SourceReview).Count(&waiting).Error; err != nil || waiting > 0 {
		b.t.Errorf("%s: %d records wait for an answer, err %v", when, waiting, err)
	}
	// What a release day sold at once leaves nothing.
	for _, day := range b.statement.Bank[1:] {
		var left decimal.Decimal
		if err := b.db.Raw("SELECT COALESCE(SUM(amount),0) FROM transactions WHERE account_id=? AND asset_id=? AND deleted_at IS NULL AND transaction_date=?::date", b.account.ID, stock, day.Day).Scan(&left).Error; err != nil || !left.IsZero() {
			b.t.Errorf("%s: %s leaves %s shares, err %v", when, day.Day.Format(time.DateOnly), left, err)
		}
	}
}

func TestPlanStatementMeetsTheBank(t *testing.T) {
	for _, tc := range []struct {
		style  planstatement.Style
		ticker string // at the bank
	}{
		{planstatement.Northwind, "NWRB"},
		{planstatement.Halden, "HLDN"}, // the statement prints only the name
	} {
		for _, bankFirst := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, bank first %t", tc.style.Company, bankFirst), func(t *testing.T) {
				b := newPlanBook(t, tc.style, tc.ticker, bankFirst)
				before := b.state()
				view, err := b.read(false)
				if err != nil {
					t.Fatal(err)
				}
				b.asks(view.Preview)
				b.save(view.ID, view.Preview)
				if !bankFirst {
					b.settled("before the bank")
					b.f.setTransactions(b.reported...)
					b.sync()
				}
				b.settled("after both")
				b.sync()
				b.settled("after another sync")

				// The same file adds nothing.
				var dup *service.DuplicateStatementError
				if _, err := b.read(false); !errors.As(err, &dup) {
					t.Errorf("the same file again: %v, want it refused", err)
				}
				saved := b.state()
				again, err := b.read(true)
				if err != nil {
					t.Fatal(err)
				}
				if again.Preview.NewCount > 0 {
					t.Errorf("the same file again has %d new entries", again.Preview.NewCount)
				}
				b.asks(again.Preview)
				b.save(again.ID, again.Preview)
				if got := b.state(); got != saved {
					t.Errorf("the same file again changed the ledger from\n%s\nto\n%s", saved, got)
				}

				b.undo(again.ID)
				b.undo(view.ID)
				if bankFirst {
					if got := b.state(); got != before {
						t.Errorf("undo left\n%s\nwant\n%s", got, before)
					}
				}
			})
		}
	}
}
