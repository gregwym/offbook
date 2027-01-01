package service_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

// portfolio builds ledgers of investment accounts. Today is May 15, 2026.
type portfolio struct {
	*testing.T
	g    *gorm.DB
	svc  *service.DashboardService
	user int64
	usd  int64
}

func newPortfolio(t *testing.T) *portfolio {
	t.Helper()
	svc, user, _, g := newDashboardSvc(t)
	return &portfolio{t, g, svc, user, testutil.LookupUSDAssetID(t, g)}
}

func on(month time.Month, day int) time.Time {
	return time.Date(2026, month, day, 0, 0, 0, 0, time.UTC)
}

func (p *portfolio) account(name, accountType string) int64 {
	p.Helper()
	a := &model.Account{UserID: p.user, Name: name, InstitutionSlug: "fixture", AccountType: accountType, Currency: "USD"}
	if err := p.g.Create(a).Error; err != nil {
		p.Fatal(err)
	}
	p.Cleanup(func() {
		for _, rows := range []any{&model.Transaction{}, &model.Position{}} {
			p.g.Unscoped().Where("account_id = ?", a.ID).Delete(rows)
		}
		p.g.Unscoped().Delete(a)
	})
	return a.ID
}

func (p *portfolio) coin(symbol string) int64 {
	p.Helper()
	var a model.Asset
	if err := p.g.Where(model.Asset{Symbol: symbol, Kind: model.AssetKindCrypto}).FirstOrCreate(&a).Error; err != nil {
		p.Fatal(err)
	}
	return a.ID
}

// prices saves closes, given as day, price, day, price.
func (p *portfolio) prices(asset int64, closes ...any) {
	p.Helper()
	for i := 0; i < len(closes); i += 2 {
		insertNetWorthPrice(p.T, p.g, asset, p.usd, closes[i+1].(string), closes[i].(time.Time))
	}
}

func (p *portfolio) entry(account, asset int64, day time.Time, amount, slug string) *model.Transaction {
	p.Helper()
	kind := model.KindFlow
	row := &model.Transaction{UserID: p.user, AccountID: account, AssetID: asset, Amount: decimal.RequireFromString(amount), TransactionDate: day, Source: "manual"}
	switch slug {
	case model.KindOpeningBalance, model.KindAdjustment, model.KindTradeLeg:
		kind = slug
	case "":
	default:
		id := categorySlugID(p.T, p.g, slug)
		row.CategoryID = &id
	}
	row.Kind = kind
	if err := p.g.Create(row).Error; err != nil {
		p.Fatal(err)
	}
	return row
}

func (p *portfolio) trade(account int64, day time.Time, in int64, received string, out int64, given string) {
	p.Helper()
	a, b := p.entry(account, in, day, received, model.KindTradeLeg), p.entry(account, out, day, "-"+given, model.KindTradeLeg)
	for _, pair := range [][2]*model.Transaction{{a, b}, {b, a}} {
		if err := p.g.Model(pair[0]).Update("transfer_pair_id", pair[1].ID).Error; err != nil {
			p.Fatal(err)
		}
	}
}

// settle holds what the ledger adds up to.
func (p *portfolio) settle() {
	p.Helper()
	if err := p.g.Exec(`INSERT INTO positions (user_id, account_id, asset_id, quantity)
		SELECT user_id, account_id, asset_id, SUM(amount) FROM transactions WHERE user_id = ? AND deleted_at IS NULL GROUP BY 1, 2, 3`, p.user).Error; err != nil {
		p.Fatal(err)
	}
}

