package service

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

// LoanService reads and changes loan terms and payments. Everything on a loan
// page except the rows themselves is worked out here and never stored.
type LoanService struct {
	db       *gorm.DB
	accounts repository.AccountRepository
	now      func() time.Time
}

func NewLoanService(db *gorm.DB, accounts repository.AccountRepository) *LoanService {
	return &LoanService{db: db, accounts: accounts, now: func() time.Time { return time.Now().UTC() }}
}

func inputDate(text string) (*time.Time, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, nil
	}
	t, err := time.Parse(time.DateOnly, text)
	if err != nil {
		return nil, NewInputError("dates must be YYYY-MM-DD")
	}
	return &t, nil
}

func dateString(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := t.Format(time.DateOnly)
	return &s
}

func dateValue(t time.Time) string { return t.Format(time.DateOnly) }

// LoanTermData is one row as the API and MCP speak it. Dates are YYYY-MM-DD.
type LoanTermData struct {
	ID                   int64            `json:"id,omitempty"`
	EffectiveOn          string           `json:"effective_on"`
	Rate                 *decimal.Decimal `json:"rate,omitempty"`
	RateType             string           `json:"rate_type,omitempty"`
	RateChangesOn        *string          `json:"rate_changes_on,omitempty"`
	PrincipalAndInterest *decimal.Decimal `json:"principal_and_interest,omitempty"`
	Escrow               *decimal.Decimal `json:"escrow,omitempty"`
	MaturesOn            *string          `json:"matures_on,omitempty"`
	InterestOnlyUntil    *string          `json:"interest_only_until,omitempty"`
	OpenedOn             *string          `json:"opened_on,omitempty"`
	OriginalAmount       *decimal.Decimal `json:"original_amount,omitempty"`
	CreditLimit          *decimal.Decimal `json:"credit_limit,omitempty"`
	EscrowBalance        *decimal.Decimal `json:"escrow_balance,omitempty"`
	Source               string           `json:"source,omitempty"`
	ImportJobID          *int64           `json:"import_job_id,omitempty"`
}

// LoanPaymentData is one payment as the API and MCP speak it.
type LoanPaymentData struct {
	ID                     int64            `json:"id,omitempty"`
	Date                   string           `json:"date"`
	Total                  *decimal.Decimal `json:"total,omitempty"`
	Principal              *decimal.Decimal `json:"principal,omitempty"`
	Interest               *decimal.Decimal `json:"interest,omitempty"`
	Escrow                 *decimal.Decimal `json:"escrow,omitempty"`
	Fees                   *decimal.Decimal `json:"fees,omitempty"`
	Unapplied              *decimal.Decimal `json:"unapplied,omitempty"`
	Source                 string           `json:"source,omitempty"`
	ImportJobID            *int64           `json:"import_job_id,omitempty"`
	PrincipalTransactionID *int64           `json:"principal_transaction_id,omitempty"`
}

type loanTermDayJSON struct {
	EffectiveOn string            `json:"effective_on"`
	Terms       loanTermPartsJSON `json:"terms"`
	Changed     []string          `json:"changed,omitempty"`
	Source      string            `json:"source,omitempty"`
	ID          int64             `json:"id,omitempty"`
}

type loanTermPartsJSON struct {
	Rate                 *decimal.Decimal `json:"rate,omitempty"`
	RateType             string           `json:"rate_type,omitempty"`
	RateChangesOn        *string          `json:"rate_changes_on,omitempty"`
	PrincipalAndInterest *decimal.Decimal `json:"principal_and_interest,omitempty"`
	Escrow               *decimal.Decimal `json:"escrow,omitempty"`
	MaturesOn            *string          `json:"matures_on,omitempty"`
	InterestOnlyUntil    *string          `json:"interest_only_until,omitempty"`
	OpenedOn             *string          `json:"opened_on,omitempty"`
	OriginalAmount       *decimal.Decimal `json:"original_amount,omitempty"`
	CreditLimit          *decimal.Decimal `json:"credit_limit,omitempty"`
	EscrowBalance        *decimal.Decimal `json:"escrow_balance,omitempty"`
}

