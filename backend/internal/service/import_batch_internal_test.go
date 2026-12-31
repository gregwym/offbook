package service

import (
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

func boolPtr(v bool) *bool { return &v }

func readyPreview() *ImportResult {
	return &ImportResult{
		Source:          "pdf",
		NewCount:        2,
		Reconciled:      boolPtr(true),
		TotalsProveRows: true,
		Statement: &ingestion.StatementMetadata{
			AccountType: "checking", AccountLastFour: "4821", Currency: "USD",
			PeriodStart: "2026-10-17", PeriodEnd: "2026-11-16", ClosingDate: "2026-11-16",
			Summary: ingestion.StatementSummary{Opening: "100.00", Net: "-10.00", Closing: "90.00"},
		},
		Rows: []ImportRowResult{
			{Line: 1, Status: ImportNew, Amount: decimal.NewFromInt(-10)},
		},
		ClosingBalance: &BalancePreview{Reported: decimal.NewFromInt(-398500), AsOf: time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC)},
	}
}

func TestReadinessReadyAndSummary(t *testing.T) {
	account := &model.Account{LastFour: new("4821")}
	p := readyPreview()
	got := summaryForPreview(p, account, "USD")
	if got.State != ImportStateReady || got.Reason != "" {
		t.Fatalf("state=%q reason=%q, want ready", got.State, got.Reason)
	}
	if got.StatementDate != "2026-11-16" || got.PeriodStart != "2026-10-17" || got.PeriodEnd != "2026-11-16" {
		t.Fatalf("dates = %+v", got)
	}
	if got.NewCount != 2 || got.ClosingBalance != "-398500" || got.Currency != "USD" {
		t.Fatalf("summary = %+v", got)
	}
}

func TestReadinessNeedsLookReasons(t *testing.T) {
	account := &model.Account{LastFour: new("4821")}
	cases := []struct {
		name       string
		edit       func(*ImportResult)
		account    *model.Account
		currency   string
		wantReason string
	}{
		{"no total", func(p *ImportResult) { p.Reconciled = nil }, account, "USD", "No statement total"},
		{"only closing balance printed", func(p *ImportResult) { p.TotalsProveRows = false }, account, "USD", "proves every row"},
		{"unreadable holding", func(p *ImportResult) {
			p.Positions = []PositionPreview{{Line: 2, Symbol: "ACME", Error: "The statement prints no ticker for Acme Fund"}}
		}, account, "USD", "no ticker"},
		{"loan field unreadable", func(p *ImportResult) {
			p.Statement.Issues = []ingestion.StatementIssue{{Code: "loan_unreadable", Message: "A payment's escrow could not be read."}}
		}, account, "USD", "escrow could not be read"},
		{"rows off by 12", func(p *ImportResult) {
			p.Reconciled = boolPtr(false)
			p.Statement.Issues = []ingestion.StatementIssue{{Code: "unbalanced", Message: "The rows add up to 88, but the statement lists a net change of 100: a difference of -12."}}
		}, account, "USD", "12"},
		{"loan reconcile difference", func(p *ImportResult) {
			p.Reconciled = boolPtr(false)
			p.ReconcileDifference = "12.00"
		}, account, "USD", "12.00"},
		{"wrong last four", func(p *ImportResult) { p.Statement.AccountLastFour = "9999" }, account, "USD", "ends in 4821"},
		{"wrong currency", func(p *ImportResult) { p.Statement.Currency = "EUR" }, account, "USD", "selected account uses USD"},
		{"page not fully read", func(p *ImportResult) {
			p.Statement.Issues = []ingestion.StatementIssue{{Code: "page_missing", Message: "Page 2 is missing from the extraction."}}
		}, account, "USD", "Page 2 is missing"},
		{"incomplete page", func(p *ImportResult) {
			p.Statement.Issues = []ingestion.StatementIssue{{Code: "incomplete", Message: "Page 1 could not be read completely."}}
		}, account, "USD", "could not be read completely"},
		{"leaves out an existing entry", func(p *ImportResult) {
			p.NotListed = &StatementReview{Entries: []UnlistedEntry{{ID: 1, LeaveOut: true}}}
		}, account, "USD", "stop 1 existing entry"},
		{"blocked opening change", func(p *ImportResult) {
			p.Changes = []OpeningChange{{Blocked: "Conflicting opening dates or values"}}
		}, account, "USD", "starting balance"},
		{"old adjustment", func(p *ImportResult) {
			p.Changes = []OpeningChange{{Adjustments: []AdjustmentChange{{Reason: "Old bank report"}}}}
		}, account, "USD", "adjustment"},
		{"skipped row", func(p *ImportResult) {
			p.ErrorCount = 1
			p.Rows = append(p.Rows, ImportRowResult{Line: 2, Status: ImportError, Error: "unparseable date"})
		}, account, "USD", "unparseable date"},
		{"activity needed", func(p *ImportResult) {
			p.Rows = append(p.Rows, ImportRowResult{Line: 2, Status: ImportError, NeedsActivity: true})
		}, account, "USD", "activity"},
		{"stuck review row", func(p *ImportResult) {
			p.Rows = append(p.Rows, ImportRowResult{Line: 2, Status: ImportReviewRow, Conflict: true, Error: "Conflicting transaction ID."})
		}, account, "USD", "Conflicting"},
		{"asked review row", func(p *ImportResult) {
			p.Rows = append(p.Rows, ImportRowResult{Line: 2, Status: ImportReviewRow, Candidates: []Candidate{{ID: 1}}})
		}, account, "USD", "Line 2 needs your answer"},
		{"asset type needed", func(p *ImportResult) {
			p.AssetTypes = []AssetTypePreview{{Symbol: "ACME"}}
		}, account, "USD", "asset type for ACME"},
		{"asset confirmation needed", func(p *ImportResult) {
			p.Assets = []ImportAssetPreview{{Symbol: "ACME", NeedsConfirmation: true}}
		}, account, "USD", "ticker for ACME"},
		{"oversold", func(p *ImportResult) {
			p.Oversold = []Oversold{{Symbol: "ACME"}}
		}, account, "USD", "below zero"},
		{"card credit category needed", func(p *ImportResult) {
			p.Rows = append(p.Rows, ImportRowResult{Line: 2, Status: ImportNew, CardCredit: &CardCreditInfo{NeedsCategory: true}})
		}, account, "USD", "category"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := readyPreview()
			if tc.edit != nil {
				tc.edit(p)
			}
			state, reason := readiness(p, tc.account, tc.currency)
			if state != ImportStateNeedsLook {
				t.Fatalf("state = %q reason=%q, want needs_look", state, reason)
			}
			if !strings.Contains(reason, tc.wantReason) {
				t.Fatalf("reason = %q, want %q", reason, tc.wantReason)
			}
		})
	}
}

