package service

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// ImportSummary is the small, stable view of a pending import that a list can
// show without sending its whole preview. State is reading, ready, needs_look
// or failed. The Ready rule below is the single definition shared by the
// statement list and its one-click save.
type ImportSummary struct {
	State          string `json:"state"`
	Reason         string `json:"reason,omitempty"`
	StatementDate  string `json:"statement_date,omitempty"`
	PeriodStart    string `json:"period_start,omitempty"`
	PeriodEnd      string `json:"period_end,omitempty"`
	NewCount       int    `json:"new_count"`
	ClosingBalance string `json:"closing_balance,omitempty"`
	Currency       string `json:"currency,omitempty"`
	// Differences are printed statement balances the ledger does not add up
	// to. They are a hint and never stop a statement from being Ready.
	Differences []StatementDifference `json:"differences,omitempty"`
}

// The two states of a preview that the batch rule gives it.
const (
	ImportStateReady     = "ready"
	ImportStateNeedsLook = "needs_look"
	ImportStateReading   = "reading"
	ImportStateFailed    = "failed"
)

// hintIssueCodes are notices that the statement's own totals already prove:
// they never make a statement need a look. Every other notice code is
// treated as something the owner should see first.
var hintIssueCodes = map[string]bool{
	"source_unverified":    true,
	"image_only":           true,
	"statement_note":       true,
	"repeats_left_out":     true,
	"repeats_unchecked":    true,
	"loan_payment_missing": true,
	"sold_without_money":   true,
}

// totalsProven is Ready rule 1: the file's own figures prove that every line
// was read. Reconciled alone is not enough: a statement that only prints its
// closing balance (or only counts or a running balance) can be reconciled with
// CheckTotals without any figure proving the rows. TotalsProveRows carries the
// stricter ingestion.RowsAddUp result (or the loan principal match).
func totalsProven(preview *ImportResult) bool {
	return preview != nil && preview.Reconciled != nil && *preview.Reconciled && preview.TotalsProveRows
}