func (p *portfolio) read(q service.PortfolioQuery) *service.Portfolio {
	p.Helper()
	out, err := p.svc.Portfolio(p.Context(), repository.PersonalBook(p.user), q)
	if err != nil {
		p.Fatal(err)
	}
	if sum := out.Start.Add(out.NetDeposits.Total).Add(out.Gain.Total); !sum.Equal(out.End) {
		p.Errorf("start %s + net deposits %s + gain %s = %s, but the end is %s", out.Start, out.NetDeposits.Total, out.Gain.Total, sum, out.End)
	}
	parts := out.NetDeposits.Deposits.Add(out.NetDeposits.Withdrawals).Add(out.NetDeposits.Other)
	if !parts.Equal(out.NetDeposits.Total) {
		p.Errorf("the parts of the net deposits %+v do not add up", out.NetDeposits)
	}
	if n := len(out.Points); n > 0 {
		last := out.Points[n-1]
		if !last.Value.Equal(out.End) || !last.Gain.Equal(out.Gain.Total) || !last.NetDeposits.Equal(out.NetDeposits.Total) {
			p.Errorf("the last point %+v is not the end", last)
		}
	}
	for _, h := range out.Holdings {
		if h.Value != nil && !h.Start.Add(h.NetInvested).Add(h.Gain.Total).Equal(*h.Value) {
			p.Errorf("%s does not add up: %+v", h.Symbol, h)
		}
	}
	return out
}

func year() service.Span { return service.Span{From: on(1, 1), To: on(5, 16)} }

func want(t *testing.T, what string, got decimal.Decimal, value string) {
	t.Helper()
	if !got.Equal(decimal.RequireFromString(value)) {
		t.Errorf("%s = %s, want %s", what, got, value)
	}
}

func holdingOf(t *testing.T, r *service.Portfolio, asset int64) service.PortfolioHolding {
	t.Helper()
	i := slices.IndexFunc(r.Holdings, func(h service.PortfolioHolding) bool { return h.AssetID == asset })
	if i < 0 {
		t.Fatalf("no holding of asset %d in %+v", asset, r.Holdings)
	}
	return r.Holdings[i]
}