func TestReadinessIgnoresHintsWhenTotalsProveRows(t *testing.T) {
	account := &model.Account{LastFour: new("4821")}
	for _, code := range []string{"source_unverified", "source_mismatch", "image_only", "statement_note", "repeats_left_out", "repeats_unchecked", "loan_payment_missing", "sold_without_money"} {
		p := readyPreview()
		p.Statement.Issues = []ingestion.StatementIssue{{Code: code, Message: "AI note"}}
		if state, reason := readiness(p, account, "USD"); state != ImportStateReady {
			t.Errorf("hint %s made state=%q reason=%q, want ready", code, state, reason)
		}
	}
}

func TestOpenColumnsReason(t *testing.T) {
	got := openColumnsReason(&OpenColumns{UnmappableError: &ingestion.UnmappableError{Missing: []string{"currency"}}})
	if !strings.Contains(got, "currency") {
		t.Fatalf("reason = %q", got)
	}
}

// A source mismatch is only a hint once the totals prove every row; without
// them it still asks the owner to look. A date that does not match the source
// line always asks for a look, even when the totals fit.
func TestReadinessSourceMismatchAndDate(t *testing.T) {
	account := &model.Account{LastFour: new("4821")}
	unproven := readyPreview()
	unproven.TotalsProveRows = false
	unproven.Statement.Issues = []ingestion.StatementIssue{{Code: "source_mismatch", Message: "Line 1: amount was not found on a source line."}}
	if state, reason := readiness(unproven, account, "USD"); state != ImportStateNeedsLook || !strings.Contains(reason, "amount was not found") {
		t.Fatalf("unproven mismatch = %q / %q, want needs look naming the amount", state, reason)
	}
	dated := readyPreview()
	dated.Statement.Issues = []ingestion.StatementIssue{{Code: "source_date_mismatch", Message: "Line 1: the printed date is neither the transaction date nor the posting date."}}
	if state, reason := readiness(dated, account, "USD"); state != ImportStateNeedsLook || !strings.Contains(reason, "printed date") {
		t.Fatalf("proven date mismatch = %q / %q, want needs look naming the date", state, reason)
	}
}

// Direction is not proven by totals that accept the opposite overall sign;
// an opposite-direction notice keeps the statement waiting for a look.
func TestReadinessOppositeDirectionNeedsLook(t *testing.T) {
	account := &model.Account{LastFour: new("4821")}
	p := readyPreview()
	p.Statement.AccountType = "credit_card"
	p.Statement.Issues = []ingestion.StatementIssue{{Code: "source_direction_mismatch", Message: "Line 1: the amount direction does not match the statement line."}}
	if state, reason := readiness(p, account, "USD"); state != ImportStateNeedsLook || !strings.Contains(reason, "direction") {
		t.Fatalf("opposite direction = %q / %q, want needs look naming the direction", state, reason)
	}
}

