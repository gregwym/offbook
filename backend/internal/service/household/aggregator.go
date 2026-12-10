package household

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/valuation"
)

// Aggregator is the SINGLE cross-user reader for household surfaces. Per
// ADR-0008 and .claude/rules/go-backend.md, no other package may read across
// user_ids and this package must NEVER import pii_repo. The aggregator only
// returns aggregated values (sums, counts, percentages) and lightweight
// metadata — never raw transaction rows.
//
// Lifecycle filtering:
//   - LIVE aggregates (Dashboard, BudgetPace, GoalProgress current spend)
//     count only ACTIVE members (left_at IS NULL).
//   - HISTORICAL aggregates (returned alongside live ones where labeled)
//     include in-grace members (left_at IS NOT NULL AND now - left_at <= grace).
//   - PURGED members are excluded everywhere — they don't appear in
//     repository.ListMembersIncludingLeft to begin with.
type Aggregator struct {
	repo       repository.HouseholdAggregatorRepository
	households repository.HouseholdRepository
	val        *valuation.Service
	now        func() time.Time
}

func NewAggregator(
	repo repository.HouseholdAggregatorRepository,
	households repository.HouseholdRepository,
	val *valuation.Service,
) *Aggregator {
	return &Aggregator{
		repo:       repo,
		households: households,
		val:        val,
		now:        time.Now,
	}
}

// SetClock lets tests freeze time for grace-window assertions.
func (a *Aggregator) SetClock(fn func() time.Time) { a.now = fn }

// --- return types ---

// HouseholdDashboard mirrors the personal DashboardSummary but is keyed by
// household + aggregates only across opt-in shared accounts. All money fields
// are strings to preserve precision across the wire.
type HouseholdDashboard struct {
	FlowComplete bool         `json:"flow_complete"`
	Period       PeriodWindow `json:"period"`
	NetWorth     string       `json:"net_worth"` // sum across balance_only + balance_and_txns shares
	// NetWorthComplete is false when a shared position had no price within
	// the valuation stale window and was excluded from the total.
	NetWorthComplete bool   `json:"net_worth_complete"`
	NetWorthCurrency string `json:"net_worth_currency"`
	// NetWorthUnpriced names each asset left out of NetWorth (#601), so the
	// UI can say which price or exchange rate is missing; [] when complete.
	// Quote is the household reporting currency. Catalog data
	// only — never which member or account holds it.
	NetWorthUnpriced []UnpricedAsset               `json:"net_worth_unpriced"`
	Income           string                        `json:"income"`            // period; balance_and_txns only
	Spending         string                        `json:"spending"`          // period; balance_and_txns only
	AccountCount     int                           `json:"account_count"`     // shared accounts count (any visibility)
	TransactionCount int64                         `json:"transaction_count"` // period; balance_and_txns only
	ByCategory       []CategorySpendingItem        `json:"by_category"`       // period; balance_and_txns only
	LiveMemberCount  int                           `json:"live_member_count"`
	InGraceCount     int                           `json:"in_grace_count"`
	Members          []HouseholdMemberContribution `json:"members"` // per-member breakdown for the same period
}

// UnpricedAsset is a held asset with no fresh price into Quote.
type UnpricedAsset struct {
	AssetID int64  `json:"asset_id"`
	Symbol  string `json:"symbol"`
	Kind    string `json:"kind"`
	Quote   string `json:"quote"`
	// QuoteAssetID lets Set rate write the pair this headline reads, even
	// when the member setting it has a different primary currency.
	QuoteAssetID int64 `json:"quote_asset_id"`
}

// HouseholdMemberContribution is one row of the per-member tile strip on
// /h/dashboard. Each value is scoped to that member's shared accounts —
// `private` accounts contribute nothing here, and `balance_only` accounts
// only feed `NetWorthContribution` (their txns aren't visible).
//
// Privacy: this is still aggregator output — no raw transactions, no
// account names, just one row per active member with their own user_id
// (which the requester is already a peer of in the household scope, so
// it is not PII at this layer).
type HouseholdMemberContribution struct {
	FlowComplete         bool   `json:"flow_complete"`
	UserID               int64  `json:"user_id"`
	Role                 string `json:"role"`
	NetWorthContribution string `json:"net_worth_contribution"`
	SpendingContribution string `json:"spending_contribution"`
	AccountCount         int    `json:"account_count"`
}

// PeriodWindow is the resolved [from, to) window. Mirrors service.PeriodWindow
// in shape; we keep it local so service/household doesn't import service/.
type PeriodWindow struct {
	Key  string    `json:"key"`
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
}

type CategorySpendingItem struct {
	Complete   bool   `json:"complete"`
	CategoryID *int64 `json:"category_id"`
	Name       string `json:"name"`
	Amount     string `json:"amount"`
}

// BudgetPaceItem is one shared_budget rolled up with its current-period spend.
// Pace is spend / budget (when budget > 0); 0 otherwise.
type BudgetPaceItem struct {
	Currency         string `json:"currency"`
	SpendingComplete bool   `json:"spending_complete"`
	BudgetID         int64  `json:"budget_id"`
	CategoryID       int64  `json:"category_id"`
	// CategoryName is the tracked category's label (#615); "" if it is gone.
	CategoryName string `json:"category_name"`
	Period       string `json:"period"`
	Budget       string `json:"budget"`
	Spent        string `json:"spent"`
	// Carryover is the unspent balance rolled in from earlier months (zero
	// unless the budget has rollover on and the window is current_month).
	// Available = Budget + Carryover; Pace is Spent / Available.
	Carryover string `json:"carryover"`
	Available string `json:"available"`
	Remaining string `json:"remaining"` // Available - Spent (negative when over)
	Pace      string `json:"pace"`      // ratio 0..N (1.0 = on budget)
}

// BudgetSummary is the household's current-month budget totals (#589):
// budgeted, spent against budgets, and spent outside any budget. Figures
// are sums over balance_and_txns accounts of live members only — the same
// accounts BudgetPace and the Dashboard spending figure use — so
// SpentInBudgets + NotInBudget == Dashboard.Spending by construction. No
// raw transaction rows; Unbudgeted is a per-category sum.
type BudgetSummary struct {
	Currency         string            `json:"currency"`
	SpendingComplete bool              `json:"spending_complete"`
	Month            string            `json:"month"` // YYYY-MM
	PeriodStart      time.Time         `json:"period_start"`
	PeriodEnd        time.Time         `json:"period_end"` // exclusive
	BudgetCount      int               `json:"budget_count"`
	Budgeted         string            `json:"budgeted"`
	Carryover        string            `json:"carryover"`
	Available        string            `json:"available"`
	SpentInBudgets   string            `json:"spent_in_budgets"`
	Remaining        string            `json:"remaining"`
	NotInBudget      string            `json:"not_in_budget"`
	TotalSpending    string            `json:"total_spending"`
	Unbudgeted       []UnbudgetedSpend `json:"unbudgeted"`
}