func TestPortfolio_GainAndReturn(t *testing.T) {
	p := newPortfolio(t)
	fund := fundAsset(t, p.g, "PFUND")
	p.prices(fund, on(1, 9), "100", on(3, 1), "110", on(5, 1), "120")
	broker := p.account("Broker", "investment")
	p.entry(broker, p.usd, on(1, 10), "1000", model.KindOpeningBalance)
	p.entry(broker, fund, on(1, 10), "10", model.KindOpeningBalance)
	p.entry(broker, p.usd, on(2, 1), "500", "transfer")
	p.trade(broker, on(2, 2), fund, "5", p.usd, "500")
	p.entry(broker, p.usd, on(3, 10), "20", "dividends")
	p.entry(broker, p.usd, on(4, 1), "-5", "fees-and-charges")
	p.trade(broker, on(4, 10), p.usd, "330", fund, "3")
	p.entry(broker, p.usd, on(5, 5), "-200", "")
	p.settle()

	r := p.read(service.PortfolioQuery{Span: year()})
	if r.From != "2026-01-10" || r.To != "2026-05-15" || len(r.Joined) != 0 || !r.Current || !r.Complete || r.Interval != "week" {
		t.Errorf("covers %s to %s by %s, joined %v, current %t, complete %t", r.From, r.To, r.Interval, r.Joined, r.Current, r.Complete)
	}
	if r.Points[0].Date != "2026-01-09" || *r.Accounts[0].RecordsFrom != "2026-01-10" || !r.Accounts[0].StartsWith {
		t.Errorf("starts with %+v from %+v", r.Points[0], r.Accounts)
	}
	want(t, "start", r.Start, "2000")
	want(t, "end", r.End, "2585")
	want(t, "deposits", r.NetDeposits.Deposits, "500")
	want(t, "withdrawals", r.NetDeposits.Withdrawals, "-200")
	want(t, "gain", r.Gain.Total, "285")
	want(t, "market change", r.Gain.Market, "270")
	want(t, "dividends", r.Gain.Dividends, "20")
	want(t, "fees", r.Gain.Fees, "5")
	// 110/100 on 1,500 of 2,500, then the dividend, the fee and 120/110.
	want(t, "return", *r.Return, "0.114")
	h := holdingOf(t, r, fund)
	want(t, "fund quantity", h.Quantity, "12")
	want(t, "fund gain", h.Gain.Total, "270")
	want(t, "fund invested", h.NetInvested, "170")
	want(t, "cash gain", holdingOf(t, r, p.usd).Gain.Total, "15")
	if h.Cost != nil { // The first ten came without a price.
		t.Errorf("fund cost %s", h.Cost)
	}
	if len(h.Trend) != 24 || !h.Trend[0].Price.Equal(decimal.NewFromInt(100)) || !h.Trend[23].Price.Equal(decimal.NewFromInt(120)) {
		t.Errorf("trend %v", h.Trend)
	}
	income := decimal.Zero
	for _, step := range r.Income {
		income = income.Add(step.Dividends)
	}
	want(t, "income over time", income, "20")
	if r.Activities != 6 || len(r.Activity) != 5 || r.Activity[0].Kind != service.ActivityWithdrawal || r.Activity[1].Kind != service.ActivitySell {
		t.Errorf("%d activities, latest %+v", r.Activities, r.Activity)
	}
	if a := r.Activity[1]; a.AssetID != fund || !a.Value.Equal(decimal.NewFromInt(330)) || !a.Quantity.Equal(decimal.NewFromInt(-3)) || a.CounterSymbol != "USD" {
		t.Errorf("sale %+v", a)
	}

	// Before the records there is nothing to say, and the days need an order.
	past := p.read(service.PortfolioQuery{Span: service.Span{From: on(1, 1), To: on(1, 9)}})
	if len(past.Points) != 0 || past.Return != nil || *past.Accounts[0].RecordsFrom != "2026-01-10" {
		t.Errorf("before the records: %+v", past)
	}
	// A past range holds what was held then.
	march := p.read(service.PortfolioQuery{Span: service.Span{From: on(3, 1), To: on(4, 1), Every: "month"}})
	if march.Current || len(march.Joined) != 0 || len(march.Points) != 2 {
		t.Errorf("march = %+v", march)
	}
	want(t, "end of March", march.End, "2670")
	for _, bad := range []service.PortfolioQuery{
		{Span: service.Span{From: on(4, 1), To: on(4, 1)}}, {Span: year(), AccountID: 1 << 40},
	} {
		if _, err := p.svc.Portfolio(t.Context(), repository.PersonalBook(p.user), bad); err == nil {
			t.Errorf("%+v was accepted", bad)
		} else if _, ok := errors.AsType[*service.InputError](err); !ok {
			t.Errorf("%+v: %v", bad, err)
		}
	}
}

func TestPortfolio_NoReturnWithoutInvestedValue(t *testing.T) {
	p := newPortfolio(t)
	wallet := p.account("Wallet", "crypto")
	p.entry(wallet, p.coin("PNOQUOTE"), on(1, 10), "7", "transfer")
	p.entry(wallet, p.usd, on(3, 1), "100", "transfer")
	p.entry(wallet, p.usd, on(4, 1), "10", "interest")
	p.settle()

	unpriced := p.read(service.PortfolioQuery{Span: service.Span{From: on(1, 1), To: on(3, 1)}})
	if unpriced.Complete || unpriced.Return != nil || len(unpriced.Points) == 0 {
		t.Fatalf("no priced capital: complete %t, return %v, points %d", unpriced.Complete, unpriced.Return, len(unpriced.Points))
	}
	for _, pt := range unpriced.Points {
		if pt.Return != nil {
			t.Errorf("no priced capital on %s: %v", pt.Date, pt.Return)
		}
	}

	funded := p.read(service.PortfolioQuery{Span: year()})
	if funded.Return == nil {
		t.Fatal("a later deposit starts a comparable period")
	}
	want(t, "return on priced capital", *funded.Return, "0.1")
}

