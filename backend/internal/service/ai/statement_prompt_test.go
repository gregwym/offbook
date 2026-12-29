package ai

import (
	"strings"
	"testing"
)

// Acceptance 6/7 and the loan rule: the prompt names loan accounts and keeps
// the principal-only rule that was checked against the real model.
func TestStatementPrompt_LoanAccountsAndPrincipalRule(t *testing.T) {
	for _, want := range []string{
		`"account_type":"checking|savings|credit_card|loan|brokerage|other"`,
		"Loans, such as a mortgage: the account is the principal still owed, and closing_balance is that principal, negative. " +
			"Money held in escrow, an amount due and a payoff figure are not balances of it. " +
			"A row is only what changes the principal: the principal part of a payment and an extra principal payment are positive; " +
			"a new advance, or interest or a fee that the document adds to the principal, is negative. " +
			"The interest, escrow and fee parts of a payment, money paid out of escrow, and fees billed but not added to the principal are no rows. " +
			"When the document does not print how much of a payment went to principal, list no row for that payment and say so in notes; " +
			"never use the whole payment or work the part out.",
	} {
		if !strings.Contains(statementSystemPrompt, want) {
			t.Errorf("statement prompt is missing %q", want)
		}
	}
}

// What the model could not list (for example a loan payment without a printed
// principal split) stays visible in the preview's notes instead of vanishing.
func TestReadStatement_ModelNotesAppearInIssues(t *testing.T) {
	const note = "The payment of 1,500.00 does not print how much went to principal, so no payment row is listed."
	ext := readAnswer(t, `{"statement":{"account_type":"loan","currency":"USD","page_count":1},
		"pages":[{"page":1,"kind":"summary","rows_count":0,"complete":true}],
		"rows":[],"closing_balance":"-120000.00","statement_date":"2026-05-31",
		"notes":"`+note+`"}`)
	found := false
	for _, issue := range ext.Statement.Issues {
		if issue.Message == note {
			found = true
		}
	}
	if !found {
		t.Fatalf("issues = %+v, want the model note %q", ext.Statement.Issues, note)
	}
}