// UnbudgetedSpend is one category's spending with no active shared budget
// (CategoryID nil = uncategorized). An aggregate, never a transaction.
type UnbudgetedSpend struct {
	CategoryID *int64 `json:"category_id"`
	Spent      string `json:"spent"`
}

// GoalProgressItem reports completion of a shared_goal.
type GoalProgressItem struct {
	GoalID        int64      `json:"goal_id"`
	Name          string     `json:"name"`
	TargetAmount  string     `json:"target_amount"`
	CurrentAmount string     `json:"current_amount"`
	Progress      string     `json:"progress"` // ratio 0..1
	TargetDate    *time.Time `json:"target_date,omitempty"`
}

// HouseholdAIContext is what the AI advisor sees when the requester is in a
// household. Includes the LIVE dashboard summary, the shared-thread list, AND
// the requester's PERSONAL threads — never another member's private threads.
type HouseholdAIContext struct {
	FlowComplete    bool            `json:"flow_complete"`
	HouseholdID     int64           `json:"household_id"`
	NetWorth        string          `json:"net_worth"`
	Income          string          `json:"income"`
	Spending        string          `json:"spending"`
	Period          PeriodWindow    `json:"period"`
	SharedThreads   []ThreadSummary `json:"shared_threads"`
	PersonalThreads []ThreadSummary `json:"personal_threads"`
}

// ThreadSummary excludes message content — the aggregator never returns raw
// chat bodies; the AI service hydrates messages on demand under tenant rules.
type ThreadSummary struct {
	ID                  int64     `json:"id"`
	UserID              int64     `json:"user_id"`
	Title               *string   `json:"title,omitempty"`
	SharedWithHousehold bool      `json:"shared_with_household"`
	UpdatedAt           time.Time `json:"updated_at"`
}

// AssetClassAllocation is one row of the household allocation rollup — the
// total value of shared positions whose asset kind matches, in the household
// quote currency (the owning member's primary currency). The wire string keeps
// NUMERIC precision intact. Complete is false when at least one position of
// this kind had no available price, so Value is a partial sum (#282) — the UI
// can flag the bucket as incomplete rather than understate it silently.
type AssetClassAllocation struct {
	Kind     string `json:"kind"`
	Value    string `json:"value"`
	Complete bool   `json:"complete"`
}

// NetWorthPoint is one (date, value) row of the household net-worth trend.
// Date is the month-end instant; Value is the rolled-up net worth across
// shared accounts owned by live members at that point, in the household quote
// currency. Complete is false when an asset held at that month-end had no
// available price — Value is then a partial sum (#282), not a silent $0.
type NetWorthPoint struct {
	Date     time.Time `json:"date"`
	Value    string    `json:"value"`
	Complete bool      `json:"complete"`
	// ByKind splits Value by asset kind (#374 drill-in), sorted by kind. The
	// slices sum to Value; a kind with an unpriced position is Complete=false.
	ByKind []AssetClassAllocation `json:"by_kind,omitempty"`
}

// AccountSummary is one row of the household account breakdown. Aggregator
// output: lightweight projection (name, type, balance, owner, visibility)
// — never a raw account row, never PII. The OwnerUserID is the household
// peer's user_id (already known to other members in /h/members) and is not
// treated as PII at this layer.
type AccountSummary struct {
	// Only share a date when every position has a balance observation from that day.
	BalanceCheckedOn *string `json:"balance_checked_on,omitempty"`
	AccountID        int64   `json:"account_id"`
	Name             string  `json:"name"`
	AccountType      string  `json:"account_type"`
	Currency         string  `json:"currency"`
	Balance          string  `json:"balance"`
	OwnerUserID      int64   `json:"owner_user_id"`
	Visibility       string  `json:"visibility"`
	// Complete is false when a position in this account had no price
	// observed within the valuation stale window — Balance may rest on a
	// stale rate, so the UI flags it as partial (#339, #282 contract).
	Complete bool `json:"complete"`
}

// --- core methods ---

// Dashboard returns the household-level rollup for the period. Aggregates over
// shared accounts owned by ACTIVE members (live). In-grace members are not
// included in live spend — but their member count is surfaced separately so
// the UI can hint at the lifecycle state.
func (a *Aggregator) Dashboard(ctx context.Context, householdID int64, period string) (*HouseholdDashboard, error) {
	if err := a.requireHousehold(ctx, householdID); err != nil {
		return nil, err
	}
	from, to, err := ResolvePeriod(period, a.now())
	if err != nil {
		return nil, err
	}

	live, inGrace, err := a.liveAndInGrace(ctx, householdID)
	if err != nil {
		return nil, err
	}
	liveUserIDs := userIDs(live)

	netWorthShares, err := a.repo.ListAccountShares(ctx, householdID,
		[]string{model.VisibilityBalanceOnly, model.VisibilityBalanceAndTxns})
	if err != nil {
		return nil, fmt.Errorf("list shares (net-worth): %w", err)
	}
	netWorthAccounts := filterAccountsByUsers(netWorthShares, liveUserIDs)

	txShares, err := a.repo.ListAccountShares(ctx, householdID,
		[]string{model.VisibilityBalanceAndTxns})
	if err != nil {
		return nil, fmt.Errorf("list shares (txns): %w", err)
	}
	txAccounts := filterAccountsByUsers(txShares, liveUserIDs)

	worth, err := a.valueSharedPositions(ctx, householdID, netWorthAccounts)
	if err != nil {
		return nil, err
	}
	flow, err := a.repo.PeriodIncomeSpending(ctx, householdID, txAccounts, from, to)
	if err != nil {
		return nil, fmt.Errorf("income/spending: %w", err)
	}
	txCount, err := a.repo.PeriodTransactionCount(ctx, txAccounts, from, to)
	if err != nil {
		return nil, fmt.Errorf("transaction count: %w", err)
	}
	rawCats, err := a.repo.CategoryAggregates(ctx, householdID, txAccounts, from, to)
	if err != nil {
		return nil, fmt.Errorf("category aggregates: %w", err)
	}
	cats := make([]CategorySpendingItem, 0, len(rawCats))
	for _, c := range rawCats {
		cats = append(cats, CategorySpendingItem{
			Complete:   c.Complete,
			CategoryID: c.CategoryID,
			Name:       c.Name,
			Amount:     c.Amount.String(),
		})
	}

	members, err := a.perMemberContributions(ctx, householdID, live, netWorthShares, txShares, from, to, worth.byMember)
	if err != nil {
		return nil, fmt.Errorf("per-member: %w", err)
	}

	return &HouseholdDashboard{
		Period:           PeriodWindow{Key: period, From: from, To: to},
		NetWorth:         worth.total.String(),
		NetWorthComplete: len(worth.unpriced) == 0,
		NetWorthCurrency: worth.currency,
		NetWorthUnpriced: worth.unpriced,
		Income:           flow.Inflow.String(),
		Spending:         flow.Outflow.String(),
		FlowComplete:     flow.Complete,
		AccountCount:     len(netWorthAccounts),
		TransactionCount: txCount,
		ByCategory:       cats,
		LiveMemberCount:  len(live),
		InGraceCount:     len(inGrace),
		Members:          members,
	}, nil
}