func loanPartsJSON(p LoanTermParts) loanTermPartsJSON {
	return loanTermPartsJSON{
		Rate: p.Rate, RateType: p.RateType, RateChangesOn: dateString(p.RateChangesOn),
		PrincipalAndInterest: p.PrincipalAndInterest, Escrow: p.Escrow,
		MaturesOn: dateString(p.MaturesOn), InterestOnlyUntil: dateString(p.InterestOnlyUntil),
		OpenedOn: dateString(p.OpenedOn), OriginalAmount: p.OriginalAmount,
		CreditLimit: p.CreditLimit, EscrowBalance: p.EscrowBalance,
	}
}

func termData(t model.LoanTerm) LoanTermData {
	return LoanTermData{
		ID: t.ID, EffectiveOn: dateValue(t.EffectiveOn), Rate: t.Rate, RateType: ptrString(t.RateType),
		RateChangesOn: dateString(t.RateChangesOn), PrincipalAndInterest: t.PrincipalAndInterest,
		Escrow: t.Escrow, MaturesOn: dateString(t.MaturesOn), InterestOnlyUntil: dateString(t.InterestOnlyUntil),
		OpenedOn: dateString(t.OpenedOn), OriginalAmount: t.OriginalAmount, CreditLimit: t.CreditLimit,
		EscrowBalance: t.EscrowBalance, Source: t.Source, ImportJobID: t.ImportJobID,
	}
}

func paymentData(p model.LoanPayment) LoanPaymentData {
	return LoanPaymentData{
		ID: p.ID, Date: dateValue(p.PaymentDate), Total: p.Total, Principal: p.Principal,
		Interest: p.Interest, Escrow: p.Escrow, Fees: p.Fees, Unapplied: p.Unapplied,
		Source: p.Source, ImportJobID: p.ImportJobID, PrincipalTransactionID: p.PrincipalTransactionID,
	}
}

func ptrString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// LoanBalancePoint is the remaining principal (positive) at the end of a day.
type LoanBalancePoint struct {
	Date      string          `json:"date"`
	Principal decimal.Decimal `json:"principal"`
}

// LoanView is everything the loan page shows.
type LoanView struct {
	AccountID      int64              `json:"account_id"`
	Currency       string             `json:"currency"`
	AsOf           string             `json:"as_of"`
	Balance        decimal.Decimal    `json:"balance"`
	Principal      decimal.Decimal    `json:"principal"`
	CurrentTerms   loanTermPartsJSON  `json:"current_terms"`
	NextPaymentOn  *string            `json:"next_payment_on,omitempty"`
	TermsHistory   []loanTermDayJSON  `json:"terms_history"`
	TermRows       []LoanTermData     `json:"term_rows"`
	Payments       []LoanPaymentData  `json:"payments"`
	Projection     LoanProjection     `json:"projection"`
	BalanceHistory []LoanBalancePoint `json:"balance_history"`
}

func (s *LoanService) loanAccount(ctx context.Context, userID, accountID int64) (*model.Account, string, error) {
	a, err := s.accounts.GetByID(ctx, userID, accountID)
	if errors.Is(err, repository.ErrNotFound) {
		return nil, "", ErrAccountNotFound
	}
	if err != nil {
		return nil, "", err
	}
	if a.AccountType != "loan" {
		return nil, "", ErrInvalidAccount
	}
	var symbol string
	if a.PrimaryQuoteAssetID != 0 {
		_ = s.db.WithContext(ctx).Table("assets").Where("id = ?", a.PrimaryQuoteAssetID).Pluck("symbol", &symbol).Error
	}
	return a, symbol, nil
}