// Overlay: an investment statement whose cash totals fit but whose holdings
// are not checked is still not Ready, even when the source mismatch would be
// a hint for a cash account.
func TestReadinessInvestmentHoldingsNotProven(t *testing.T) {
	account := &model.Account{LastFour: new("4821")}
	p := readyPreview()
	p.Statement.AccountType = "investment"
	p.Statement.Issues = []ingestion.StatementIssue{{Code: "source_mismatch", Message: "Line 1: amount was not found on a source line."}}
	p.Reconciled = nil
	p.TotalsProveRows = true
	if state, reason := readiness(p, account, "USD"); state != ImportStateNeedsLook || reason == "" {
		t.Fatalf("investment without holdings proof = %q / %q, want needs look", state, reason)
	}
}

// Overlay: a statement that only prints its closing balance is not proven, so
// a source mismatch still shows instead of being treated as a hint.
func TestReadinessClosingOnlyKeepsSourceMismatch(t *testing.T) {
	account := &model.Account{LastFour: new("4821")}
	p := readyPreview()
	p.TotalsProveRows = false
	p.Statement.Issues = []ingestion.StatementIssue{{Code: "source_mismatch", Message: "Line 1: amount was not found on a source line."}}
	if state, reason := readiness(p, account, "USD"); state != ImportStateNeedsLook || !strings.Contains(reason, "amount was not found") {
		t.Fatalf("closing-only with mismatch = %q / %q, want needs look naming the amount", state, reason)
	}
}

func TestReadinessCreditCardAndBrokerageStatements(t *testing.T) {
	account := &model.Account{LastFour: new("4821")}
	card := func(opening, closing, day string) *ImportResult {
		return &ImportResult{
			Source: "pdf", NewCount: 2, Reconciled: boolPtr(true), TotalsProveRows: true,
			Statement: &ingestion.StatementMetadata{
				AccountType: "credit_card", AccountLastFour: "4821", Currency: "USD",
				PeriodStart: "2026-04-17", PeriodEnd: day, ClosingDate: day,
				Summary: ingestion.StatementSummary{Opening: opening, Net: "-12.00", Closing: closing},
			},
			ClosingBalance: &BalancePreview{Reported: decimal.RequireFromString(closing), AsOf: time.Date(2026, 5, 16, 0, 0, 0, 0, time.UTC)},
			Rows:           []ImportRowResult{{Line: 1, Status: ImportNew, Amount: decimal.NewFromInt(-12)}},
		}
	}
	// Three card statements: two match and add only their own rows.
	for i := 0; i < 2; i++ {
		if state, reason := readiness(card("100.00", "88.00", "2026-05-16"), account, "USD"); state != ImportStateReady {
			t.Fatalf("card %d state=%q reason=%q, want ready", i, state, reason)
		}
	}
	// The third would stop an existing entry from counting.
	leaving := card("100.00", "88.00", "2026-06-16")
	leaving.NotListed = &StatementReview{Verified: true, Entries: []UnlistedEntry{{ID: 7, LeaveOut: true}}}
	if state, reason := readiness(leaving, account, "USD"); state != ImportStateNeedsLook || !strings.Contains(reason, "stop 1 existing entry") {
		t.Fatalf("card leaving entry out = %q / %q", state, reason)
	}
	// Two brokerage statements: one adds holdings with every decision settled,
	// the other asks for an asset kind.
	brokerage := func() *ImportResult {
		return &ImportResult{
			Source: "pdf", NewCount: 3, Reconciled: boolPtr(true), TotalsProveRows: true,
			Statement: &ingestion.StatementMetadata{
				AccountType: "brokerage", AccountLastFour: "4821", Currency: "USD",
				PeriodStart: "2026-04-17", PeriodEnd: "2026-05-16", ClosingDate: "2026-05-16",
			},
			ClosingBalance: &BalancePreview{Reported: decimal.NewFromInt(5000), AsOf: time.Date(2026, 5, 16, 0, 0, 0, 0, time.UTC)},
			Checks:         []ingestion.AssetCheck{{Asset: "VTI", State: ingestion.AssetMatched, Rows: 1}},
			AssetTypes:     []AssetTypePreview{{Symbol: "VTI", Kind: "fund"}},
			Assets:         []ImportAssetPreview{{Symbol: "VTI", NeedsConfirmation: false}},
			Rows:           []ImportRowResult{{Line: 1, Status: ImportNew, Amount: decimal.NewFromInt(-100)}},
		}
	}
	if state, reason := readiness(brokerage(), account, "USD"); state != ImportStateReady {
		t.Fatalf("brokerage ready = %q / %q", state, reason)
	}
	asking := brokerage()
	asking.AssetTypes = []AssetTypePreview{{Symbol: "NEW"}}
	if state, reason := readiness(asking, account, "USD"); state != ImportStateNeedsLook || !strings.Contains(reason, "asset type") {
		t.Fatalf("brokerage asking = %q / %q", state, reason)
	}
}