// perMemberContributions partitions the household's shared accounts by
// owning user_id and computes each active member's contribution to net
// worth (balance_only ∪ balance_and_txns) and period spending
// (balance_and_txns only). The result is ordered to match `live`'s
// canonical role-then-id sort.
//
// Members with no shared accounts at all are omitted — the UI's tile
// strip rendering each member regardless can fall back to the role chip
// from /h/members. This keeps the dashboard endpoint focused on aggregate
// contributions.
func (a *Aggregator) perMemberContributions(
	ctx context.Context,
	householdID int64,
	live []model.HouseholdMember,
	netWorthShares, txShares []repository.AccountShareView,
	from, to time.Time, worthByMember map[int64]decimal.Decimal,
) ([]HouseholdMemberContribution, error) {
	// Bucket account IDs by user.
	netWorthByUser := map[int64][]int64{}
	for _, s := range netWorthShares {
		netWorthByUser[s.UserID] = append(netWorthByUser[s.UserID], s.AccountID)
	}
	txByUser := map[int64][]int64{}
	for _, s := range txShares {
		txByUser[s.UserID] = append(txByUser[s.UserID], s.AccountID)
	}

	out := make([]HouseholdMemberContribution, 0, len(live))
	for _, m := range live {
		nwIDs := netWorthByUser[m.UserID]
		txIDs := txByUser[m.UserID]
		if len(nwIDs) == 0 && len(txIDs) == 0 {
			continue
		}
		flow, err := a.repo.PeriodIncomeSpending(ctx, householdID, txIDs, from, to)
		if err != nil {
			return nil, fmt.Errorf("period spend for user %d: %w", m.UserID, err)
		}
		out = append(out, HouseholdMemberContribution{
			UserID:               m.UserID,
			Role:                 m.Role,
			NetWorthContribution: worthByMember[m.UserID].String(),
			SpendingContribution: flow.Outflow.String(),
			FlowComplete:         flow.Complete,
			AccountCount:         len(nwIDs),
		})
	}
	return out, nil
}

// BudgetPace rolls up each shared_budget for the household against its
// current-period spend (across balance_and_txns shares owned by live members).
func (a *Aggregator) BudgetPace(ctx context.Context, householdID int64, period string) ([]BudgetPaceItem, error) {
	if err := a.requireHousehold(ctx, householdID); err != nil {
		return nil, err
	}
	now := a.now()
	from, to, err := ResolvePeriod(period, now)
	if err != nil {
		return nil, err
	}

	budgets, err := a.repo.ListSharedBudgets(ctx, householdID, "")
	if err != nil {
		return nil, fmt.Errorf("list household budgets: %w", err)
	}
	live, _, err := a.liveAndInGrace(ctx, householdID)
	if err != nil {
		return nil, err
	}
	liveUserIDs := userIDs(live)
	txShares, err := a.repo.ListAccountShares(ctx, householdID,
		[]string{model.VisibilityBalanceAndTxns})
	if err != nil {
		return nil, fmt.Errorf("list shares: %w", err)
	}
	txAccounts := filterAccountsByUsers(txShares, liveUserIDs)
	catIDs := make([]int64, 0, len(budgets))
	for _, b := range budgets {
		catIDs = append(catIDs, b.CategoryID)
	}
	names, err := a.repo.CategoryNames(ctx, catIDs)
	if err != nil {
		return nil, fmt.Errorf("category names: %w", err)
	}

	quote, err := a.repo.BudgetQuote(ctx, householdID, now)
	if err != nil {
		return nil, err
	}
	categories, err := a.repo.BudgetCategorySpend(ctx, quote.AssetID, txAccounts, from, to)
	if err != nil {
		return nil, err
	}
	byCategory := make(map[int64]repository.CategorySpendItem, len(categories))
	for _, c := range categories {
		if c.CategoryID != nil {
			byCategory[*c.CategoryID] = c
		}
	}
	out := make([]BudgetPaceItem, 0, len(budgets))
	for _, b := range budgets {
		category, found := byCategory[b.CategoryID]
		spent := category.Amount
		carry := repository.BudgetActual{}
		if b.Rollover && period == PeriodCurrentMonth {
			carry, err = a.monthlyCarryover(ctx, householdID, quote.USDAssetID, txAccounts, &b, from)
			if err != nil {
				return nil, err
			}
		}
		limit := b.Amount.Mul(quote.USDRate)
		carry.Amount = carry.Amount.Mul(quote.USDRate)
		available := limit.Add(carry.Amount)
		pace := decimal.Zero
		if !available.IsZero() {
			pace = spent.Div(available)
		}
		out = append(out, BudgetPaceItem{
			BudgetID:         b.ID,
			CategoryID:       b.CategoryID,
			CategoryName:     names[b.CategoryID],
			Period:           b.Period,
			Budget:           limit.String(),
			Spent:            spent.String(),
			Carryover:        carry.Amount.String(),
			Currency:         quote.Symbol,
			SpendingComplete: (!found || category.Complete) && !carry.MissingRate,
			Available:        available.String(),
			Remaining:        available.Sub(spent).String(),
			Pace:             pace.String(),
		})
	}
	return out, nil
}

