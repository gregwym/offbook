package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

// Period names mirror the CHECK constraint on budgets.period (migration
// 000001). Keep these in sync if the schema changes.
const (
	BudgetPeriodMonthly = "monthly"
	BudgetPeriodWeekly  = "weekly"
	BudgetPeriodAnnual  = "annual"
)

var validBudgetPeriods = map[string]struct{}{
	BudgetPeriodMonthly: {},
	BudgetPeriodWeekly:  {},
	BudgetPeriodAnnual:  {},
}

var (
	ErrBudgetNotFound        = inputError("budget not found")
	ErrInvalidBudgetPeriod   = inputError("period must be one of: monthly, weekly, annual")
	ErrInvalidBudgetAmount   = inputError("amount must be > 0")
	ErrDuplicateActiveBudget = inputError("an active budget already exists for this category and period")
	ErrInvalidRolloverStart  = inputError("rollover starting balance must be >= 0")
	ErrBudgetDateInFuture    = inputError("budget period date must not be after today")
)

// CreateBudgetInput is the validated payload for budget creation.
type CreateBudgetInput struct {
	CategoryID int64
	Period     string
	Amount     decimal.Decimal
	Rollover   *bool
	// RolloverStart is the optional starting carryover (nil = 0).
	RolloverStart *decimal.Decimal
	IsActive      *bool
}

// UpdateBudgetInput is a sparse patch.
type UpdateBudgetInput struct {
	CategoryID    *int64
	Period        *string
	Amount        *decimal.Decimal
	Rollover      *bool
	RolloverStart *decimal.Decimal
	IsActive      *bool
}

// BudgetSpend is the computed view of a budget against the current period's
// transactions. Spent is a positive decimal (the codebase's sign convention
// stores outflows as negative amounts; we flip the sign at the boundary).
type BudgetSpend struct {
	Currency         string `json:"currency"`
	SpendingComplete bool   `json:"spending_complete"`
	BudgetID         int64  `json:"budget_id"`
	IsActive         bool   `json:"is_active"`
	CategoryID       int64  `json:"category_id"`
	// CategoryIDs is every category whose spending this budget counts: its
	// own, then its subcategories without a budget of their own (#596).
	CategoryIDs []int64         `json:"category_ids"`
	Period      string          `json:"period"`
	PeriodStart time.Time       `json:"period_start"`
	PeriodEnd   time.Time       `json:"period_end"` // exclusive
	Limit       decimal.Decimal `json:"limit"`
	// Carryover is the unspent balance rolled in from earlier periods (always
	// >= 0; zero unless the budget has rollover on). Available = Limit +
	// Carryover; Remaining and Pct are measured against Available.
	Carryover decimal.Decimal `json:"carryover"`
	Available decimal.Decimal `json:"available"`
	Spent     decimal.Decimal `json:"spent"`
	Remaining decimal.Decimal `json:"remaining"`
	Pct       float64         `json:"pct"` // 0.0 — 1.0+ (uncapped; can exceed 1 when over budget)
}

// BudgetService owns budget validation, CRUD, and current-period spend
// calculation. now() is injectable so tests can drive period boundaries
// deterministically.
type BudgetService struct {
	repo    repository.BudgetRepository
	catRepo repository.CategoryRepository
	now     func() time.Time
}

func NewBudgetService(repo repository.BudgetRepository, catRepo repository.CategoryRepository) *BudgetService {
	return &BudgetService{repo: repo, catRepo: catRepo, now: time.Now}
}

// WithNow overrides the clock for tests. Returns the receiver for chaining.
func (s *BudgetService) WithNow(now func() time.Time) *BudgetService {
	s.now = now
	return s
}

func (s *BudgetService) Create(ctx context.Context, owner repository.PlanOwner, in CreateBudgetInput) (*model.Budget, error) {
	period := strings.TrimSpace(in.Period)
	if _, ok := validBudgetPeriods[period]; !ok {
		return nil, ErrInvalidBudgetPeriod
	}
	if !in.Amount.IsPositive() {
		return nil, ErrInvalidBudgetAmount
	}
	if in.RolloverStart != nil && in.RolloverStart.IsNegative() {
		return nil, ErrInvalidRolloverStart
	}
	// A personal budget may use the user's own categories; a household
	// budget only the shared system taxonomy (#573).
	if _, err := s.catRepo.GetVisible(ctx, owner.UserID, in.CategoryID); err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, ErrUnknownCategory
		}
		return nil, err
	}
	b := &model.Budget{
		UserID:      owner.UserID,
		HouseholdID: owner.HouseholdID,
		CategoryID:  in.CategoryID,
		Period:      period,
		Amount:      in.Amount,
		Rollover:    in.Rollover != nil && *in.Rollover,
		IsActive:    true,
	}
	if in.RolloverStart != nil {
		b.RolloverStart = *in.RolloverStart
	}
	if in.IsActive != nil {
		b.IsActive = *in.IsActive
	}
	from, _ := budgetPeriodWindow(b.Period, s.now())
	if err := s.repo.Create(ctx, b, from); err != nil {
		if isUniqueViolation(err) {
			return nil, ErrDuplicateActiveBudget
		}
		return nil, fmt.Errorf("create budget: %w", err)
	}
	return b, nil
}