// readiness applies the four Ready rules to one computed preview.
func readiness(preview *ImportResult, account *model.Account, accountCurrency string) (state, reason string) {
	if preview == nil {
		return ImportStateNeedsLook, "Open this file to review it."
	}
	issues := []ingestion.StatementIssue(nil)
	if preview.Statement != nil {
		issues = preview.Statement.Issues
	}
	// Rule 3: the statement belongs to the selected account.
	if preview.Statement != nil {
		if account != nil && preview.Statement.AccountLastFour != "" && account.LastFour != nil && strings.TrimSpace(*account.LastFour) != "" &&
			!strings.EqualFold(strings.TrimSpace(preview.Statement.AccountLastFour), strings.TrimSpace(*account.LastFour)) {
			return ImportStateNeedsLook, fmt.Sprintf("The statement ends in %s, but the selected account ends in %s.", preview.Statement.AccountLastFour, strings.TrimSpace(*account.LastFour))
		}
		if preview.Statement.Currency != "" && accountCurrency != "" && !strings.EqualFold(preview.Statement.Currency, accountCurrency) {
			return ImportStateNeedsLook, fmt.Sprintf("The statement is in %s, but the selected account uses %s.", preview.Statement.Currency, accountCurrency)
		}
	}
	for _, issue := range issues {
		if issue.Code == "account_mismatch" || issue.Code == "currency_mismatch" {
			if issue.Message != "" {
				return ImportStateNeedsLook, issue.Message
			}
		}
	}

	// Rule 1: the file's own numbers prove that every row was read. Notices
	// that only say a source line could not be checked character-for-character
	// are covered by the totals once they match. A source mismatch is covered
	// only then: without proven totals it still asks the owner to look.
	proven := totalsProven(preview)
	for _, issue := range issues {
		if hintIssueCodes[issue.Code] {
			continue
		}
		if proven && issue.Code == "source_mismatch" {
			continue
		}
		if issue.Code == "account_mismatch" || issue.Code == "currency_mismatch" {
			continue
		}
		if issue.Message != "" {
			return ImportStateNeedsLook, issue.Message
		}
		return ImportStateNeedsLook, "The reading has a check that needs a look."
	}
	if !totalsProven(preview) {
		if preview.Reconciled == nil {
			return ImportStateNeedsLook, "No statement total was found to check the rows against."
		}
		if preview.Reconciled != nil && *preview.Reconciled && !preview.TotalsProveRows {
			return ImportStateNeedsLook, "The statement doesn’t print a total that proves every row."
		}
		if preview.ReconcileDifference != "" {
			return ImportStateNeedsLook, fmt.Sprintf("Rows are %s off the statement total.", preview.ReconcileDifference)
		}
		return ImportStateNeedsLook, "The rows don't add up to the statement total."
	}

	// Rule 4: this statement only adds its own entries. It must not stop an
	// existing entry from counting or ask the owner to explain an old change.
	if preview.NotListed != nil {
		left := 0
		for _, e := range preview.NotListed.Entries {
			if e.LeaveOut {
				left++
			}
		}
		if left > 0 {
			noun := "entries"
			if left == 1 {
				noun = "entry"
			}
			return ImportStateNeedsLook, fmt.Sprintf("It would stop %d existing %s from counting.", left, noun)
		}
	}
	for _, change := range preview.Changes {
		if change.Blocked != "" {
			return ImportStateNeedsLook, "The statement conflicts with your starting balance."
		}
		if openAdjustments(change) > 0 {
			return ImportStateNeedsLook, "An old starting-balance adjustment needs your explanation."
		}
	}

	// Rule 2: no question waits for the owner and no row or holding would be
	// skipped or stuck. This mirrors frontend decisions.ts openDecisions, plus
	// rows and holdings that cannot be imported as they stand.
	for _, pos := range preview.Positions {
		if pos.Error != "" {
			return ImportStateNeedsLook, pos.Error
		}
	}
	for _, row := range preview.Rows {
		if row.Status == ImportError {
			if row.NeedsActivity {
				return ImportStateNeedsLook, fmt.Sprintf("Choose an activity for line %d.", row.Line)
			}
			if row.Error != "" {
				return ImportStateNeedsLook, row.Error
			}
			return ImportStateNeedsLook, fmt.Sprintf("Line %d can't be read and would be skipped.", row.Line)
		}
	}
	for _, row := range preview.Rows {
		if row.Status == ImportReviewRow && (row.Conflict || (len(row.Candidates) == 0 && !row.SameDay)) {
			if row.Error != "" {
				return ImportStateNeedsLook, row.Error
			}
			return ImportStateNeedsLook, fmt.Sprintf("Line %d can't be matched without your review.", row.Line)
		}
	}
	for _, a := range preview.AssetTypes {
		if a.Kind == "" {
			return ImportStateNeedsLook, fmt.Sprintf("Choose an asset type for %s.", a.Symbol)
		}
	}
	for _, a := range preview.Assets {
		if a.NeedsConfirmation {
			return ImportStateNeedsLook, fmt.Sprintf("Enter the ticker for %s.", a.Symbol)
		}
	}
	for _, o := range preview.Oversold {
		if !o.Settled {
			return ImportStateNeedsLook, fmt.Sprintf("%s would go below zero; say why.", o.Symbol)
		}
	}
	for _, row := range preview.Rows {
		if row.Status == ImportNew && row.CardCredit != nil && row.CardCredit.NeedsCategory {
			return ImportStateNeedsLook, fmt.Sprintf("Choose a category for the credit on line %d.", row.Line)
		}
	}
	blockedErrors := map[string]bool{}
	for _, c := range preview.Changes {
		if c.Blocked != "" {
			blockedErrors[c.Blocked] = true
		}
	}
	for _, row := range preview.Rows {
		if row.Status != ImportReviewRow {
			continue
		}
		if blockedErrors[row.Error] {
			continue // the blocked change above is the question
		}
		if row.Conflict || (len(row.Candidates) == 0 && !row.SameDay) {
			continue // reported as stuck above
		}
		if len(row.Together) > 0 && row.Together[0] != row.Line {
			continue // one answer settles the whole total
		}
		return ImportStateNeedsLook, fmt.Sprintf("Line %d needs your answer before importing.", row.Line)
	}
	return ImportStateReady, ""
}

func openAdjustments(change OpeningChange) int {
	n := 0
	for _, a := range change.Adjustments {
		if a.Reason != "Unchanged" {
			n++
		}
	}
	return n
}