// BudgetSummary returns the current month's shared-budget totals (#589).
// Shared budgets are tracked per calendar month, so every active budget
// counts, with the same spend and carryover as its BudgetPace card.
func (a *Aggregator) BudgetSummary(ctx context.Context, householdID int64) (*BudgetSummary, error) {
	if err := a.requireHousehold(ctx, householdID); err != nil {
		return nil, err
	}
	now := a.now()
	from, to, err := ResolvePeriod(PeriodCurrentMonth, now)
	if err != nil {
		return nil, err
	}
	budgets, err := a.repo.ListSharedBudgets(ctx, householdID, "")
	if err != nil {
		return nil, fmt.Errorf("list household budgets: %w", err)
	}
	live, _, err := a.liveAndInGrace(ctx, householdID)
	if err != nil {
		return nil, err
	}
	txShares, err := a.repo.ListAccountShares(ctx, householdID,
		[]string{model.VisibilityBalanceAndTxns})
	if err != nil {
		return nil, fmt.Errorf("list shares: %w", err)
	}
	txAccounts := filterAccountsByUsers(txShares, userIDs(live))

	quote, err := a.repo.BudgetQuote(ctx, householdID, now)
	if err != nil {
		return nil, err
	}
	spendingComplete := true
	var count int
	budgeted, carryover, spentIn := decimal.Zero, decimal.Zero, decimal.Zero
	inBudget := map[int64]bool{}
	for i := range budgets {
		b := &budgets[i]
		if !b.IsActive || inBudget[b.CategoryID] {
			continue
		}
		carry := repository.BudgetActual{}
		if b.Rollover {
			if carry, err = a.monthlyCarryover(ctx, householdID, quote.USDAssetID, txAccounts, b, from); err != nil {
				return nil, err
			}
		}
		count++
		budgeted = budgeted.Add(b.Amount)
		carryover = carryover.Add(carry.Amount)
		spendingComplete = spendingComplete && !carry.MissingRate
		inBudget[b.CategoryID] = true
	}

	cats, err := a.repo.BudgetCategorySpend(ctx, quote.AssetID, txAccounts, from, to)
	if err != nil {
		return nil, fmt.Errorf("month spending: %w", err)
	}
	total, notIn := decimal.Zero, decimal.Zero
	unbudgeted := make([]UnbudgetedSpend, 0, len(cats))
	for _, c := range cats {
		spendingComplete = spendingComplete && c.Complete
		total = total.Add(c.Amount)
		if c.CategoryID != nil && inBudget[*c.CategoryID] {
			spentIn = spentIn.Add(c.Amount)
			continue
		}
		if c.Amount.IsZero() && c.Complete {
			continue
		}
		notIn = notIn.Add(c.Amount)
		unbudgeted = append(unbudgeted, UnbudgetedSpend{CategoryID: c.CategoryID, Spent: c.Amount.String()})
	}
	budgeted = budgeted.Mul(quote.USDRate)
	carryover = carryover.Mul(quote.USDRate)
	available := budgeted.Add(carryover)
	return &BudgetSummary{
		Currency:         quote.Symbol,
		SpendingComplete: spendingComplete,
		Month:            from.Format("2006-01"),
		PeriodStart:      from,
		PeriodEnd:        to,
		BudgetCount:      count,
		Budgeted:         budgeted.String(),
		Carryover:        carryover.String(),
		Available:        available.String(),
		SpentInBudgets:   spentIn.String(),
		Remaining:        available.Sub(spentIn).String(),
		NotInBudget:      notIn.String(),
		TotalSpending:    total.String(),
		Unbudgeted:       unbudgeted,
	}, nil
}

// maxRolloverMonths mirrors the personal-budget cap (BudgetService).
const maxRolloverMonths = 36

// monthlyCarryover applies the personal rollover policy to a shared budget:
// the balance starts at b.RolloverStart (default zero) in the month the
// budget was created, each completed month adds (that month's limit - spent),
// and the balance never drops below zero. A month's limit comes from the
// budget's limit history, so editing the limit doesn't rewrite past months
// (#663). Spend is read through the same share/visibility filter as the
// current month, so it reflects today's shares, not historical ones.
func (a *Aggregator) monthlyCarryover(ctx context.Context, householdID, usdID int64, accountIDs []int64, b *model.Budget, currentFrom time.Time) (repository.BudgetActual, error) {
	created := b.CreatedAt.UTC()
	start := time.Date(created.Year(), created.Month(), 1, 0, 0, 0, 0, time.UTC)
	cur := time.Date(currentFrom.Year(), currentFrom.Month(), 1, 0, 0, 0, 0, time.UTC)
	earliest := cur.AddDate(0, -maxRolloverMonths, 0)
	carry := decimal.Zero
	if !earliest.After(start) {
		earliest = start
		carry = b.RolloverStart
	}
	if !earliest.Before(cur) {
		return repository.BudgetActual{Amount: carry}, nil
	}
	spend, err := a.repo.SpendingByCategoryMonthly(ctx, usdID, accountIDs, b.CategoryID, earliest, cur)
	if err != nil {
		return repository.BudgetActual{}, fmt.Errorf("rollover for budget %d: %w", b.ID, err)
	}
	history, err := a.repo.SharedBudgetAmountHistory(ctx, householdID, b.ID)
	if err != nil {
		return repository.BudgetActual{}, fmt.Errorf("limit history for budget %d: %w", b.ID, err)
	}
	missing := false
	for m := earliest; m.Before(cur); m = m.AddDate(0, 1, 0) {
		missing = missing || spend[m].MissingRate
		limit := service.LimitAt(history, b.Amount, m)
		carry = decimal.Max(decimal.Zero, carry.Add(limit).Sub(spend[m].Amount))
	}
	return repository.BudgetActual{Amount: carry, MissingRate: missing}, nil
}

// GoalProgress returns each shared_goal's progress ratio. No transaction
// queries — current_amount is canonical state.
func (a *Aggregator) GoalProgress(ctx context.Context, householdID int64) ([]GoalProgressItem, error) {
	if err := a.requireHousehold(ctx, householdID); err != nil {
		return nil, err
	}
	goals, err := a.repo.ListSharedGoals(ctx, householdID)
	if err != nil {
		return nil, fmt.Errorf("list household goals: %w", err)
	}
	out := make([]GoalProgressItem, 0, len(goals))
	for _, g := range goals {
		progress := decimal.Zero
		if !g.TargetAmount.IsZero() {
			progress = g.CurrentAmount.Div(g.TargetAmount)
		}
		out = append(out, GoalProgressItem{
			GoalID:        g.ID,
			Name:          g.Name,
			TargetAmount:  g.TargetAmount.String(),
			CurrentAmount: g.CurrentAmount.String(),
			Progress:      progress.String(),
			TargetDate:    g.TargetDate,
		})
	}
	return out, nil
}