func (s *BudgetService) Get(ctx context.Context, owner repository.PlanOwner, id int64) (*model.Budget, error) {
	b, err := s.repo.GetByID(ctx, owner, id)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, ErrBudgetNotFound
		}
		return nil, err
	}
	return b, nil
}

// LimitHistory returns the saved limit changes for an owned budget.
func (s *BudgetService) LimitHistory(ctx context.Context, owner repository.PlanOwner, id int64) ([]model.BudgetAmount, error) {
	if _, err := s.Get(ctx, owner, id); err != nil {
		return nil, err
	}
	return s.repo.AmountHistory(ctx, id)
}

func (s *BudgetService) List(ctx context.Context, owner repository.PlanOwner) ([]model.Budget, error) {
	return s.repo.List(ctx, owner)
}

func (s *BudgetService) Update(ctx context.Context, owner repository.PlanOwner, id int64, in UpdateBudgetInput) (*model.Budget, error) {
	b, err := s.repo.GetByID(ctx, owner, id)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, ErrBudgetNotFound
		}
		return nil, err
	}
	if in.CategoryID != nil {
		if _, err := s.catRepo.GetVisible(ctx, owner.UserID, *in.CategoryID); err != nil {
			if errors.Is(err, repository.ErrNotFound) {
				return nil, ErrUnknownCategory
			}
			return nil, err
		}
		b.CategoryID = *in.CategoryID
	}
	if in.Period != nil {
		p := strings.TrimSpace(*in.Period)
		if _, ok := validBudgetPeriods[p]; !ok {
			return nil, ErrInvalidBudgetPeriod
		}
		b.Period = p
	}
	prevAmount := b.Amount
	if in.Amount != nil {
		if !in.Amount.IsPositive() {
			return nil, ErrInvalidBudgetAmount
		}
		b.Amount = *in.Amount
	}
	if in.Rollover != nil {
		b.Rollover = *in.Rollover
	}
	if in.RolloverStart != nil {
		if in.RolloverStart.IsNegative() {
			return nil, ErrInvalidRolloverStart
		}
		b.RolloverStart = *in.RolloverStart
	}
	if in.IsActive != nil {
		b.IsActive = *in.IsActive
	}
	// A new limit applies from the current period on; earlier periods keep
	// the limit they had (#580).
	var change *repository.BudgetLimitChange
	if !b.Amount.Equal(prevAmount) {
		from, _ := budgetPeriodWindow(b.Period, s.now())
		change = &repository.BudgetLimitChange{From: from, PrevFrom: prevPeriodStart(b.Period, from), Prev: prevAmount}
	}
	if err := s.repo.Update(ctx, b, change); err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, ErrBudgetNotFound
		}
		if isUniqueViolation(err) {
			return nil, ErrDuplicateActiveBudget
		}
		return nil, fmt.Errorf("update budget: %w", err)
	}
	return b, nil
}

func (s *BudgetService) SoftDelete(ctx context.Context, owner repository.PlanOwner, id int64) error {
	if err := s.repo.SoftDelete(ctx, owner, id); err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return ErrBudgetNotFound
		}
		return fmt.Errorf("soft delete budget: %w", err)
	}
	return nil
}

// Spend returns every budget in the book against its period containing `on`,
// so the Budgets page can step back to an earlier month (#577). Each period is
// measured against the limit in effect then (#580). A date after today is
// rejected.
func (s *BudgetService) Spend(ctx context.Context, book repository.Book, on time.Time) ([]BudgetSpend, error) {
	budgets, covers, quote, err := s.measured(ctx, book, on)
	if err != nil {
		return nil, err
	}
	out := make([]BudgetSpend, 0, len(budgets))
	for i := range budgets {
		v, err := s.spendView(ctx, book, &budgets[i], covers[budgets[i].ID], on, quote)
		if err != nil {
			return nil, err
		}
		out = append(out, *v)
	}
	return out, nil
}