func (s *LoanService) loadLoanRows(ctx context.Context, userID, accountID int64) ([]model.LoanTerm, []model.LoanPayment, error) {
	var terms []model.LoanTerm
	if err := s.db.WithContext(ctx).Where("user_id = ? AND account_id = ?", userID, accountID).
		Order("effective_on ASC, id ASC").Find(&terms).Error; err != nil {
		return nil, nil, err
	}
	var payments []model.LoanPayment
	if err := s.db.WithContext(ctx).Where("user_id = ? AND account_id = ?", userID, accountID).
		Order("payment_date DESC, id DESC").Find(&payments).Error; err != nil {
		return nil, nil, err
	}
	return terms, payments, nil
}

func (s *LoanService) ledgerPrincipal(ctx context.Context, a *model.Account) (signed decimal.Decimal, err error) {
	var raw string
	err = s.db.WithContext(ctx).Raw(`SELECT COALESCE(SUM(amount), 0)::text FROM transactions
		WHERE deleted_at IS NULL AND user_id = ? AND account_id = ? AND asset_id = ?`,
		a.UserID, a.ID, a.PrimaryQuoteAssetID).Scan(&raw).Error
	if err != nil {
		return decimal.Zero, err
	}
	d, err := decimal.NewFromString(raw)
	return d, err
}

// everOwed reports whether the ledger was ever negative on this loan asset:
// the account had a principal balance, even if it is fully paid off now.
func (s *LoanService) everOwed(ctx context.Context, a *model.Account) (bool, error) {
	var amounts []string
	if err := s.db.WithContext(ctx).Raw(`SELECT amount::text FROM transactions
		WHERE deleted_at IS NULL AND user_id = ? AND account_id = ? AND asset_id = ?
		ORDER BY transaction_date ASC, id ASC`, a.UserID, a.ID, a.PrimaryQuoteAssetID).Scan(&amounts).Error; err != nil {
		return false, err
	}
	running := decimal.Zero
	for _, raw := range amounts {
		d, err := decimal.NewFromString(raw)
		if err != nil {
			continue
		}
		running = running.Add(d)
		if running.IsNegative() {
			return true, nil
		}
	}
	return false, nil
}

func (s *LoanService) balanceHistory(ctx context.Context, a *model.Account) ([]LoanBalancePoint, error) {
	type row struct {
		Day        time.Time
		AmountText string
	}
	var rows []row
	if err := s.db.WithContext(ctx).Raw(`SELECT transaction_date AS day, amount::text AS amount_text
		FROM transactions WHERE deleted_at IS NULL AND user_id = ? AND account_id = ? AND asset_id = ?
		ORDER BY transaction_date ASC, id ASC`, a.UserID, a.ID, a.PrimaryQuoteAssetID).Scan(&rows).Error; err != nil {
		return nil, err
	}
	running := decimal.Zero
	out := []LoanBalancePoint{}
	for _, r := range rows {
		amt, err := decimal.NewFromString(r.AmountText)
		if err != nil {
			continue
		}
		running = running.Add(amt)
		day := r.Day.Format(time.DateOnly)
		point := LoanBalancePoint{Date: day, Principal: running.Neg()}
		if len(out) > 0 && out[len(out)-1].Date == day {
			out[len(out)-1] = point
		} else {
			out = append(out, point)
		}
	}
	return out, nil
}