// AIContext bundles the live dashboard summary, the household's shared
// threads, and the REQUESTER's personal threads. It NEVER returns another
// member's personal threads.
func (a *Aggregator) AIContext(ctx context.Context, householdID, requesterUserID int64) (*HouseholdAIContext, error) {
	if err := a.requireHousehold(ctx, householdID); err != nil {
		return nil, err
	}
	from, to, err := ResolvePeriod(PeriodCurrentMonth, a.now())
	if err != nil {
		return nil, err
	}

	live, _, err := a.liveAndInGrace(ctx, householdID)
	if err != nil {
		return nil, err
	}
	liveUserIDs := userIDs(live)
	nwShares, err := a.repo.ListAccountShares(ctx, householdID,
		[]string{model.VisibilityBalanceOnly, model.VisibilityBalanceAndTxns})
	if err != nil {
		return nil, err
	}
	nwAccounts := filterAccountsByUsers(nwShares, liveUserIDs)
	txShares, err := a.repo.ListAccountShares(ctx, householdID,
		[]string{model.VisibilityBalanceAndTxns})
	if err != nil {
		return nil, err
	}
	txAccounts := filterAccountsByUsers(txShares, liveUserIDs)

	worth, err := a.valueSharedPositions(ctx, householdID, nwAccounts)
	if err != nil {
		return nil, err
	}
	flow, err := a.repo.PeriodIncomeSpending(ctx, householdID, txAccounts, from, to)
	if err != nil {
		return nil, err
	}

	shared, err := a.repo.ListSharedThreads(ctx, householdID, 50)
	if err != nil {
		return nil, err
	}
	personal, err := a.repo.ListPersonalThreadsForUser(ctx, requesterUserID, 50)
	if err != nil {
		return nil, err
	}

	return &HouseholdAIContext{
		HouseholdID:     householdID,
		NetWorth:        worth.total.String(),
		Income:          flow.Inflow.String(),
		Spending:        flow.Outflow.String(),
		FlowComplete:    flow.Complete,
		Period:          PeriodWindow{Key: PeriodCurrentMonth, From: from, To: to},
		SharedThreads:   toThreadSummaries(shared),
		PersonalThreads: toThreadSummaries(personal),
	}, nil
}

// Allocation returns the household's positions rolled up by asset kind
// (fiat / equity / fund / crypto / …) across shared accounts owned by
// LIVE members. Visibility floor is balance_only — private accounts
// have no share row to begin with, so they're excluded by construction.
// In-grace members are excluded from this LIVE rollup.
func (a *Aggregator) Allocation(ctx context.Context, householdID int64) ([]AssetClassAllocation, error) {
	if err := a.requireHousehold(ctx, householdID); err != nil {
		return nil, err
	}
	live, _, err := a.liveAndInGrace(ctx, householdID)
	if err != nil {
		return nil, err
	}
	liveUserIDs := userIDs(live)
	shares, err := a.repo.ListAccountShares(ctx, householdID,
		[]string{model.VisibilityBalanceOnly, model.VisibilityBalanceAndTxns})
	if err != nil {
		return nil, fmt.Errorf("list shares: %w", err)
	}
	accountIDs := filterAccountsByUsers(shares, liveUserIDs)

	worth, err := a.valueSharedPositions(ctx, householdID, accountIDs)
	if err != nil {
		return nil, err
	}
	return worth.allocation, nil
}

type sharedValuation struct {
	currency   string
	total      decimal.Decimal
	byMember   map[int64]decimal.Decimal
	allocation []AssetClassAllocation
	unpriced   []UnpricedAsset
}

func (a *Aggregator) valueSharedPositions(ctx context.Context, householdID int64, accountIDs []int64) (*sharedValuation, error) {
	quote, err := a.repo.HouseholdQuote(ctx, householdID)
	if err != nil {
		return nil, fmt.Errorf("household quote currency: %w", err)
	}
	positions, err := a.repo.SharedPositions(ctx, accountIDs)
	if err != nil {
		return nil, fmt.Errorf("list shared positions: %w", err)
	}
	out := &sharedValuation{
		currency:   quote.Symbol,
		byMember:   make(map[int64]decimal.Decimal),
		allocation: []AssetClassAllocation{},
		unpriced:   []UnpricedAsset{},
	}
	now := a.now().UTC()
	missing := make(map[int64]bool)
	type classTotal struct {
		value   decimal.Decimal
		partial bool
	}
	byKind := make(map[string]classTotal)
	for _, p := range positions {
		class := byKind[p.Kind]
		v, err := a.val.Value(ctx, model.Position{AssetID: p.AssetID, Quantity: p.Quantity}, now, quote.ID)
		switch {
		case errors.Is(err, valuation.ErrStalePrice):
			class.partial = true
			if !missing[p.AssetID] {
				missing[p.AssetID] = true
				out.unpriced = append(out.unpriced, UnpricedAsset{
					AssetID: p.AssetID, Kind: p.Kind, Symbol: p.Symbol, Quote: quote.Symbol, QuoteAssetID: quote.ID,
				})
			}
		case err != nil:
			return nil, fmt.Errorf("value asset %d: %w", p.AssetID, err)
		default:
			class.value = class.value.Add(v)
			out.byMember[p.UserID] = out.byMember[p.UserID].Add(v)
			out.total = out.total.Add(v)
		}
		byKind[p.Kind] = class
	}
	for kind, class := range byKind {
		out.allocation = append(out.allocation, AssetClassAllocation{Kind: kind, Value: class.value.String(), Complete: !class.partial})
	}
	sort.Slice(out.allocation, func(i, j int) bool { return out.allocation[i].Kind < out.allocation[j].Kind })
	sort.Slice(out.unpriced, func(i, j int) bool { return out.unpriced[i].Symbol < out.unpriced[j].Symbol })
	return out, nil
}

