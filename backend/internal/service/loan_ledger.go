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
	// Period carries a printed period breakdown for several unsplit payments.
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
	desired, hasBreakdown := paymentLedgerParts(p, opts.Period)
	var existing []model.Transaction
	if err := tx.WithContext(ctx).Where("user_id = ? AND account_id = ? AND loan_payment_id = ? AND deleted_at IS NULL", a.UserID, a.ID, p.ID).
		Order("id ASC").Find(&existing).Error; err != nil {
		return nil, nil, err
	}
	if len(desired) == 0 {
		if !hasBreakdown && opts.Period == nil && len(existing) > 0 {
			return nil, existing, nil // combined group of unsplit payments stays as it is
		}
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
func fileLoanDebtCharge(ctx context.Context, db *gorm.DB, filer *Filer, t *model.Transaction, part string, mortgage bool) bool {
	if part == "" {
		return false
	}
	t.LoanPaymentPart = new(part)
	if owner := ownerLoanPartCategory(ctx, db, t.UserID, t.AccountID, part); owner != nil {
		t.CategoryID, t.CategorizationMethod, t.CategorizationRuleID = new(*owner), new(MethodHistory), nil
		return true
	}
	if id := loanPartDefaultCategory(filer, part, mortgage); id != 0 {
		t.CategoryID, t.CategorizationMethod, t.CategorizationRuleID = new(id), new(MethodBank), nil
		return true
	}
	return false
}

// combinedLoanGroup is a group of ledger rows shared by several unsplit
// statement payments from one import. The rows point at the last payment,
// and every unsplit statement payment of that import is a member (#1247).
type combinedLoanGroup struct {
	Members []model.LoanPayment
	Rep     model.LoanPayment
	Rows    []model.Transaction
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

// combinedLoanGroupForPayment finds the combined ledger group a payment takes
// part in. A single payment with its own breakdown is not a combined group.
func combinedLoanGroupForPayment(ctx context.Context, tx *gorm.DB, a *model.Account, p *model.LoanPayment) (*combinedLoanGroup, error) {
	if tx == nil || a == nil || p == nil || p.Source != "statement" || modelPaymentHasBreakdown(*p) || p.ImportJobID == nil {
		return nil, nil
	}
	var members []model.LoanPayment
	if err := tx.WithContext(ctx).
		Where("user_id = ? AND account_id = ? AND source = ? AND import_job_id = ? AND principal IS NULL AND interest IS NULL AND escrow IS NULL AND fees IS NULL",
			a.UserID, a.ID, "statement", *p.ImportJobID).
		Order("payment_date ASC, id ASC").Find(&members).Error; err != nil {
		return nil, err
	}
	found := false
	ids := make([]int64, 0, len(members))
	for _, m := range members {
		ids = append(ids, m.ID)
		if m.ID == p.ID {
			found = true
		}
	}
	if !found || len(members) == 0 {
		return nil, nil
	}
	var rows []model.Transaction
	if err := tx.WithContext(ctx).
		Where("user_id = ? AND account_id = ? AND deleted_at IS NULL AND loan_payment_id IN ? AND loan_payment_part IS NOT NULL", a.UserID, a.ID, ids).
		Order("id ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 || rows[0].LoanPaymentID == nil {
		return nil, nil
	}
	repID := *rows[0].LoanPaymentID
	for _, row := range rows[1:] {
		if row.LoanPaymentID == nil || *row.LoanPaymentID != repID {
			return nil, nil
		}
	}
	for _, m := range members {
		if m.ID == repID {
			return &combinedLoanGroup{Members: members, Rep: m, Rows: rows}, nil
		}
	}
	return nil, nil
}

// rebalanceLoanGroup moves the rows of a combined group onto the remaining
// members and scales each part by their share of the payments, so deleting or
// editing one payment leaves the ledger matching the payments still listed.
func rebalanceLoanGroup(tx *gorm.DB, a *model.Account, old []model.LoanPayment, remaining []model.LoanPayment, oldRows []model.Transaction) ([]int64, error) {
	if len(old) == 0 || len(remaining) == 0 || len(oldRows) == 0 {
		return nil, nil
	}
	weight := func(p model.LoanPayment) decimal.Decimal {
		if p.Total != nil && !p.Total.IsZero() {
			return *p.Total
		}
		return decimal.NewFromInt(1)
	}
	oldWeight := decimal.Zero
	for _, m := range old {
		oldWeight = oldWeight.Add(weight(m))
	}
	newWeight := decimal.Zero
	for _, m := range remaining {
		newWeight = newWeight.Add(weight(m))
	}
	if oldWeight.IsZero() {
		return nil, nil
	}
	rep := latestLoanPayment(remaining)
	var assets []int64
	addAsset := func(id int64) {
		for _, have := range assets {
			if have == id {
				return
			}
		}
		assets = append(assets, id)
	}
	for _, row := range oldRows {
		amount := row.Amount.Mul(newWeight).Div(oldWeight)
		if amount.IsZero() {
			if err := softDeleteLoanTransaction(tx, row.ID, model.DeletedByUser); err != nil {
				return nil, err
			}
			continue
		}
		updates := map[string]any{
			"amount": amount, "transaction_date": rep.PaymentDate,
			"loan_payment_id": rep.ID,
		}
		if err := tx.Model(&model.Transaction{}).Where("id = ? AND user_id = ?", row.ID, a.UserID).Updates(updates).Error; err != nil {
			return nil, err
		}
		addAsset(row.AssetID)
	}
	return assets, nil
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