// View returns the effective terms, history, payments, balance curve and
// projection for a loan account.
func (s *LoanService) View(ctx context.Context, userID, accountID int64) (*LoanView, error) {
	a, symbol, err := s.loanAccount(ctx, userID, accountID)
	if err != nil {
		return nil, err
	}
	terms, payments, err := s.loadLoanRows(ctx, userID, accountID)
	if err != nil {
		return nil, err
	}
	signed, err := s.ledgerPrincipal(ctx, a)
	if err != nil {
		return nil, err
	}
	history, err := s.balanceHistory(ctx, a)
	if err != nil {
		return nil, err
	}
	today := s.now().UTC()
	day := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.UTC)
	eff := CurrentLoanTerms(terms, day)
	hist := LoanTermHistory(terms)
	view := &LoanView{
		AccountID: a.ID, Currency: symbol, AsOf: day.Format(time.DateOnly),
		Balance: signed, Principal: signed.Neg(), CurrentTerms: loanPartsJSON(eff),
		TermsHistory: []loanTermDayJSON{}, TermRows: []LoanTermData{}, Payments: []LoanPaymentData{},
		BalanceHistory: history,
	}
	for _, h := range hist {
		view.TermsHistory = append(view.TermsHistory, loanTermDayJSON{EffectiveOn: h.EffectiveOn, Terms: loanPartsJSON(h.Terms), Changed: h.Changed})
	}
	for _, t := range terms {
		view.TermRows = append(view.TermRows, termData(t))
	}
	for _, p := range payments {
		view.Payments = append(view.Payments, paymentData(p))
	}
	if len(terms) > 0 {
		next := NextPaymentDay(terms, day)
		d := next.Format(time.DateOnly)
		view.NextPaymentOn = &d
	}
	principal := signed.Neg()
	if principal.IsNegative() {
		principal = decimal.Zero
	}
	owed, err := s.everOwed(ctx, a)
	if err != nil {
		return nil, err
	}
	// An account that never held a balance or a flow is empty, not paid off.
	// A loan that had debt and now owes nothing stays paid off.
	if owed || principal.IsPositive() {
		view.Projection = ProjectLoan(ProjectionParams{Balance: principal, Today: day, Terms: terms})
	}
	return view, nil
}

// LoanTermInput is a manual term row. On create EffectiveOn is required; on
// update every field replaces the stored row.
type LoanTermInput struct {
	EffectiveOn          *string          `json:"effective_on"`
	Rate                 *decimal.Decimal `json:"rate"`
	RateType             *string          `json:"rate_type"`
	RateChangesOn        *string          `json:"rate_changes_on"`
	PrincipalAndInterest *decimal.Decimal `json:"principal_and_interest"`
	Escrow               *decimal.Decimal `json:"escrow"`
	MaturesOn            *string          `json:"matures_on"`
	InterestOnlyUntil    *string          `json:"interest_only_until"`
	OpenedOn             *string          `json:"opened_on"`
	OriginalAmount       *decimal.Decimal `json:"original_amount"`
	CreditLimit          *decimal.Decimal `json:"credit_limit"`
	EscrowBalance        *decimal.Decimal `json:"escrow_balance"`
}