// NetWorthTrend returns a month-end net-worth series for the trailing `months`
// calendar months ending at the aggregator's clock, via the unified valuation
// derivation (#282) — identical to the personal trend for the same account set
// + quote currency. At each month-end, quantity per asset is the transaction
// fold across the shared account set up to that date (ADR-0017), priced at
// that date in the household quote currency. A month-end with an unpriced asset
// is reported incomplete rather than silently understated.
//
// Defaults: months ≤ 0 → 12. Excludes private accounts and in-grace members
// — same lifecycle rules as Dashboard/Allocation.
func (a *Aggregator) NetWorthTrend(ctx context.Context, householdID int64, months int) ([]NetWorthPoint, error) {
	if err := a.requireHousehold(ctx, householdID); err != nil {
		return nil, err
	}
	if months <= 0 {
		months = 12
	}
	live, _, err := a.liveAndInGrace(ctx, householdID)
	if err != nil {
		return nil, err
	}
	liveUserIDs := userIDs(live)
	shares, err := a.repo.ListAccountShares(ctx, householdID,
		[]string{model.VisibilityBalanceOnly, model.VisibilityBalanceAndTxns})
	if err != nil {
		return nil, fmt.Errorf("list shares: %w", err)
	}
	accountIDs := filterAccountsByUsers(shares, liveUserIDs)

	quote, err := a.repo.HouseholdQuote(ctx, householdID)
	if err != nil {
		return nil, fmt.Errorf("household quote currency: %w", err)
	}

	// Same derivation + grid as the personal trend (valuation.Series over a
	// month-end grid), differing only in the account set (shared accounts of
	// live members) and quote currency (#282). positionsAt folds transactions
	// across the shared set up to each month-end — historical quantity from
	// the ledger, not today's positions.
	asOfs := valuation.MonthEndGrid(a.now(), months)
	val := a.val.WithStaleWindow(0)
	kindOf := map[int64]string{}
	byKind := map[time.Time][]AssetClassAllocation{}
	// Month-ends before the shared set's first position are unknown history,
	// not a $0 (#618).
	held := map[time.Time]bool{}
	series, err := val.Series(ctx, asOfs, quote.ID,
		func(ctx context.Context, asOf time.Time) ([]model.Position, error) {
			positions, err := a.repo.FoldByAccountSetAsOf(ctx, accountIDs, asOf)
			if err != nil {
				return nil, err
			}
			held[asOf] = len(positions) > 0
			var missing []int64
			for _, p := range positions {
				if _, ok := kindOf[p.AssetID]; !ok {
					missing = append(missing, p.AssetID)
				}
			}
			if len(missing) > 0 {
				kinds, err := a.repo.AssetKinds(ctx, missing)
				if err != nil {
					return nil, fmt.Errorf("asset kinds: %w", err)
				}
				for id, k := range kinds {
					kindOf[id] = k
				}
			}
			groups := map[string][]model.Position{}
			for _, p := range positions {
				groups[kindOf[p.AssetID]] = append(groups[kindOf[p.AssetID]], p)
			}
			kinds := make([]string, 0, len(groups))
			for k := range groups {
				kinds = append(kinds, k)
			}
			sort.Strings(kinds)
			for _, k := range kinds {
				v, err := val.ValuePositions(ctx, groups[k], asOf, quote.ID)
				if err != nil {
					return nil, fmt.Errorf("value kind %s: %w", k, err)
				}
				byKind[asOf] = append(byKind[asOf], AssetClassAllocation{Kind: k, Value: v.Value.String(), Complete: v.Complete()})
			}
			return positions, nil
		})
	if err != nil {
		return nil, fmt.Errorf("net worth series: %w", err)
	}
	out := make([]NetWorthPoint, 0, len(series))
	for _, p := range valuation.TrimUnknownStart(series, held) {
		out = append(out, NetWorthPoint{
			Date:     p.AsOf,
			Value:    p.Value.String(),
			Complete: p.Complete(),
			ByKind:   byKind[p.AsOf],
		})
	}
	return out, nil
}

// AccountSummaries returns one row per SHARED account, including
// balance_only and balance_and_txns (private accounts have no share row).
// Balance is computed in the account's own quote currency. Visibility comes
// from the share row so the UI can render the chip without an extra
// fetch. Owned by an in-grace member ⇒ excluded from live output.
func (a *Aggregator) AccountSummaries(ctx context.Context, householdID int64) ([]AccountSummary, error) {
	if err := a.requireHousehold(ctx, householdID); err != nil {
		return nil, err
	}
	live, _, err := a.liveAndInGrace(ctx, householdID)
	if err != nil {
		return nil, err
	}
	liveUserIDs := userIDs(live)
	shares, err := a.repo.ListAccountShares(ctx, householdID,
		[]string{model.VisibilityBalanceOnly, model.VisibilityBalanceAndTxns})
	if err != nil {
		return nil, fmt.Errorf("list shares: %w", err)
	}
	type shareMeta struct {
		visibility string
	}
	meta := make(map[int64]shareMeta, len(shares))
	accountIDs := make([]int64, 0, len(shares))
	for _, s := range shares {
		if _, ok := liveUserIDs[s.UserID]; !ok {
			continue
		}
		meta[s.AccountID] = shareMeta{visibility: s.Visibility}
		accountIDs = append(accountIDs, s.AccountID)
	}
	asOf := a.now()
	balances, err := a.repo.AccountBalances(ctx, accountIDs, asOf.Add(-a.val.StaleWindow()), asOf)
	if err != nil {
		return nil, fmt.Errorf("account balances: %w", err)
	}
	out := make([]AccountSummary, 0, len(balances))
	for _, b := range balances {
		out = append(out, AccountSummary{
			AccountID:        b.AccountID,
			Name:             b.Name,
			AccountType:      b.AccountType,
			Currency:         b.Currency,
			Balance:          b.Balance.String(),
			BalanceCheckedOn: b.BalanceCheckedOn,
			OwnerUserID:      b.OwnerUserID,
			Visibility:       meta[b.AccountID].visibility,
			Complete:         b.Complete,
		})
	}
	return out, nil
}

// CategoryTrendMonth is one month of a category's spend series (#367).
// Amount is a positive decimal string (outflow sign flipped).
type CategoryTrendMonth struct {
	Month  string `json:"month"` // YYYY-MM-DD (first of month)
	Amount string `json:"amount"`
}

// CategoryTrendItem is one category's month-over-month spend series across
// shared accounts, plus the this-month vs. trailing-average comparison
// (#367) — the household analogue of service.DashboardService.CategoryTrend.
// Wire-identical shape so the Insights hook renders both scopes uniformly.
type CategoryTrendItem struct {
	CategoryID      *int64               `json:"category_id"`
	Name            string               `json:"name"`
	Months          []CategoryTrendMonth `json:"months"`
	ThisMonth       string               `json:"this_month"`
	TrailingAverage string               `json:"trailing_average"`
	// TrailingMonths is how many months TrailingAverage averages (#692):
	// the window's earlier months on or after the book's first flow row.
	// 0 means there is no earlier month to compare with.
	TrailingMonths int `json:"trailing_months"`
	// PartialMonth is true when ThisMonth is the month still in progress
	// (#695): ThisMonth is month-to-date, so it is compared with
	// ExpectedByNow, the trailing average pro-rated to ElapsedDays of
	// DaysInMonth, not with the full-month average. For a completed month
	// ExpectedByNow equals TrailingAverage.
	PartialMonth  bool   `json:"partial_month"`
	ExpectedByNow string `json:"expected_by_now"`
	ElapsedDays   int    `json:"elapsed_days,omitempty"`
	DaysInMonth   int    `json:"days_in_month,omitempty"`
}