// measured loads what every spending view needs: the book's budgets, the
// categories each one counts and the currency they are compared in.
func (s *BudgetService) measured(ctx context.Context, book repository.Book, on time.Time) ([]model.Budget, map[int64][]int64, repository.BudgetQuote, error) {
	var quote repository.BudgetQuote
	if !on.UTC().Before(s.now().UTC().Truncate(24*time.Hour).AddDate(0, 0, 1)) {
		return nil, nil, quote, ErrBudgetDateInFuture
	}
	budgets, err := s.repo.List(ctx, book.Plans)
	if err != nil {
		return nil, nil, quote, fmt.Errorf("list budgets: %w", err)
	}
	covers, err := s.coverage(ctx, book, budgets)
	if err != nil {
		return nil, nil, quote, err
	}
	quote, err = s.repo.BudgetQuote(ctx, book, on)
	return budgets, covers, quote, err
}

// BudgetGroup returns the category whose budget counts c: its parent when c
// is a subcategory without an active budget of its own, otherwise c itself.
func BudgetGroup(c model.Category, own bool) int64 {
	if c.ParentID != nil && !own {
		return *c.ParentID
	}
	return c.ID
}

// coverage maps each budget's id to the categories whose spending it counts
// (#596): its own category, plus each direct subcategory of it that has no
// active budget of its own. A subcategory's spending therefore belongs to at
// most one budget — its own if it has one, else its group's — so budgets
// never count the same dollar twice. Categories nest one level at most.
func (s *BudgetService) coverage(ctx context.Context, book repository.Book, budgets []model.Budget) (map[int64][]int64, error) {
	cats, err := s.catRepo.List(ctx, book.CurrencyOf)
	if err != nil {
		return nil, fmt.Errorf("list categories: %w", err)
	}
	ownBudget := map[int64]bool{}
	for _, b := range budgets {
		if b.IsActive {
			ownBudget[b.CategoryID] = true
		}
	}
	children := map[int64][]int64{}
	for _, c := range cats {
		if group := BudgetGroup(c, ownBudget[c.ID]); group != c.ID {
			children[group] = append(children[group], c.ID)
		}
	}
	out := make(map[int64][]int64, len(budgets))
	for _, b := range budgets {
		out[b.ID] = append([]int64{b.CategoryID}, children[b.CategoryID]...)
	}
	return out, nil
}

// spendView is one of the book's budgets on a day; cats is its coverage.
func (s *BudgetService) spendView(ctx context.Context, book repository.Book, b *model.Budget, cats []int64, on time.Time, quote repository.BudgetQuote) (*BudgetSpend, error) {
	from, to := budgetPeriodWindow(b.Period, on)
	spend, err := s.repo.SpendByPeriod(ctx, book, quote.AssetID, cats, periodUnit(b.Period), from, to)
	if err != nil {
		return nil, fmt.Errorf("compute spend: %w", err)
	}
	spent := spend[from]
	limits, err := s.limits(ctx, b)
	if err != nil {
		return nil, err
	}
	limit := limits.at(from).Mul(quote.USDRate)
	carry, err := s.carryover(ctx, book, quote.USDAssetID, b, cats, limits, from)
	if err != nil {
		return nil, err
	}
	carry.Amount = carry.Amount.Mul(quote.USDRate)
	available := limit.Add(carry.Amount)
	remaining := available.Sub(spent.Amount)
	pct := 0.0
	if available.IsPositive() {
		p, _ := spent.Amount.Div(available).Float64()
		pct = p
	}
	return &BudgetSpend{
		BudgetID:         b.ID,
		IsActive:         b.IsActive,
		CategoryID:       b.CategoryID,
		CategoryIDs:      cats,
		Period:           b.Period,
		PeriodStart:      from,
		PeriodEnd:        to,
		Limit:            limit,
		Carryover:        carry.Amount,
		Available:        available,
		Spent:            spent.Amount,
		Currency:         quote.Symbol,
		SpendingComplete: !spent.MissingRate && !carry.MissingRate,
		Remaining:        remaining,
		Pct:              pct,
	}, nil
}