// Coins are bought with stablecoins, swapped, paid as rewards and moved between
// accounts, and some have no price.
func TestPortfolio_CoinsAndTransfers(t *testing.T) {
	p := newPortfolio(t)
	coin, other, stable, unknown, late := p.coin("PCOIN"), p.coin("POTHER"), p.coin("USDC"), p.coin("PUNKNOWN"), p.coin("PLATE")
	p.prices(coin, on(1, 1), "10")
	p.prices(other, on(1, 1), "5", on(4, 20), "6")
	p.prices(stable, on(1, 1), "1")
	p.prices(late, on(4, 1), "3", on(5, 1), "4")
	wallet, broker := p.account("Wallet", "crypto"), p.account("Broker", "investment")
	p.entry(wallet, p.usd, on(2, 1), "1000", "transfer")
	p.trade(wallet, on(2, 2), stable, "1000", p.usd, "1000")
	p.trade(wallet, on(2, 3), coin, "50", stable, "500")
	p.trade(wallet, on(2, 4), other, "20", coin, "10")
	p.entry(wallet, coin, on(3, 1), "1", "rewards")
	p.entry(wallet, unknown, on(3, 2), "7", "rewards")
	p.entry(wallet, late, on(3, 3), "10", "")
	p.trade(wallet, on(3, 4), late, "5", stable, "10")
	// Money on its way to the other account.
	p.entry(wallet, stable, on(4, 28), "-100", "transfer")
	p.entry(broker, stable, on(4, 30), "100", "transfer")
	p.settle()

	r := p.read(service.PortfolioQuery{Span: year()})
	if r.From != "2026-02-01" || len(r.Joined) != 0 {
		t.Errorf("starts on %s, joined %v: an account that began empty brings nothing in", r.From, r.Joined)
	}
	want(t, "start", r.Start, "0")
	// 41 coins, 20 others, 490 stable and 15 late ones.
	want(t, "end", r.End, "1080")
	// 1,000 came in, 10 paid for something without a price, and the late coin
	// counts from its first price.
	want(t, "net deposits", r.NetDeposits.Total, "1035")
	want(t, "gain", r.Gain.Total, "45")
	want(t, "rewards", r.Gain.Rewards, "10")
	want(t, "market change", r.Gain.Market, "35")
	// ADR 0045: even when the test author knows these belong together,
	// the ledger only identifies each one's direction.
	want(t, "withdrawals", r.NetDeposits.Withdrawals, "-100")
	want(t, "money deposited", r.NetDeposits.Deposits, "1100")
	want(t, "changes in price coverage", r.NetDeposits.Other, "35")
	if r.Complete || len(r.Unpriced) != 2 || r.Unpriced[0].Symbol != "PLATE" || *r.Unpriced[0].PricedFrom != "2026-04-01" || r.Unpriced[1].PricedFrom != nil {
		t.Errorf("unpriced %+v, complete %t", r.Unpriced, r.Complete)
	}
	if h := holdingOf(t, r, stable); len(h.Accounts) != 2 || h.Kind != model.AssetKindFiat || h.Cost != nil {
		t.Errorf("stablecoin %+v", h)
	}
	if h := holdingOf(t, r, unknown); h.Value != nil || h.Price != nil || !h.Quantity.Equal(decimal.NewFromInt(7)) {
		t.Errorf("unpriced coin %+v", h)
	}
	rows, count, err := p.svc.PortfolioActivity(t.Context(), repository.PersonalBook(p.user), service.PortfolioActivityQuery{
		PortfolioQuery: service.PortfolioQuery{Span: year()}, Day: "2026-04-01", AssetID: late, Limit: 10,
	})
	if err != nil || count != 1 || len(rows) != 1 || rows[0].Kind != service.ActivityPriced {
		t.Fatalf("first price in the original period: %+v, %v", rows, err)
	}
	want(t, "swapped coin", holdingOf(t, r, other).Gain.Total, "20") // Worth 100 when bought.

	activity := func(kind string, asset int64) []string {
		t.Helper()
		rows, total, err := p.svc.PortfolioActivity(t.Context(), repository.PersonalBook(p.user), service.PortfolioActivityQuery{
			PortfolioQuery: service.PortfolioQuery{Span: year()}, Kind: kind, AssetID: asset, Limit: 50,
		})
		if err != nil || total != len(rows) {
			t.Fatalf("%d of %d rows, %v", len(rows), total, err)
		}
		var out []string
		for _, a := range rows {
			out = append(out, a.Date[5:]+" "+a.Kind+" "+a.Symbol)
		}
		return out
	}
	for _, tc := range []struct {
		kind  string
		asset int64
		want  []string
	}{
		{"income", 0, []string{"03-02 reward PUNKNOWN", "03-01 reward PCOIN"}},
		{"deposits", 0, []string{"04-30 deposit USDC", "04-28 withdrawal USDC", "04-01 priced PLATE", "03-04 buy PLATE", "02-01 deposit USD"}},
		{"buy", coin, []string{"02-04 buy POTHER", "02-03 buy PCOIN"}},
	} {
		if got := activity(tc.kind, tc.asset); !slices.Equal(got, tc.want) {
			t.Errorf("%s of %d = %v, want %v", tc.kind, tc.asset, got, tc.want)
		}
	}
	if _, _, err := p.svc.PortfolioActivity(t.Context(), repository.PersonalBook(p.user), service.PortfolioActivityQuery{Kind: "magic"}); err == nil {
		t.Error("an unknown kind was accepted")
	}

	// Seen on its own, the other account was paid from outside.
	one := p.read(service.PortfolioQuery{Span: year(), AccountID: broker})
	want(t, "one account", one.End, "100")
	want(t, "its deposits", one.NetDeposits.Deposits, "100")
	if len(one.Accounts) != 2 || one.From != "2026-04-30" || one.Accounts[0].Selected {
		t.Errorf("one account: %+v", one.Accounts)
	}
}