// MerchantSpendItem is one row of the household top-merchants view (#367).
// Amount is a positive decimal string (outflow sign flipped). Sourced only
// from balance_and_txns shares — a merchant name is transaction-level detail
// the same visibility floor already gates.
type MerchantSpendItem struct {
	Merchant string `json:"merchant"`
	Amount   string `json:"amount"`
	Count    int64  `json:"count"`
}

// CashFlowMonth is one month of the household income-vs-spending trend
// (#367). Inflow/Outflow are positive; Net = Inflow - Outflow.
type CashFlowMonth struct {
	Complete bool   `json:"complete"`
	Month    string `json:"month"`
	Inflow   string `json:"inflow"`
	Outflow  string `json:"outflow"`
	Net      string `json:"net"`
}

// CategoryTrend returns the month-over-month spending trend per category
// across the household's balance_and_txns shares owned by LIVE members
// (#367) — same visibility floor as BudgetPace/CategoryAggregates. Defaults
// to 6 months.
func (a *Aggregator) CategoryTrend(ctx context.Context, householdID int64, months int) ([]CategoryTrendItem, error) {
	return a.CategoryTrendThrough(ctx, householdID, a.now(), months)
}

// CategoryTrendThrough is CategoryTrend with the window ending at the month
// containing `through` — the household month stepper (#619), mirroring the
// personal DashboardService.CategoryTrendThrough (#611).
func (a *Aggregator) CategoryTrendThrough(ctx context.Context, householdID int64, through time.Time, months int) ([]CategoryTrendItem, error) {
	if err := a.requireHousehold(ctx, householdID); err != nil {
		return nil, err
	}
	if months <= 0 {
		months = 6
	}
	live, _, err := a.liveAndInGrace(ctx, householdID)
	if err != nil {
		return nil, err
	}
	liveUserIDs := userIDs(live)
	txShares, err := a.repo.ListAccountShares(ctx, householdID,
		[]string{model.VisibilityBalanceAndTxns})
	if err != nil {
		return nil, fmt.Errorf("list shares: %w", err)
	}
	txAccounts := filterAccountsByUsers(txShares, liveUserIDs)

	now := through.UTC()
	end := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, 1, 0)
	start := end.AddDate(0, -months, 0)

	rows, err := a.repo.CategoryTrend(ctx, txAccounts, now, months)
	if err != nil {
		return nil, fmt.Errorf("category trend: %w", err)
	}

	// The trailing average spans only months on or after the book's first
	// flow row (#692): a month before the user had any data is unknown,
	// not zero spending, and counting it would inflate every delta.
	earliest, err := a.repo.EarliestFlowDate(ctx, txAccounts)
	if err != nil {
		return nil, fmt.Errorf("earliest flow date: %w", err)
	}
	firstMonth := end // no flow rows: no earlier month counts
	if earliest != nil {
		firstMonth = time.Date(earliest.Year(), earliest.Month(), 1, 0, 0, 0, 0, time.UTC)
	}

	// catKey groups by category value, not pointer identity — each SQL row
	// scan allocates a fresh *int64 even for the same category id, so using
	// r.CategoryID directly as (part of) a map key would split one category
	// into as many buckets as it has rows across the window.
	type catKey struct {
		hasID bool
		id    int64
		name  string
	}
	byCat := map[catKey]map[time.Time]decimal.Decimal{}
	var order []catKey
	for _, r := range rows {
		k := catKey{name: r.Name}
		if r.CategoryID != nil {
			k.hasID = true
			k.id = *r.CategoryID
		}
		if _, ok := byCat[k]; !ok {
			byCat[k] = map[time.Time]decimal.Decimal{}
			order = append(order, k)
		}
		byCat[k][r.Month.UTC()] = r.Amount
	}

	// The month in progress is month-to-date; its comparison is pro-rated
	// to the days elapsed so early in a month nothing reads as a drop (#695).
	partial, elapsed, daysInMonth := service.MonthProgress(through, a.now())
	items := make([]CategoryTrendItem, 0, len(order))
	for _, k := range order {
		monthAmts := byCat[k]
		monthsOut := make([]CategoryTrendMonth, 0, months)
		trailingSum := decimal.Zero
		trailingCount := 0
		thisMonth := decimal.Zero
		for i := 0; i < months; i++ {
			m := start.AddDate(0, i, 0)
			amt, ok := monthAmts[m]
			if !ok {
				amt = decimal.Zero
			}
			monthsOut = append(monthsOut, CategoryTrendMonth{Month: m.Format("2006-01-02"), Amount: amt.String()})
			if i == months-1 {
				thisMonth = amt
			} else if !m.Before(firstMonth) {
				trailingSum = trailingSum.Add(amt)
				trailingCount++
			}
		}
		trailingAvg := decimal.Zero
		if trailingCount > 0 {
			trailingAvg = trailingSum.Div(decimal.NewFromInt(int64(trailingCount)))
		}
		var categoryID *int64
		if k.hasID {
			id := k.id
			categoryID = &id
		}
		items = append(items, CategoryTrendItem{
			CategoryID:      categoryID,
			Name:            k.name,
			Months:          monthsOut,
			ThisMonth:       thisMonth.String(),
			TrailingAverage: trailingAvg.String(),
			TrailingMonths:  trailingCount,
			PartialMonth:    partial,
			ExpectedByNow:   service.ProrateToDate(trailingAvg, elapsed, daysInMonth).String(),
			ElapsedDays:     elapsed,
			DaysInMonth:     daysInMonth,
		})
	}
	sort.SliceStable(items, func(i, j int) bool {
		vi, _ := decimal.NewFromString(items[i].ThisMonth)
		vj, _ := decimal.NewFromString(items[j].ThisMonth)
		return vi.GreaterThan(vj)
	})
	return items, nil
}