func validateTermInput(in LoanTermInput) (*model.LoanTerm, error) {
	if in.EffectiveOn == nil {
		return nil, NewInputError("effective_on is required")
	}
	eff, err := inputDate(*in.EffectiveOn)
	if err != nil || eff == nil {
		return nil, NewInputError("effective_on must be YYYY-MM-DD")
	}
	t := &model.LoanTerm{EffectiveOn: *eff}
	if in.Rate != nil {
		if in.Rate.IsNegative() {
			return nil, NewInputError("rate cannot be negative")
		}
		v := *in.Rate
		t.Rate = &v
	}
	if in.RateType != nil && strings.TrimSpace(*in.RateType) != "" {
		rt := strings.ToLower(strings.TrimSpace(*in.RateType))
		if rt != "fixed" && rt != "variable" {
			return nil, NewInputError("rate_type must be fixed or variable")
		}
		t.RateType = &rt
	}
	nonNeg := func(name string, v *decimal.Decimal) (*decimal.Decimal, error) {
		if v == nil {
			return nil, nil
		}
		if v.IsNegative() {
			return nil, NewInputError("%s cannot be negative", name)
		}
		x := *v
		return &x, nil
	}
	day := func(name string, v *string) (*time.Time, error) {
		if v == nil {
			return nil, nil
		}
		d, err := inputDate(*v)
		if err != nil {
			return nil, NewInputError("%s must be YYYY-MM-DD", name)
		}
		return d, nil
	}
	if t.RateChangesOn, err = day("rate_changes_on", in.RateChangesOn); err != nil {
		return nil, err
	}
	if t.MaturesOn, err = day("matures_on", in.MaturesOn); err != nil {
		return nil, err
	}
	if t.InterestOnlyUntil, err = day("interest_only_until", in.InterestOnlyUntil); err != nil {
		return nil, err
	}
	if t.OpenedOn, err = day("opened_on", in.OpenedOn); err != nil {
		return nil, err
	}
	if t.PrincipalAndInterest, err = nonNeg("principal_and_interest", in.PrincipalAndInterest); err != nil {
		return nil, err
	}
	if t.Escrow, err = nonNeg("escrow", in.Escrow); err != nil {
		return nil, err
	}
	if t.OriginalAmount, err = nonNeg("original_amount", in.OriginalAmount); err != nil {
		return nil, err
	}
	if t.CreditLimit, err = nonNeg("credit_limit", in.CreditLimit); err != nil {
		return nil, err
	}
	if t.EscrowBalance, err = nonNeg("escrow_balance", in.EscrowBalance); err != nil {
		return nil, err
	}
	return t, nil
}

// CreateTerm adds a manual term row.
func (s *LoanService) CreateTerm(ctx context.Context, userID, accountID int64, in LoanTermInput) (*LoanTermData, error) {
	a, _, err := s.loanAccount(ctx, userID, accountID)
	if err != nil {
		return nil, err
	}
	t, err := validateTermInput(in)
	if err != nil {
		return nil, err
	}
	t.UserID, t.AccountID, t.Source = userID, a.ID, model.LoanTermManual
	if err := s.db.WithContext(ctx).Create(t).Error; err != nil {
		return nil, err
	}
	d := termData(*t)
	return &d, nil
}

// UpdateTerm replaces the values of one term row the caller owns. A statement's
// row becomes a corrected one and leaves its import, so undoing the import or
// reading the statement again keeps the correction.
func (s *LoanService) UpdateTerm(ctx context.Context, userID, id int64, in LoanTermInput) (*LoanTermData, error) {
	var existing model.LoanTerm
	err := s.db.WithContext(ctx).Where("id = ? AND user_id = ?", id, userID).First(&existing).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrLoanRecordNotFound
	}
	if err != nil {
		return nil, err
	}
	if _, _, err := s.loanAccount(ctx, userID, existing.AccountID); err != nil {
		return nil, err
	}
	t, err := validateTermInput(in)
	if err != nil {
		return nil, err
	}
	existing.EffectiveOn = t.EffectiveOn
	existing.Rate, existing.RateType, existing.RateChangesOn = t.Rate, t.RateType, t.RateChangesOn
	existing.PrincipalAndInterest, existing.Escrow = t.PrincipalAndInterest, t.Escrow
	existing.MaturesOn, existing.InterestOnlyUntil, existing.OpenedOn = t.MaturesOn, t.InterestOnlyUntil, t.OpenedOn
	existing.OriginalAmount, existing.CreditLimit, existing.EscrowBalance = t.OriginalAmount, t.CreditLimit, t.EscrowBalance
	if existing.Printed() {
		existing.Source = model.LoanTermCorrected
	}
	existing.ImportJobID = nil
	if err := s.db.WithContext(ctx).Save(&existing).Error; err != nil {
		return nil, err
	}
	d := termData(existing)
	return &d, nil
}

// DeleteTerm removes a term row the caller owns.
func (s *LoanService) DeleteTerm(ctx context.Context, userID, id int64) error {
	var existing model.LoanTerm
	err := s.db.WithContext(ctx).Where("id = ? AND user_id = ?", id, userID).First(&existing).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrLoanRecordNotFound
	}
	if err != nil {
		return err
	}
	if _, _, err := s.loanAccount(ctx, userID, existing.AccountID); err != nil {
		return err
	}
	return s.db.WithContext(ctx).Delete(&model.LoanTerm{}, id).Error
}