// Records of one account start later than those of another, and the accounts
// now hold something the ledger does not explain.
func TestPortfolio_LaterAccountAndUnexplained(t *testing.T) {
	p := newPortfolio(t)
	fund := fundAsset(t, p.g, "PCOMMON")
	p.prices(fund, on(1, 1), "10", on(5, 1), "12")
	old, young := p.account("Old", "investment"), p.account("Young", "investment")
	p.entry(old, fund, on(1, 5), "10", model.KindOpeningBalance)
	p.entry(old, p.usd, on(5, 12), "-30", model.KindAdjustment)
	p.entry(young, p.usd, on(4, 1), "50", model.KindOpeningBalance)
	p.entry(young, fund, on(4, 1), "2", model.KindTradeLeg) // The other side is missing.
	p.entry(young, fund, on(4, 20), "3", model.KindOpeningBalance)
	p.settle()
	if err := p.g.Exec("UPDATE positions SET quantity = quantity + 1 WHERE account_id = ? AND asset_id = ?", old, fund).Error; err != nil {
		t.Fatal(err)
	}
	// The bank reported a cost for the ten units the ledger explains.
	seedBankCost(t, p.g, p.user, old, fund, "10", "90")

	r := p.read(service.PortfolioQuery{Span: year()})
	if r.From != "2026-01-05" || !slices.Equal(r.Joined, []service.PortfolioJoined{{AccountID: young, From: "2026-04-01"}}) {
		t.Errorf("from %s, joined %v", r.From, r.Joined)
	}
	want(t, "start", r.Start, "100") // The young account has no part in it.
	// Ten and five, one more that nobody explained, 50 and -30 in cash.
	want(t, "end", r.End, "212")
	want(t, "net deposits", r.NetDeposits.Total, "82") // 50 and 30 already held, 20 - 30 + 12
	want(t, "deposits", r.NetDeposits.Deposits, "20")
	want(t, "gain", r.Gain.Total, "30")
	// 10 to 12 on 150 of 200, then -30. What the young account brought in is
	// no return.
	if r.Return == nil {
		t.Error("an adjustment is no reason to have no return")
	} else {
		want(t, "return", *r.Return, "0.15")
	}
	if a := r.Activity[0]; a.Kind != service.ActivityAdjustment || a.TransactionID != nil || !a.Quantity.Equal(decimal.NewFromInt(1)) {
		t.Errorf("latest activity %+v", a)
	}
	h := holdingOf(t, r, fund)
	if h.Cost != nil || len(h.Accounts) != 2 || h.Accounts[0].Cost == nil || h.Accounts[1].Cost != nil {
		t.Errorf("the cost is known for one account only: %+v", h)
	}
	all := p.read(service.PortfolioQuery{AccountID: old})
	if all.From != "2026-01-05" || len(all.Joined) != 0 {
		t.Errorf("since the records start = %s", all.From)
	}
	want(t, "cost in one account", *holdingOf(t, all, fund).Cost, "90")

	// Days before the young account are those of the old one.
	before := p.read(service.PortfolioQuery{Span: service.Span{From: on(1, 1), To: on(3, 1)}})
	if before.From != "2026-01-05" || len(before.Points) == 0 || len(before.Joined) != 0 {
		t.Errorf("before the young account: %+v", before)
	}
	want(t, "end before the young account", before.End, "100")
}