// summaryForPreview builds the list summary and the Ready/Needs a look state.
func summaryForPreview(preview *ImportResult, account *model.Account, accountCurrency string) *ImportSummary {
	state, reason := readiness(preview, account, accountCurrency)
	out := &ImportSummary{State: state, Reason: reason, NewCount: preview.NewCount}
	if preview.ClosingBalance != nil {
		out.ClosingBalance = preview.ClosingBalance.Reported.String()
	}
	if preview.Balance != nil {
		out.Differences = preview.Balance.Differences
	}
	if preview.Statement != nil {
		st := preview.Statement
		out.PeriodStart = dateOnly(st.PeriodStart)
		out.PeriodEnd = dateOnly(st.PeriodEnd)
		out.StatementDate = dateOnly(st.ClosingDate)
		if out.StatementDate == "" {
			out.StatementDate = out.PeriodEnd
		}
		if out.Currency == "" {
			out.Currency = st.Currency
		}
	}
	if out.StatementDate == "" && preview.ClosingBalance != nil && !preview.ClosingBalance.AsOf.IsZero() {
		out.StatementDate = preview.ClosingBalance.AsOf.UTC().Format(time.DateOnly)
	}
	if out.Currency == "" {
		out.Currency = accountCurrency
	}
	if out.Currency == "" && account != nil {
		out.Currency = account.Currency
	}
	return out
}

func dateOnly(s string) string {
	t, err := time.Parse(time.DateOnly, strings.TrimSpace(s))
	if err != nil {
		return ""
	}
	return t.Format(time.DateOnly)
}

func openColumnsReason(c *OpenColumns) string {
	if c == nil {
		return "Choose its columns to read this CSV."
	}
	if len(c.Missing) == 1 && c.Missing[0] == "currency" {
		return "This CSV shows more than one currency, or another one than the account. Choose which currency its amounts are in."
	}
	if c.AIFailure != "" {
		return "AI didn’t name the CSV columns. Choose them from the rows in your file."
	}
	return "Choose the columns of this CSV to read it."
}

// accountCurrency resolves the currency a selected account uses from its quote
// asset when the account record is not hydrated.
func (s *TransactionService) accountCurrency(ctx context.Context, account *model.Account) string {
	if account == nil {
		return ""
	}
	if account.Currency != "" {
		return account.Currency
	}
	if s.assetRepo == nil {
		return ""
	}
	quote, err := s.assetRepo.GetByID(ctx, account.PrimaryQuoteAssetID)
	if err != nil || quote == nil {
		return ""
	}
	return quote.Symbol
}

// pendingStatementPeriod is the span of days a waiting statement covers.
type pendingStatementPeriod struct {
	start, end time.Time
}

func pendingStatementPeriods(jobs []model.IngestionJob) map[int64]pendingStatementPeriod {
	out := map[int64]pendingStatementPeriod{}
	for i := range jobs {
		job := &jobs[i]
		if job.Status != "extracted" || len(job.StatementMeta) == 0 {
			continue
		}
		var meta ingestion.StatementMetadata
		if json.Unmarshal(job.StatementMeta, &meta) != nil {
			continue
		}
		start, err := time.Parse(time.DateOnly, strings.TrimSpace(meta.PeriodStart))
		if err != nil {
			continue
		}
		endText := strings.TrimSpace(meta.PeriodEnd)
		if endText == "" {
			endText = strings.TrimSpace(meta.ClosingDate)
		}
		end, err := time.Parse(time.DateOnly, endText)
		if err != nil || end.Before(start) {
			continue
		}
		out[job.ID] = pendingStatementPeriod{start: dayTime(start), end: dayTime(end)}
	}
	return out
}

// coversDays reports whether every day from from to to is covered by the
// periods together, with no hole and no overlap needed.
func coversDays(periods []pendingStatementPeriod, from, to time.Time) bool {
	first, last := dayTime(from), dayTime(to)
	if first.After(last) || len(periods) == 0 {
		return false
	}
	sorted := slices.Clone(periods)
	slices.SortFunc(sorted, func(a, b pendingStatementPeriod) int { return a.start.Compare(b.start) })
	next := first
	for _, p := range sorted {
		if p.end.Before(next) {
			continue
		}
		if p.start.After(next) {
			return false
		}
		next = p.end.AddDate(0, 0, 1)
		if next.After(last) {
			return true
		}
	}
	return next.After(last)
}

// deferCoveredDifferences hides a missing-month difference while waiting
// statements of the account cover those days: saving them first will check it
// again. Differences with uncovered days stay as they are.
func deferCoveredDifferences(diffs []StatementDifference, periods map[int64]pendingStatementPeriod) {
	var waiting []pendingStatementPeriod
	for _, p := range periods {
		waiting = append(waiting, p)
	}
	for i := range diffs {
		d := &diffs[i]
		if d.MissingFrom == nil || d.MissingTo == nil {
			continue
		}
		if coversDays(waiting, *d.MissingFrom, *d.MissingTo) {
			d.Deferred = true
		}
	}
}