var ErrLoanRecordNotFound = NewInputError("loan record not found")

// LoanPaymentInput is a manual payment row.
type LoanPaymentInput struct {
	Date      *string          `json:"date"`
	Total     *decimal.Decimal `json:"total"`
	Principal *decimal.Decimal `json:"principal"`
	Interest  *decimal.Decimal `json:"interest"`
	Escrow    *decimal.Decimal `json:"escrow"`
	Fees      *decimal.Decimal `json:"fees"`
	Unapplied *decimal.Decimal `json:"unapplied"`
}

func validatePaymentInput(in LoanPaymentInput) (*model.LoanPayment, error) {
	if in.Date == nil {
		return nil, NewInputError("date is required")
	}
	d, err := inputDate(*in.Date)
	if err != nil || d == nil {
		return nil, NewInputError("date must be YYYY-MM-DD")
	}
	p := &model.LoanPayment{PaymentDate: *d}
	nonNeg := func(name string, v *decimal.Decimal) (*decimal.Decimal, error) {
		if v == nil {
			return nil, nil
		}
		if v.IsNegative() {
			return nil, NewInputError("%s cannot be negative", name)
		}
		x := *v
		return &x, nil
	}
	if p.Total, err = nonNeg("total", in.Total); err != nil {
		return nil, err
	}
	if p.Principal, err = nonNeg("principal", in.Principal); err != nil {
		return nil, err
	}
	if p.Interest, err = nonNeg("interest", in.Interest); err != nil {
		return nil, err
	}
	if p.Escrow, err = nonNeg("escrow", in.Escrow); err != nil {
		return nil, err
	}
	if p.Fees, err = nonNeg("fees", in.Fees); err != nil {
		return nil, err
	}
	if p.Unapplied, err = nonNeg("unapplied", in.Unapplied); err != nil {
		return nil, err
	}
	return p, nil
}

// manualPrincipalTransaction books the principal part of a hand-entered
// payment as a ledger entry on the loan account and refreshes its balance.
func (s *LoanService) manualPrincipalTransaction(ctx context.Context, tx *gorm.DB, a *model.Account, day time.Time, amount decimal.Decimal) (*model.Transaction, error) {
	desc := "Principal payment"
	t := &model.Transaction{
		UserID: a.UserID, AccountID: a.ID, AssetID: a.PrimaryQuoteAssetID, Kind: model.KindFlow,
		Amount: amount, TransactionDate: day, Source: "manual", Description: &desc,
	}
	filer, err := LoadFiler(ctx, tx, a.UserID, repository.ShownAccounts(a.UserID))
	if err != nil {
		return nil, err
	}
	owner := ownerLoanPrincipalCategory(ctx, tx, a.UserID, a.ID)
	bank := loanBankCategory(a, nil)
	if bank.Detailed == "LOAN_PAYMENTS_OTHER_PAYMENT" && accountTermsHaveEscrow(ctx, tx, a.UserID, a.ID) {
		bank = repository.BankCategory{Primary: "LOAN_PAYMENTS", Detailed: "LOAN_PAYMENTS_MORTGAGE_PAYMENT", Confidence: "HIGH"}
	}
	prior := priorLoanDefaultCategory(ctx, tx, a.UserID, a.ID)
	fileLoanPrincipal(filer, t, bank, owner, prior)
	if err := tx.WithContext(ctx).Create(t).Error; err != nil {
		return nil, err
	}
	if err := RefreshBalance(ctx, tx, a.UserID, a.ID, a.PrimaryQuoteAssetID); err != nil {
		return nil, err
	}
	return t, nil
}