func TestPortfolio_HouseholdListsNoActivityOfReportsOnly(t *testing.T) {
	p := newPortfolio(t)
	shown, balance := p.account("Shown", "investment"), p.account("Balance", "investment")
	p.entry(shown, p.usd, on(4, 1), "100", model.KindOpeningBalance)
	p.entry(balance, p.usd, on(4, 1), "900", model.KindOpeningBalance)
	p.entry(balance, p.usd, on(5, 1), "50", "dividends")
	p.settle()
	book := repository.Book{CurrencyOf: p.user, Balances: repository.Accounts(shown, balance), Listed: repository.Accounts(shown)}
	r, err := p.svc.Portfolio(t.Context(), book, service.PortfolioQuery{Span: year()})
	if err != nil {
		t.Fatal(err)
	}
	want(t, "total", r.End, "1050")
	if len(r.Points) == 0 || r.Points[len(r.Points)-1].Value.String() != "1050" {
		t.Fatalf("points = %+v, want the last at 1050", r.Points)
	}
	if a := r.Accounts[1]; a.Visibility != model.VisibilityReportsOnly || a.RecordsFrom == nil || !a.Selected || !a.Value.Equal(decimal.NewFromInt(950)) || !a.End.Equal(a.Value) {
		t.Errorf("the reports-only account shows %+v", a)
	}
	want(t, "gain over all shared accounts", r.Gain.Total, "50")
	if r.Activities != 0 || len(r.Activity) != 0 {
		t.Errorf("the dividend activity of a reports-only account shows: %+v", r.Activity)
	}
	if len(r.Holdings) != 1 || len(r.Holdings[0].Accounts) != 2 {
		t.Errorf("holdings = %+v, want the dollars of both accounts", r.Holdings)
	}
	one, err := p.svc.Portfolio(t.Context(), book, service.PortfolioQuery{Span: year(), AccountID: balance})
	if err != nil {
		t.Fatal(err)
	}
	want(t, "the reports-only account alone", one.End, "950")
}

func TestPortfolio_SameDayFlowsDoNotReduceInvestedCapital(t *testing.T) {
	p := newPortfolio(t)
	broker := p.account("Broker", "investment")
	p.entry(broker, p.usd, on(3, 1), "1000", model.KindOpeningBalance)
	p.entry(broker, p.usd, on(4, 1), "-1000", "transfer")
	p.entry(broker, p.usd, on(4, 1), "100", "interest")
	p.entry(broker, p.usd, on(4, 1), "1000", "transfer")
	p.settle()
	r := p.read(service.PortfolioQuery{Span: service.Span{From: on(4, 1), To: on(4, 2)}})
	want(t, "closing value", r.End, "1100")
	if r.Return == nil {
		t.Fatal("expected a return on the starting value and deposit")
	}
	want(t, "return on 2000", *r.Return, "0.05")
}