// BudgetMonthSummary answers, for one calendar month (#589): how much was
// budgeted, how much was spent against it, and how much was spent outside
// any budget. SpentInBudgets + NotInBudget == TotalSpending, the Insights
// spending figure for the month, by construction. Only active monthly
// budgets count: a weekly or annual period doesn't line up with a month.
type BudgetMonthSummary struct {
	Currency         string    `json:"currency"`
	SpendingComplete bool      `json:"spending_complete"`
	Month            string    `json:"month"` // YYYY-MM
	PeriodStart      time.Time `json:"period_start"`
	PeriodEnd        time.Time `json:"period_end"` // exclusive
	BudgetCount      int       `json:"budget_count"`
	// Budgeted is the sum of the limits in effect that month (#580);
	// Carryover the rolled-over balance on top; Available their sum.
	Budgeted       decimal.Decimal `json:"budgeted"`
	Carryover      decimal.Decimal `json:"carryover"`
	Available      decimal.Decimal `json:"available"`
	SpentInBudgets decimal.Decimal `json:"spent_in_budgets"`
	// Remaining is Available - SpentInBudgets; negative when over.
	Remaining     decimal.Decimal `json:"remaining"`
	NotInBudget   decimal.Decimal `json:"not_in_budget"`
	TotalSpending decimal.Decimal `json:"total_spending"`
	// Unbudgeted breaks NotInBudget down by category, largest first; its
	// amounts sum to NotInBudget. A net-refund category is negative.
	Unbudgeted []UnbudgetedSpend `json:"unbudgeted"`
}

// UnbudgetedSpend is one category's spending with no monthly budget.
// CategoryID nil is uncategorized.
type UnbudgetedSpend struct {
	CategoryID *int64          `json:"category_id"`
	Spent      decimal.Decimal `json:"spent"`
}

// MonthSummary returns the budget summary for the month containing on
// (#589). Each budget's figures come from the same per-budget view as its
// card, so the summary always matches the cards on screen.
func (s *BudgetService) MonthSummary(ctx context.Context, book repository.Book, on time.Time) (*BudgetMonthSummary, error) {
	budgets, covers, quote, err := s.measured(ctx, book, on)
	if err != nil {
		return nil, err
	}
	from, to := budgetPeriodWindow(BudgetPeriodMonthly, on)
	out := &BudgetMonthSummary{
		Currency: quote.Symbol, SpendingComplete: true,
		Month: from.Format("2006-01"), PeriodStart: from, PeriodEnd: to,
		Unbudgeted: []UnbudgetedSpend{},
	}
	budgeted := map[int64]bool{}
	for i := range budgets {
		b := &budgets[i]
		if b.Period != BudgetPeriodMonthly || !b.IsActive {
			continue
		}
		v, err := s.spendView(ctx, book, b, covers[b.ID], on, quote)
		if err != nil {
			return nil, err
		}
		out.BudgetCount++
		out.SpendingComplete = out.SpendingComplete && v.SpendingComplete
		out.Budgeted = out.Budgeted.Add(v.Limit)
		out.Carryover = out.Carryover.Add(v.Carryover)
		out.SpentInBudgets = out.SpentInBudgets.Add(v.Spent)
		for _, id := range v.CategoryIDs {
			budgeted[id] = true
		}
	}
	out.Available = out.Budgeted.Add(out.Carryover)
	out.Remaining = out.Available.Sub(out.SpentInBudgets)

	spend, err := s.repo.SpendByCategory(ctx, book, quote.AssetID, from, to)
	if err != nil {
		return nil, fmt.Errorf("month spending: %w", err)
	}
	for _, c := range spend {
		out.SpendingComplete = out.SpendingComplete && c.Complete
		if c.Amount.IsZero() && c.Complete {
			continue
		}
		out.TotalSpending = out.TotalSpending.Add(c.Amount)
		if c.CategoryID != nil && budgeted[*c.CategoryID] {
			continue
		}
		out.NotInBudget = out.NotInBudget.Add(c.Amount)
		out.Unbudgeted = append(out.Unbudgeted, UnbudgetedSpend{CategoryID: c.CategoryID, Spent: c.Amount})
	}
	return out, nil
}

// carryover returns the balance rolled into the period starting at
// currentFrom, counted from the period the budget was created in. Zero unless
// b.Rollover; see RolloverBalance.
func (s *BudgetService) carryover(ctx context.Context, book repository.Book, usdID int64, b *model.Budget, cats []int64, limits budgetLimits, currentFrom time.Time) (repository.BudgetActual, error) {
	if !b.Rollover {
		return repository.BudgetActual{}, nil
	}
	start, _ := budgetPeriodWindow(b.Period, b.CreatedAt)
	// Nothing had rolled yet in a period before the budget existed (#577).
	if currentFrom.Before(start) {
		return repository.BudgetActual{}, nil
	}
	spend, err := s.repo.SpendByPeriod(ctx, book, usdID, cats, periodUnit(b.Period), start, currentFrom)
	if err != nil {
		return repository.BudgetActual{}, fmt.Errorf("compute rollover: %w", err)
	}
	return RolloverBalance(b.Period, b.RolloverStart, start, currentFrom, limits.at, spend), nil
}