// CreatePayment adds a manual payment row. Its principal also becomes a
// principal entry on the loan account. A payment already recorded for the same
// day and amounts is returned instead of being added twice.
func (s *LoanService) CreatePayment(ctx context.Context, userID, accountID int64, in LoanPaymentInput) (*LoanPaymentData, error) {
	a, _, err := s.loanAccount(ctx, userID, accountID)
	if err != nil {
		return nil, err
	}
	p, err := validatePaymentInput(in)
	if err != nil {
		return nil, err
	}
	p.UserID, p.AccountID, p.Source = userID, a.ID, "manual"
	var out LoanPaymentData
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var existing []model.LoanPayment
		if err := tx.Where("user_id = ? AND account_id = ?", userID, a.ID).Find(&existing).Error; err != nil {
			return err
		}
		for _, e := range existing {
			if sameLoanPayment(e, *p) {
				out = paymentData(e)
				return nil
			}
		}
		if p.Principal != nil && p.Principal.IsPositive() {
			entry, err := s.manualPrincipalTransaction(ctx, tx, a, p.PaymentDate, *p.Principal)
			if err != nil {
				return err
			}
			p.PrincipalTransactionID = &entry.ID
		}
		if err := tx.Create(p).Error; err != nil {
			return err
		}
		out = paymentData(*p)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// UpdatePayment replaces one payment row the caller owns and keeps a linked
// manual principal entry in step with its day and principal.
func (s *LoanService) UpdatePayment(ctx context.Context, userID, id int64, in LoanPaymentInput) (*LoanPaymentData, error) {
	var existing model.LoanPayment
	err := s.db.WithContext(ctx).Where("id = ? AND user_id = ?", id, userID).First(&existing).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrLoanRecordNotFound
	}
	if err != nil {
		return nil, err
	}
	a, _, err := s.loanAccount(ctx, userID, existing.AccountID)
	if err != nil {
		return nil, err
	}
	p, err := validatePaymentInput(in)
	if err != nil {
		return nil, err
	}
	wasManual := existing.Source == "manual"
	var out LoanPaymentData
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		hasPrincipal := p.Principal != nil && p.Principal.IsPositive()
		var linked *model.Transaction
		if existing.PrincipalTransactionID != nil {
			var t model.Transaction
			if err := tx.Unscoped().Where("id = ? AND user_id = ?", *existing.PrincipalTransactionID, userID).First(&t).Error; err == nil {
				linked = &t
			}
		}
		if linked != nil && !linked.DeletedAt.Valid {
			if hasPrincipal {
				if err := tx.Model(&model.Transaction{}).Where("id = ?", linked.ID).Updates(map[string]any{
					"amount": *p.Principal, "transaction_date": p.PaymentDate,
				}).Error; err != nil {
					return err
				}
				if err := RefreshBalance(ctx, tx, userID, a.ID, a.PrimaryQuoteAssetID); err != nil {
					return err
				}
			} else if wasManual || linked.Source == "manual" {
				if err := tx.Model(&model.Transaction{}).Where("id = ?", linked.ID).Updates(map[string]any{
					"deleted_at": time.Now().UTC(), "deleted_by": model.DeletedByUser,
				}).Error; err != nil {
					return err
				}
				if err := RefreshBalance(ctx, tx, userID, a.ID, a.PrimaryQuoteAssetID); err != nil {
					return err
				}
				existing.PrincipalTransactionID = nil
			}
		} else if hasPrincipal && (wasManual || linked == nil) {
			entry, err := s.manualPrincipalTransaction(ctx, tx, a, p.PaymentDate, *p.Principal)
			if err != nil {
				return err
			}
			existing.PrincipalTransactionID = &entry.ID
		}
		existing.PaymentDate = p.PaymentDate
		existing.Total, existing.Principal, existing.Interest = p.Total, p.Principal, p.Interest
		existing.Escrow, existing.Fees, existing.Unapplied = p.Escrow, p.Fees, p.Unapplied
		existing.Source = "manual"
		existing.ImportJobID = nil
		existing.ImportJobIDs = model.LoanJobIDs{}
		if err := tx.Save(&existing).Error; err != nil {
			return err
		}
		out = paymentData(existing)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// DeletePayment removes a payment row the caller owns. A manual principal
// entry it booked is removed with it, so the balance follows.
func (s *LoanService) DeletePayment(ctx context.Context, userID, id int64) error {
	var existing model.LoanPayment
	err := s.db.WithContext(ctx).Where("id = ? AND user_id = ?", id, userID).First(&existing).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrLoanRecordNotFound
	}
	if err != nil {
		return err
	}
	a, _, err := s.loanAccount(ctx, userID, existing.AccountID)
	if err != nil {
		return err
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if existing.PrincipalTransactionID != nil {
			var t model.Transaction
			if err := tx.Where("id = ? AND user_id = ? AND deleted_at IS NULL", *existing.PrincipalTransactionID, userID).First(&t).Error; err == nil &&
				(existing.Source == "manual" || t.Source == "manual") {
				if err := tx.Model(&model.Transaction{}).Where("id = ?", t.ID).Updates(map[string]any{
					"deleted_at": time.Now().UTC(), "deleted_by": model.DeletedByUser,
				}).Error; err != nil {
					return err
				}
				if err := RefreshBalance(ctx, tx, userID, a.ID, a.PrimaryQuoteAssetID); err != nil {
					return err
				}
			}
		}
		return tx.Delete(&model.LoanPayment{}, existing.ID).Error
	})
}