func TestPortfolio_OppositeFlowsAreNotEvidenceOfAPair(t *testing.T) {
	p := newPortfolio(t)
	a, b := p.account("A", "investment"), p.account("B", "investment")
	p.entry(b, p.usd, on(3, 1), "1000", model.KindOpeningBalance)
	p.entry(a, p.usd, on(4, 1), "500", "transfer")
	p.entry(b, p.usd, on(4, 1), "-500", "transfer")
	p.settle()
	r := p.read(service.PortfolioQuery{Span: year()})
	want(t, "incoming", r.NetDeposits.Deposits, "500")
	want(t, "outgoing", r.NetDeposits.Withdrawals, "-500")
	want(t, "net", r.NetDeposits.Total, "0")
}

func TestPortfolio_FirstQuoteCannotPriceYesterday(t *testing.T) {
	p := newPortfolio(t)
	broker, fund := p.account("Broker", "investment"), fundAsset(t, p.g, "PFIRST")
	p.entry(broker, fund, on(3, 1), "5", model.KindOpeningBalance)
	p.prices(fund, on(4, 1), "10", on(4, 2), "12")
	p.settle()
	r := p.read(service.PortfolioQuery{Span: service.Span{From: on(4, 1), To: on(4, 3)}})
	want(t, "priced before quote", r.Start, "0")
	want(t, "new coverage", r.NetDeposits.Other, "50")
	want(t, "market gain", r.Gain.Total, "10")
	if r.Return == nil {
		t.Fatal("the price on the second day has a comparable base")
	}
	want(t, "second day", *r.Return, "0.2")
	if len(r.Points) != 3 || r.Points[1].Return != nil || r.Points[0].Complete || r.Points[0].Date != "2026-03-31" || !r.Points[1].Complete ||
		len(r.Unpriced) != 1 || r.Unpriced[0].PricedFrom == nil || *r.Unpriced[0].PricedFrom != "2026-04-01" ||
		len(r.Activity) != 1 || r.Activity[0].Kind != service.ActivityPriced || r.Activity[0].Date != "2026-04-01" {
		t.Errorf("first price: points %+v, coverage %+v, activity %+v", r.Points, r.Unpriced, r.Activity)
	}
}

func TestPortfolio_FirstQuoteOnlyJoinsReturnsTheNextDay(t *testing.T) {
	p := newPortfolio(t)
	broker := p.account("Broker", "investment")
	known, late := fundAsset(t, p.g, "PCOMPARE"), fundAsset(t, p.g, "PNEWQUOTE")
	for _, asset := range []int64{known, late} {
		p.entry(broker, asset, on(3, 1), "10", model.KindOpeningBalance)
	}
	p.prices(known, on(3, 31), "100", on(4, 1), "110")
	p.prices(late, on(4, 1), "100", on(4, 2), "121")
	p.settle()
	r := p.read(service.PortfolioQuery{Span: service.Span{From: on(4, 1), To: on(4, 3)}})
	if len(r.Points) != 3 || r.Points[1].Return == nil || r.Return == nil {
		t.Fatalf("expected two days of comparable returns: %+v", r.Points)
	}
	want(t, "first close", r.Points[1].Value, "2100")
	want(t, "coverage", r.NetDeposits.Other, "1000")
	want(t, "day one on existing capital", *r.Points[1].Return, "0.1")
	// The second day earns 210 on the entire 2100 valued at the prior close.
	want(t, "two days compounded", *r.Return, "0.21")
	want(t, "gain", r.Gain.Total, "310")
}