// SpendByCategory returns spending by category over [from, to) across the
// household's balance_and_txns shares owned by LIVE members (#619): the
// same predicate as personal Insights (positive outflow, refunds netted,
// income and transfers excluded), so the household spending band and its
// month stepper read like personal. balance_only accounts never contribute
// category rows. Bounds default to the current calendar month.
func (a *Aggregator) SpendByCategory(ctx context.Context, householdID int64, from, to time.Time) ([]CategorySpendingItem, error) {
	if err := a.requireHousehold(ctx, householdID); err != nil {
		return nil, err
	}
	if from.IsZero() || to.IsZero() {
		f, t, err := ResolvePeriod(PeriodCurrentMonth, a.now())
		if err != nil {
			return nil, err
		}
		from, to = f, t
	}
	live, _, err := a.liveAndInGrace(ctx, householdID)
	if err != nil {
		return nil, err
	}
	txShares, err := a.repo.ListAccountShares(ctx, householdID,
		[]string{model.VisibilityBalanceAndTxns})
	if err != nil {
		return nil, fmt.Errorf("list shares: %w", err)
	}
	txAccounts := filterAccountsByUsers(txShares, userIDs(live))

	rows, err := a.repo.CategorySpend(ctx, householdID, txAccounts, from, to)
	if err != nil {
		return nil, fmt.Errorf("category spend: %w", err)
	}
	out := make([]CategorySpendingItem, 0, len(rows))
	for _, r := range rows {
		out = append(out, CategorySpendingItem{
			CategoryID: r.CategoryID,
			Name:       r.Name,
			Amount:     r.Amount.String(),
			Complete:   r.Complete,
		})
	}
	return out, nil
}

// TopMerchants returns the top-spending merchants over [from, to) across
// the household's balance_and_txns shares owned by LIVE members (#367).
func (a *Aggregator) TopMerchants(ctx context.Context, householdID int64, from, to time.Time, limit int) ([]MerchantSpendItem, error) {
	if err := a.requireHousehold(ctx, householdID); err != nil {
		return nil, err
	}
	if from.IsZero() || to.IsZero() {
		f, t, err := ResolvePeriod(PeriodCurrentMonth, a.now())
		if err != nil {
			return nil, err
		}
		from, to = f, t
	}
	live, _, err := a.liveAndInGrace(ctx, householdID)
	if err != nil {
		return nil, err
	}
	liveUserIDs := userIDs(live)
	txShares, err := a.repo.ListAccountShares(ctx, householdID,
		[]string{model.VisibilityBalanceAndTxns})
	if err != nil {
		return nil, fmt.Errorf("list shares: %w", err)
	}
	txAccounts := filterAccountsByUsers(txShares, liveUserIDs)

	rows, err := a.repo.TopMerchants(ctx, txAccounts, from, to, limit)
	if err != nil {
		return nil, fmt.Errorf("top merchants: %w", err)
	}
	out := make([]MerchantSpendItem, 0, len(rows))
	for _, r := range rows {
		out = append(out, MerchantSpendItem{Merchant: r.Merchant, Amount: r.Amount.String(), Count: r.Count})
	}
	return out, nil
}

// CashFlow returns the trailing `months` months of income vs. spending
// across the household's balance_and_txns shares owned by LIVE members
// (#367) — the household analogue of service.DashboardService.CashFlow.
// Defaults to 6 months.
func (a *Aggregator) CashFlow(ctx context.Context, householdID int64, months int) ([]CashFlowMonth, error) {
	return a.CashFlowThrough(ctx, householdID, a.now(), months)
}

// CashFlowThrough is CashFlow with the window ending at the month containing
// `through` — the household month stepper's Income/Spending/Net tiles (#619).
func (a *Aggregator) CashFlowThrough(ctx context.Context, householdID int64, through time.Time, months int) ([]CashFlowMonth, error) {
	if err := a.requireHousehold(ctx, householdID); err != nil {
		return nil, err
	}
	if months <= 0 {
		months = 6
	}
	live, _, err := a.liveAndInGrace(ctx, householdID)
	if err != nil {
		return nil, err
	}
	liveUserIDs := userIDs(live)
	txShares, err := a.repo.ListAccountShares(ctx, householdID,
		[]string{model.VisibilityBalanceAndTxns})
	if err != nil {
		return nil, fmt.Errorf("list shares: %w", err)
	}
	txAccounts := filterAccountsByUsers(txShares, liveUserIDs)

	rows, err := a.repo.CashFlowByMonth(ctx, householdID, txAccounts, through, months)
	if err != nil {
		return nil, fmt.Errorf("cash flow: %w", err)
	}
	out := make([]CashFlowMonth, 0, len(rows))
	for _, r := range rows {
		out = append(out, CashFlowMonth{
			Complete: r.Complete,
			Month:    r.Month.Format("2006-01-02"),
			Inflow:   r.Inflow.String(),
			Outflow:  r.Outflow.String(),
			Net:      r.Net.String(),
		})
	}
	return out, nil
}

// --- internal helpers ---

func (a *Aggregator) requireHousehold(ctx context.Context, householdID int64) error {
	if _, err := a.households.GetByID(ctx, householdID); err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return ErrHouseholdNotFound
		}
		return err
	}
	return nil
}

// liveAndInGrace partitions members into active and in-grace lists, using
// the household's grace_period_days as the cutoff for "in-grace". Purged
// members are absent from ListMembersIncludingLeft.
func (a *Aggregator) liveAndInGrace(ctx context.Context, householdID int64) ([]model.HouseholdMember, []model.HouseholdMember, error) {
	hh, err := a.households.GetByID(ctx, householdID)
	if err != nil {
		return nil, nil, err
	}
	all, err := a.repo.ListMembersIncludingLeft(ctx, householdID)
	if err != nil {
		return nil, nil, fmt.Errorf("list members: %w", err)
	}
	now := a.now()
	grace := time.Duration(hh.GracePeriodDays) * 24 * time.Hour
	var live, inGrace []model.HouseholdMember
	for _, m := range all {
		if m.LeftAt == nil {
			live = append(live, m)
			continue
		}
		if now.Sub(*m.LeftAt) <= grace {
			inGrace = append(inGrace, m)
		}
		// Beyond grace: dropped from BOTH lists. The purge runner (deferred)
		// will set purged_at; until then the row is invisible to live readers.
	}
	return live, inGrace, nil
}

func userIDs(members []model.HouseholdMember) map[int64]struct{} {
	out := make(map[int64]struct{}, len(members))
	for _, m := range members {
		out[m.UserID] = struct{}{}
	}
	return out
}

func filterAccountsByUsers(shares []repository.AccountShareView, allowedUsers map[int64]struct{}) []int64 {
	out := make([]int64, 0, len(shares))
	for _, s := range shares {
		if _, ok := allowedUsers[s.UserID]; ok {
			out = append(out, s.AccountID)
		}
	}
	return out
}

func toThreadSummaries(threads []model.AIThread) []ThreadSummary {
	out := make([]ThreadSummary, 0, len(threads))
	for _, t := range threads {
		out = append(out, ThreadSummary{
			ID:                  t.ID,
			UserID:              t.UserID,
			Title:               t.Title,
			SharedWithHousehold: t.SharedWithHousehold,
			UpdatedAt:           t.UpdatedAt,
		})
	}
	return out
}