// LoanProjectionInput asks for a what-if calculation. Nothing is saved.
type LoanProjectionInput struct {
	ExtraMonthly decimal.Decimal `json:"extra_monthly"`
	ExtraOnceOn  *string         `json:"extra_once_on"`
	ExtraOnce    decimal.Decimal `json:"extra_once"`
}

// ProjectWithExtras calculates the extra-payment what-if against the ledger.
func (s *LoanService) ProjectWithExtras(ctx context.Context, userID, accountID int64, in LoanProjectionInput) (*LoanExtraSummary, error) {
	a, _, err := s.loanAccount(ctx, userID, accountID)
	if err != nil {
		return nil, err
	}
	if in.ExtraMonthly.IsNegative() || in.ExtraOnce.IsNegative() {
		return nil, NewInputError("extra payments cannot be negative")
	}
	var once *time.Time
	if in.ExtraOnceOn != nil && strings.TrimSpace(*in.ExtraOnceOn) != "" {
		once, err = inputDate(*in.ExtraOnceOn)
		if err != nil {
			return nil, NewInputError("extra_once_on must be YYYY-MM-DD")
		}
	}
	terms, _, err := s.loadLoanRows(ctx, userID, accountID)
	if err != nil {
		return nil, err
	}
	signed, err := s.ledgerPrincipal(ctx, a)
	if err != nil {
		return nil, err
	}
	today := s.now().UTC()
	day := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.UTC)
	principal := signed.Neg()
	if principal.IsNegative() {
		principal = decimal.Zero
	}
	res := ProjectLoanWithExtras(ProjectionParams{
		Balance: principal, Today: day, Terms: terms,
		ExtraMonthly: in.ExtraMonthly, ExtraOnceDay: once, ExtraOnce: in.ExtraOnce,
	})
	return &res, nil
}

// LoanPreview is what the import preview shows about a loan statement.
type LoanPreview struct {
	EffectiveOn string             `json:"effective_on,omitempty"`
	Terms       loanTermPartsJSON  `json:"terms"`
	Previous    *loanTermPartsJSON `json:"previous,omitempty"`
	Changed     []string           `json:"changed,omitempty"`
	Payments    []LoanPaymentData  `json:"payments"`
	Notes       []string           `json:"notes,omitempty"`
}
