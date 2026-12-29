# ADR 0061: Loan terms, payment breakdowns and projections

## Status

Accepted for [#1242](https://github.com/gregwym/offbook/issues/1242). Extends the statement import of [ADR 0019](0019-ai-assisted-statement-import.md) and the closing-balance settlement of [ADR 0051](0051-statements-settle-balances.md). Splits, balances and undo stay those of [ADR 0033](0033-hourly-plaid-sync.md) / [ADR 0013](0013-position-based-account-model.md) / [ADR 0050](0050-one-undo.md). No earlier decision is replaced.

## Context

A loan account held only a negative balance and principal entries. The statement printed the interest rate, monthly payment, escrow, maturity, and how each payment split into principal, interest, escrow, fees and unapplied money, but Offbook read none of it. The preview could not show the terms or the payment breakdown, and the account page could not say when the loan would be paid off or how much interest was left.

## Decision

**Terms and payments are facts; the rest is computed.** Two new tables hold what a statement printed or the owner entered:

- `loan_terms` is one row for a statement or a hand-entered set of terms, with a null for every value not printed: effective day, rate, fixed/variable, next rate change, monthly principal and interest, escrow, maturity, interest-only end, loan date, original amount, credit limit and escrow balance. The terms on any day take the latest non-empty value of each field with an effective day on or before that day; a manual row wins a tie with a statement on the same day. The history lists only days where a value changed. Because the history is worked out from the rows, import order, re-imported older statements and undo do not change it. Future-dated rows are allowed so an ARM can be seen at an expected rate or payment.
- `loan_payments` is one row per payment the lender received, with the printed total and the parts principal, interest, escrow, fees and unapplied left null when not printed. Each row carries its import job and can link to the loan account's principal entry. Bank rows are not linked, split or changed.
- `accounts.secured_by_account_id` and the `property` account type are not part of this issue.

**The statement reader reads terms and payments in the existing extraction.** The optional `loan` block of the statement answer holds the terms and a payment list. It is parsed and validated by the same deterministic boundary as every other field: bad dates and amounts are left empty with a visible note, never guessed. Non-loan statements leave the block out. Mortgage insurance (PMI) printed on its own line is added to escrow in both the terms and each payment; it never reduces principal or enters the monthly principal and interest.

**The importer checks the payment list against the statement.** Parts that do not add up to the printed total keep the printed numbers and add a preview note. A positive principal entry that the payment list does not mention becomes a payment with only its date and principal. When the printed original amount and loan date are present and there is no credit limit, the original amount is recorded as a closing balance report on the loan date (negative), so the debt counts in net worth from the loan date through the existing balance settlement. Writing terms, payments and the report shares the import job's database transaction and undo; a byte-identical import already standing in the account writes none of them twice. Manual edits to a term make it manual and are kept by undo of the statement.

**Manual payments are ledger facts too.** A hand-entered payment with a positive principal books a positive flow entry on the loan account and refreshes its balance through the ordinary balance settlement; editing or deleting the manual payment keeps its entry in step. A hand-entered payment that matches an imported one by day and amounts is kept once when the statement arrives: the statement line links to the existing entry and adds no second payment row, principal entry or balance movement.

**Loan principal files like the bank payment of the same loan kind.** Every loan follows one rule: a principal row's default category is the category `plaid_category_map` already gives that kind of loan's bank payment — mortgage to Rent/Mortgage, car to Transportation, student to Education, other loans to Transfer. The loan kind is read from the statement and account wording; the existing category map is the only default table. The owner's rules and earlier category choice for that account's principal come first. Reports add no loan branch: the bank account pays the full amount and the loan account receives the principal in the same category, so the category total is the real cost (interest, escrow and fees) and a principal row is never income. In the transaction detail it is labelled a principal repayment instead of a refund.

**Projections are never stored.** From the ledger's current remaining principal and the next monthly due day (the statement's due date, moved forward to today), the service steps one month at a time: interest is the balance times the annual rate divided by twelve, rounded to the cent; principal is the payment minus interest. A rate change without a new printed payment recalculates the payment over the remaining months to maturity; a printed new payment replaces it; during an interest-only period principal is zero and after it the payment is recalculated over the remaining term; at maturity a remaining balance is paid as a balloon. A missing maturity date is worked out from balance, rate and payment and marked estimated. A line of credit with no fixed payment, a missing rate or payment, or a payment that does not cover interest returns the missing reason or a note immediately instead of looping. Extra monthly or one-time payments are a what-if calculation and write nothing.

## Alternatives

- *Store one current loan profile and overwrite it.* Re-importing old statements or undoing one would corrupt the present, and rate history would be lost.
- *Store projected schedules and remaining interest.* They depend on today's balance, rate and payments; every payment, rate change and undo would have to rewrite them.
- *Add loan type, repayment method, index, margin, cap and change-reason fields.* The stored terms already describe fixed, ARM, interest-only, balloon and line-of-credit loans; the extra fields would duplicate that or go unused.
- *Store an automatically inferred rate change.* A rate worked out from a payment is not a printed term; only an explicit row changes the rate, as with commercial software.

## Consequences

The loan account page reads one view: effective terms, term history and editable rows, payment breakdowns, the past balance curve from the ledger, the projected schedule grouped by year, and the extra-payment calculator. Terms and payments (including past months with no statement) can be added, edited and deleted; the manual-payment hint says the monthly payment is principal and interest only. Terms and payments are editable through the same records path as other records, so assistant reads/writes and undo follow the existing single change path. A balance-only household share cannot see them because no loan endpoint is part of the household views; hidden accounts stay hidden as in [ADR 0059](0059-hidden-accounts.md).

See `internal/service/loan_math.go`, `internal/service/loan_service.go`, `internal/service/loan_principal.go`, `internal/service/loan_model_test.go`, `internal/service/loan_supplement_test.go`, `internal/service/ai/loan_extraction_test.go` and the migration `000105_loan_terms_payments`.
