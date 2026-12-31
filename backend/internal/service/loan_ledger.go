package service

import (
	"context"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// loanLedgerPart is one row of a loan payment's ledger group.
type loanLedgerPart struct {
	Part   string
	Amount decimal.Decimal
}

// loanLedgerSync describes how one payment's group is written.
type loanLedgerSync struct {
	// Ext is the statement the payment came from, when it was imported.
	Ext *ingestion.Extraction
	// EntrySource is stored on newly created rows ("manual", "pdf", ...).
	EntrySource string
	// Anchor is the principal transaction an import booked for the payment;
	// it becomes the receipt row.
	Anchor *model.Transaction
	// Period carries the breakdown of a payment that prints none itself: the
	// period of several unsplit payments, or this payment's share of one.
	Period *ingestion.LoanPeriod
	// ManualOwned moves updated rows onto the owner instead of an import.
	ManualOwned bool
}

// loanMortgageKind reports whether this loan is a mortgage (so its interest
// and escrow go to the Housing subcategories) and the bank category its
// payment is filed under.
func loanMortgageKind(ctx context.Context, db *gorm.DB, a *model.Account, ext *ingestion.Extraction) (bool, repository.BankCategory) {
	bank := loanBankCategory(a, ext)
	mortgage := bank.Detailed == "LOAN_PAYMENTS_MORTGAGE_PAYMENT"
	if !mortgage && accountTermsHaveEscrow(ctx, db, a.UserID, a.ID) {
		mortgage = true
		if bank.Detailed == "LOAN_PAYMENTS_OTHER_PAYMENT" {
			bank = repository.BankCategory{Primary: "LOAN_PAYMENTS", Detailed: "LOAN_PAYMENTS_MORTGAGE_PAYMENT", Confidence: "HIGH"}
		}
	}
	return mortgage, bank
}

// loanFeeCategory is the category BANK_FEES maps to in plaid_category_map.
func loanFeeCategory(f *Filer) int64 {
	if id := f.mapped["BANK_FEES|ATM_FEES"]; id != 0 {
		return id
	}
	return f.slugs["fees-and-charges"]
}

// loanPartDefaultCategory is the system category for a part of a payment.
func loanPartDefaultCategory(f *Filer, part string, mortgage bool) int64 {
	switch part {
	case model.LoanPartInterest:
		if mortgage {
			return f.slugs["mortgage-interest"]
		}
		return loanFeeCategory(f)
	case model.LoanPartEscrow:
		if mortgage {
			return f.slugs["escrow"]
		}
	case model.LoanPartFees:
		return loanFeeCategory(f)
	}
	return 0
}

// ownerLoanPartCategory returns the category the owner last chose by hand for
// rows of this part on the loan account. A legacy positive principal row
// counts for the receipt so upgrades keep the owner's choice.
func ownerLoanPartCategory(ctx context.Context, db *gorm.DB, userID, accountID int64, part string) *int64 {
	if db == nil {
		return nil
	}
	var id int64
	err := db.WithContext(ctx).Raw(`SELECT category_id FROM transactions
		WHERE user_id = ? AND account_id = ? AND kind = 'flow' AND amount <> 0
		  AND category_id IS NOT NULL AND categorization_method = 'manual' AND deleted_at IS NULL
		  AND (loan_payment_part = ? OR (? = 'receipt' AND loan_payment_part IS NULL AND amount > 0))
		ORDER BY transaction_date DESC, id DESC LIMIT 1`, userID, accountID, part, part).Scan(&id).Error
	if err != nil || id == 0 {
		return nil
	}
	return &id
}

func loanPartDescription(part string, mortgage bool) string {
	switch part {
	case model.LoanPartReceipt:
		return "Loan payment received"
	case model.LoanPartInterest:
		if mortgage {
			return "Mortgage interest"
		}
		return "Loan interest"
	case model.LoanPartEscrow:
		return "Escrow payment"
	default:
		return "Loan fees"
	}
}

// loanPaymentLedgerParts turns a payment (or a printed period breakdown) into
// the ledger rows of its group. The receipt is principal + interest + escrow +
// fees; unapplied money is left out. No part of zero becomes a row. The net of
// the rows is always the principal. found is false when the payment has no
// breakdown at all.
func loanPaymentLedgerParts(principal, interest, escrow, fees *decimal.Decimal, period *ingestion.LoanPeriod, hasBreakdown bool) ([]loanLedgerPart, bool) {
	if period != nil {
		principal, interest, escrow, fees = period.Principal, period.Interest, period.Escrow, period.Fees
		hasBreakdown = principal != nil || interest != nil || escrow != nil || fees != nil || period.Total != nil || period.Unapplied != nil
	}
	if !hasBreakdown && period == nil {
		return nil, false
	}
	p, i, e, f := decimalOrZero(principal), decimalOrZero(interest), decimalOrZero(escrow), decimalOrZero(fees)
	receipt := p.Add(i).Add(e).Add(f)
	var out []loanLedgerPart
	if !receipt.IsZero() {
		out = append(out, loanLedgerPart{Part: model.LoanPartReceipt, Amount: receipt})
	}
	for _, item := range []struct {
		part string
		v    decimal.Decimal
	}{
		{model.LoanPartInterest, i},
		{model.LoanPartEscrow, e},
		{model.LoanPartFees, f},
	} {
		if !item.v.IsZero() {
			out = append(out, loanLedgerPart{Part: item.part, Amount: item.v.Neg()})
		}
	}
	return out, true
}

// paymentLedgerParts is loanPaymentLedgerParts for a stored payment.
func paymentLedgerParts(p *model.LoanPayment, period *ingestion.LoanPeriod) ([]loanLedgerPart, bool) {
	if period != nil {
		return loanPaymentLedgerParts(nil, nil, nil, nil, period, true)
	}
	has := p.Principal != nil || p.Interest != nil || p.Escrow != nil || p.Fees != nil
	return loanPaymentLedgerParts(p.Principal, p.Interest, p.Escrow, p.Fees, nil, has)
}

func loanPartCategory(ctx context.Context, tx *gorm.DB, a *model.Account, f *Filer, part string, mortgage bool, isNewReceipt bool, bank repository.BankCategory) (int64, string) {
	if part == model.LoanPartReceipt {
		if isNewReceipt {
			return 0, "" // fileLoanPrincipal applies the receipt rules
		}
	}
	if owner := ownerLoanPartCategory(ctx, tx, a.UserID, a.ID, part); owner != nil {
		return *owner, MethodHistory
	}
	if id := loanPartDefaultCategory(f, part, mortgage); id != 0 {
		return id, MethodBank
	}
	if part == model.LoanPartInterest || part == model.LoanPartEscrow || part == model.LoanPartFees {
		return loanFeeCategory(f), MethodBank
	}
	return 0, ""
}

// syncLoanPaymentGroup writes, moves or removes the ledger rows of one loan
// payment so their net amount is always its principal. It creates a row for
// every non-zero part, reuses existing rows by part, keeps their categories
// (including the owner's manual changes), and removes rows whose part is gone.
// Rows created for an import stay unowned by the import job: undoing the import
// removes them through deleteLoanImport together with the payment. The import
// anchor (if any) keeps its job link and timestamp bookkeeping is handled by
// the caller.
func syncLoanPaymentGroup(ctx context.Context, tx *gorm.DB, a *model.Account, p *model.LoanPayment, opts loanLedgerSync) (created []model.Transaction, live []model.Transaction, err error) {
	if tx == nil || a == nil || p == nil {
		return nil, nil, nil
	}
	desired, _ := paymentLedgerParts(p, opts.Period)
	var existing []model.Transaction
	if err := tx.WithContext(ctx).Where("user_id = ? AND account_id = ? AND loan_payment_id = ? AND deleted_at IS NULL", a.UserID, a.ID, p.ID).
		Order("id ASC").Find(&existing).Error; err != nil {
		return nil, nil, err
	}
	if len(desired) == 0 {
		for i := range existing {
			if err := softDeleteLoanTransaction(tx, existing[i].ID, model.DeletedByUser); err != nil {
				return nil, nil, err
			}
		}
		return nil, nil, nil
	}
	if opts.Anchor != nil {
		// The anchor is becoming the receipt row.
		hasAnchor := false
		for i := range existing {
			if existing[i].ID == opts.Anchor.ID {
				hasAnchor = true
			}
		}
		if !hasAnchor {
			existing = append(existing, *opts.Anchor)
		}
	}
	byPart := map[string]*model.Transaction{}
	for i := range existing {
		row := &existing[i]
		part := ""
		if row.ID == anchorID(opts.Anchor) {
			part = model.LoanPartReceipt
		} else if row.LoanPaymentPart != nil {
			part = *row.LoanPaymentPart
		}
		if part == "" {
			continue
		}
		if _, ok := byPart[part]; !ok {
			byPart[part] = row
		}
	}
	filer, err := LoadFiler(ctx, tx, a.UserID, repository.ShownAccounts(a.UserID))
	if err != nil {
		return nil, nil, err
	}
	mortgage, bank := loanMortgageKind(ctx, tx, a, opts.Ext)
	source := opts.EntrySource
	if source == "" {
		source = "manual"
	}
	wanted := map[string]bool{}
	for _, d := range desired {
		wanted[d.Part] = true
		desc := loanPartDescription(d.Part, mortgage)
		row := byPart[d.Part]
		if row != nil {
			updates := map[string]any{
				"amount": d.Amount, "transaction_date": p.PaymentDate, "description": desc,
				"loan_payment_id": p.ID, "loan_payment_part": d.Part,
			}
			if opts.ManualOwned {
				updates["source"] = "manual"
				updates["import_job_id"] = nil
			}
			if opts.Anchor != nil && row.ID == opts.Anchor.ID && row.ImportJobID != nil && !opts.ManualOwned {
				// keep the anchor's import link
				delete(updates, "import_job_id")
			}
			if row.CategoryID == nil {
				if d.Part == model.LoanPartReceipt {
					tmp := model.Transaction{UserID: a.UserID, AccountID: a.ID, AssetID: a.PrimaryQuoteAssetID, Amount: d.Amount, TransactionDate: p.PaymentDate, Source: source}
					descCopy := desc
					tmp.Description = &descCopy
					fileLoanPrincipal(filer, &tmp, bank, ownerLoanPartCategory(ctx, tx, a.UserID, a.ID, model.LoanPartReceipt), priorLoanDefaultCategory(ctx, tx, a.UserID, a.ID))
					if tmp.CategoryID != nil {
						updates["category_id"] = *tmp.CategoryID
						updates["categorization_method"] = tmp.CategorizationMethod
						updates["categorization_rule_id"] = tmp.CategorizationRuleID
					}
				} else if id, method := loanPartCategory(ctx, tx, a, filer, d.Part, mortgage, false, bank); id != 0 {
					updates["category_id"] = id
					updates["categorization_method"] = method
				}
			}
			if err := tx.WithContext(ctx).Model(&model.Transaction{}).Where("id = ? AND user_id = ?", row.ID, a.UserID).Updates(updates).Error; err != nil {
				return nil, nil, err
			}
			var fresh model.Transaction
			if err := tx.WithContext(ctx).Where("id = ?", row.ID).First(&fresh).Error; err != nil {
				return nil, nil, err
			}
			live = append(live, fresh)
			continue
		}
		row = &model.Transaction{
			UserID: a.UserID, AccountID: a.ID, AssetID: a.PrimaryQuoteAssetID, Kind: model.KindFlow,
			Amount: d.Amount, TransactionDate: p.PaymentDate, Source: source,
			LoanPaymentID: &p.ID, LoanPaymentPart: new(d.Part),
		}
		descCopy := desc
		row.Description = &descCopy
		if d.Part == model.LoanPartReceipt {
			fileLoanPrincipal(filer, row, bank, ownerLoanPartCategory(ctx, tx, a.UserID, a.ID, model.LoanPartReceipt), priorLoanDefaultCategory(ctx, tx, a.UserID, a.ID))
			if row.CategoryID == nil {
				// No rule or default chose one: keep the receipt on the bank category.
				if mapped := filer.mapped[bank.Primary+"|"+bank.Detailed]; mapped != 0 {
					row.CategoryID, row.CategorizationMethod = new(mapped), new(MethodBank)
				}
			}
		} else if id, method := loanPartCategory(ctx, tx, a, filer, d.Part, mortgage, false, bank); id != 0 {
			row.CategoryID, row.CategorizationMethod = new(id), new(method)
		}
		if err := tx.WithContext(ctx).Create(row).Error; err != nil {
			return nil, nil, err
		}
		created = append(created, *row)
		live = append(live, *row)
	}
	for i := range existing {
		row := &existing[i]
		if row.LoanPaymentID == nil {
			continue // anchor not yet part of a live group; it is handled above
		}
		part := ""
		if row.ID == anchorID(opts.Anchor) {
			part = model.LoanPartReceipt
		} else if row.LoanPaymentPart != nil {
			part = *row.LoanPaymentPart
		}
		if part == "" || wanted[part] {
			continue
		}
		if err := softDeleteLoanTransaction(tx, row.ID, model.DeletedByUser); err != nil {
			return nil, nil, err
		}
	}
	return created, live, nil
}

func anchorID(a *model.Transaction) int64 {
	if a == nil {
		return 0
	}
	return a.ID
}

func softDeleteLoanTransaction(tx *gorm.DB, id int64, by string) error {
	return tx.Model(&model.Transaction{}).Where("id = ? AND deleted_at IS NULL", id).
		Updates(map[string]any{"deleted_at": time.Now().UTC(), "deleted_by": by}).Error
}

// loanDebtChargePart names the part of a negative loan row that adds interest
// or a fee to what is owed, from the statement's own wording. A draw or an
// advance is neither and stays unset.
func loanDebtChargePart(description string) string {
	text := strings.ToLower(description)
	has := func(words ...string) bool {
		for _, w := range words {
			if strings.Contains(text, w) {
				return true
			}
		}
		return false
	}
	switch {
	case has("interest"):
		return model.LoanPartInterest
	case has("fee", "fees", "charge", "charges", "penalty", "late"):
		return model.LoanPartFees
	default:
		return ""
	}
}

// fileLoanDebtCharge files a negative row that adds interest or a fee to the
// loan balance under the interest or fee category. The owner's earlier manual
// choice for the same part on this account wins.
func (s *TransactionService) fileLoanDebtCharge(ctx context.Context, filer *Filer, t *model.Transaction, part string, mortgage bool) bool {
	if part == "" {
		return false
	}
	t.LoanPaymentPart = new(part)
	if owner := s.ownerLoanPartCategoryCached(ctx, t.UserID, t.AccountID, part); owner != nil {
		t.CategoryID, t.CategorizationMethod, t.CategorizationRuleID = new(*owner), new(MethodHistory), nil
		return true
	}
	if id := loanPartDefaultCategory(filer, part, mortgage); id != 0 {
		t.CategoryID, t.CategorizationMethod, t.CategorizationRuleID = new(id), new(MethodBank), nil
		return true
	}
	return false
}

// loanGroup is the ledger rows of one payment, or of several unsplit
// statement payments whose split is known only together (#1247). The rows of a
// combined group point at its last payment.
type loanGroup struct {
	Members []model.LoanPayment
	Rows    []model.Transaction
}

// importedReceipt returns the group's receipt row when an import booked it.
func (g loanGroup) importedReceipt() *model.Transaction {
	for i, row := range g.Rows {
		if row.ImportJobID != nil && row.LoanPaymentPart != nil && *row.LoanPaymentPart == model.LoanPartReceipt {
			return &g.Rows[i]
		}
	}
	return nil
}

// amounts reads the breakdown back from the group's rows.
func (g loanGroup) amounts() loanAmounts {
	var out loanAmounts
	for _, row := range g.Rows {
		out[0] = out[0].Add(row.Amount) // the net is the principal
		switch *row.LoanPaymentPart {
		case model.LoanPartInterest:
			out[1] = out[1].Sub(row.Amount)
		case model.LoanPartEscrow:
			out[2] = out[2].Sub(row.Amount)
		case model.LoanPartFees:
			out[3] = out[3].Sub(row.Amount)
		}
	}
	return out
}

func (a loanAmounts) period() *ingestion.LoanPeriod {
	return &ingestion.LoanPeriod{Principal: &a[0], Interest: &a[1], Escrow: &a[2], Fees: &a[3]}
}

// latestLoanPayment returns the payment whose date (and id on a tie) is last.
func latestLoanPayment(members []model.LoanPayment) model.LoanPayment {
	last := members[0]
	for _, m := range members[1:] {
		if m.PaymentDate.After(last.PaymentDate) || (m.PaymentDate.Equal(last.PaymentDate) && m.ID > last.ID) {
			last = m
		}
	}
	return last
}

// loanGroupOf reads the ledger group a payment takes part in.
func loanGroupOf(ctx context.Context, tx *gorm.DB, p model.LoanPayment) (loanGroup, error) {
	if tx == nil {
		return loanGroup{}, nil
	}
	read := func(members []model.LoanPayment) (loanGroup, error) {
		g := loanGroup{Members: members}
		ids := make([]int64, 0, len(members))
		for _, m := range members {
			ids = append(ids, m.ID)
		}
		err := tx.WithContext(ctx).
			Where("user_id = ? AND account_id = ? AND loan_payment_id IN ? AND loan_payment_part IS NOT NULL AND deleted_at IS NULL", p.UserID, p.AccountID, ids).
			Order("id ASC").Find(&g.Rows).Error
		return g, err
	}
	if p.Source == "statement" && p.ImportJobID != nil && !modelPaymentHasBreakdown(p) {
		var members []model.LoanPayment
		if err := tx.WithContext(ctx).
			Where("user_id = ? AND account_id = ? AND source = 'statement' AND import_job_id = ? AND principal IS NULL AND interest IS NULL AND escrow IS NULL AND fees IS NULL",
				p.UserID, p.AccountID, *p.ImportJobID).
			Order("payment_date ASC, id ASC").Find(&members).Error; err != nil {
			return loanGroup{}, err
		}
		g, err := read(members)
		if err != nil {
			return loanGroup{}, err
		}
		together := len(g.Rows) > 0
		for _, row := range g.Rows {
			together = together && *row.LoanPaymentID == *g.Rows[0].LoanPaymentID
		}
		if together {
			return g, nil
		}
	}
	return read([]model.LoanPayment{p})
}

// takeLoanShare takes one payment out of its group and returns the part of the
// breakdown that is its own. Payments left in a combined group keep the rest,
// by their share of the payments, so the two always add up to the whole. The
// rows left are still as the import booked them, not an edit by the owner, so
// their updated_at stays and undoing the import still removes them.
func takeLoanShare(tx *gorm.DB, g loanGroup, paymentID int64) (*ingestion.LoanPeriod, error) {
	if tx == nil || len(g.Rows) == 0 {
		return nil, nil
	}
	whole := g.amounts()
	var rest []model.LoanPayment
	all, left := decimal.Zero, decimal.Zero
	for _, m := range g.Members {
		weight := decimalOrZero(m.Total)
		if weight.IsZero() {
			weight = decimal.NewFromInt(1)
		}
		all = all.Add(weight)
		if m.ID != paymentID {
			rest = append(rest, m)
			left = left.Add(weight)
		}
	}
	if len(rest) == 0 || all.IsZero() {
		return whole.period(), nil
	}
	var stay loanAmounts
	for i := range whole {
		stay[i] = whole[i].Mul(left).Div(all).Round(2)
	}
	parts, _ := loanPaymentLedgerParts(nil, nil, nil, nil, stay.period(), true)
	amounts := map[string]decimal.Decimal{}
	for _, part := range parts {
		amounts[part.Part] = part.Amount
	}
	last := latestLoanPayment(rest)
	for _, row := range g.Rows {
		amount := amounts[*row.LoanPaymentPart]
		if amount.IsZero() {
			if err := softDeleteLoanTransaction(tx, row.ID, model.DeletedByUser); err != nil {
				return nil, err
			}
			continue
		}
		if err := tx.Model(&model.Transaction{}).Where("id = ? AND user_id = ?", row.ID, row.UserID).UpdateColumns(map[string]any{
			"amount": amount, "transaction_date": last.PaymentDate, "loan_payment_id": last.ID,
		}).Error; err != nil {
			return nil, err
		}
	}
	return whole.minus(stay).period(), nil
}

// deleteLoanGroupTransactions soft-deletes every live ledger row of a payment.
func deleteLoanGroupTransactions(tx *gorm.DB, userID, accountID, paymentID int64, by string) ([]int64, error) {
	var assets []int64
	if err := tx.Model(&model.Transaction{}).Where("user_id = ? AND account_id = ? AND loan_payment_id = ? AND deleted_at IS NULL", userID, accountID, paymentID).
		Distinct().Pluck("asset_id", &assets).Error; err != nil {
		return nil, err
	}
	if err := tx.Model(&model.Transaction{}).Where("user_id = ? AND account_id = ? AND loan_payment_id = ? AND deleted_at IS NULL", userID, accountID, paymentID).
		Updates(map[string]any{"deleted_at": time.Now().UTC(), "deleted_by": by}).Error; err != nil {
		return nil, err
	}
	return assets, nil
}