// RolloverBalance is the balance carried into the period starting at current. It starts at opening in the
// budget's first period; each completed period adds the limit in effect for it
// (#580) less its spending, and the balance never goes below zero, so an
// overspent period does not penalize later ones.
func RolloverBalance(period string, opening decimal.Decimal, first, current time.Time, limitAt func(time.Time) decimal.Decimal, spend map[time.Time]repository.BudgetActual) repository.BudgetActual {
	out := repository.BudgetActual{Amount: opening}
	for p := first; p.Before(current); p = nextPeriodStart(period, p) {
		out.MissingRate = out.MissingRate || spend[p].MissingRate
		out.Amount = decimal.Max(decimal.Zero, out.Amount.Add(limitAt(p)).Sub(spend[p].Amount))
	}
	return out
}

// budgetLimits is a budget's limit history (#580), oldest first, plus its
// current amount.
type budgetLimits struct {
	history []model.BudgetAmount
	current decimal.Decimal
}

func (s *BudgetService) limits(ctx context.Context, b *model.Budget) (budgetLimits, error) {
	h, err := s.repo.AmountHistory(ctx, b.ID)
	if err != nil {
		return budgetLimits{}, fmt.Errorf("budget limit history: %w", err)
	}
	return budgetLimits{history: h, current: b.Amount}, nil
}

// at returns the limit for the period starting at periodStart: the latest
// entry effective on or before it. The latest entry is always the budget's
// current amount. A period before the first entry uses that first entry, the
// oldest limit known.
func (l budgetLimits) at(periodStart time.Time) decimal.Decimal {
	i := len(l.history) - 1
	for i > 0 && l.history[i].EffectiveFrom.UTC().After(periodStart) {
		i--
	}
	if i == len(l.history)-1 {
		return l.current
	}
	return l.history[i].Amount
}

// periodUnit is the calendar unit Postgres groups a budget's period by.
func periodUnit(period string) string {
	switch period {
	case BudgetPeriodWeekly:
		return "week"
	case BudgetPeriodAnnual:
		return "year"
	default:
		return "month"
	}
}

func prevPeriodStart(period string, from time.Time) time.Time {
	switch period {
	case BudgetPeriodWeekly:
		return from.AddDate(0, 0, -7)
	case BudgetPeriodAnnual:
		return from.AddDate(-1, 0, 0)
	default:
		return from.AddDate(0, -1, 0)
	}
}

func nextPeriodStart(period string, from time.Time) time.Time {
	switch period {
	case BudgetPeriodWeekly:
		return from.AddDate(0, 0, 7)
	case BudgetPeriodAnnual:
		return from.AddDate(1, 0, 0)
	default:
		return from.AddDate(0, 1, 0)
	}
}

// budgetPeriodWindow returns [from, to) for the budget's current period
// relative to `now`. UTC throughout — budgets are user-private and a
// stable definition beats per-user time-zone gymnastics.
//
//	monthly: first → first of next month
//	weekly:  ISO week (Monday-start) → Monday of the following week
//	annual:  Jan 1 → Jan 1 of next year
func budgetPeriodWindow(period string, now time.Time) (time.Time, time.Time) {
	now = now.UTC()
	switch period {
	case BudgetPeriodWeekly:
		// Monday-start ISO week. Go's Weekday returns Sunday=0..Saturday=6;
		// shift so Monday=0..Sunday=6.
		wd := int(now.Weekday()+6) % 7
		monday := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, -wd)
		return monday, monday.AddDate(0, 0, 7)
	case BudgetPeriodAnnual:
		from := time.Date(now.Year(), time.January, 1, 0, 0, 0, 0, time.UTC)
		return from, from.AddDate(1, 0, 0)
	default: // monthly (and any unknown value — caller should have validated)
		from := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
		return from, from.AddDate(0, 1, 0)
	}
}

// isUniqueViolation matches the Postgres "unique_violation" SQLSTATE 23505
// — the only path the budgets repo can hit it on is the partial unique
// index on (user_id, category_id, period) WHERE deleted_at IS NULL AND
// is_active = TRUE (migration 000001).
func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code == "23505"
	}
	return false
}
