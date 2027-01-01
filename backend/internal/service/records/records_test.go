package records_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/household"
	"github.com/gregwym/offbook/backend/internal/service/records"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

func TestMain(m *testing.M) { os.Exit(testutil.RunWithTestDB(m)) }

type fields map[string]any

// book is one user's records and the shortcuts the tests need.
type book struct {
	*testing.T
	db   *gorm.DB
	svc  *records.Service
	user int64
}

func newBook(t *testing.T) *book {
	db := testutil.OpenTestDB(t)
	return (&book{T: t, db: db, svc: records.New(db, household.NewService(db, "").Book)}).withUser(false)
}

func (b *book) withUser(admin bool) *book {
	b.Helper()
	user := model.User{Email: fmt.Sprintf("records-%d@example.test", time.Now().UnixNano()), PasswordHash: "x", IsAdmin: admin,
		LastScope: model.ScopePersonal, DefaultScope: model.ScopePersonal, PrimaryCurrencyAssetID: testutil.LookupUSDAssetID(b, b.db)}
	b.ok(b.db.Create(&user).Error)
	return &book{T: b.T, db: b.db, svc: b.svc, user: user.ID}
}

func (b *book) ok(err error) {
	b.Helper()
	if err != nil {
		b.Fatal(err)
	}
}

func edit(table, action string, id int64, f fields) records.Edit {
	raw, err := json.Marshal(f)
	if err != nil {
		panic(err)
	}
	if f == nil {
		raw = nil
	}
	return records.Edit{Table: table, Action: action, ID: id, Fields: raw}
}

func (b *book) change(edits ...records.Edit) *records.Receipt {
	b.Helper()
	receipt, err := b.svc.Change(b.Context(), b.user, records.Request{Edits: edits})
	b.ok(err)
	return receipt
}

func (b *book) create(table string, f fields) int64 {
	b.Helper()
	return b.change(edit(table, "create", 0, f)).IDs[0]
}

func (b *book) undo(r *records.Receipt) *records.Receipt {
	b.Helper()
	out, err := b.svc.Undo(b.Context(), b.user, r.ID, false)
	b.ok(err)
	return out
}

// refused expects a message meant for the client that contains want.
func (b *book) refused(err error, want string) {
	b.Helper()
	var input *service.InputError
	if !errors.As(err, &input) || !strings.Contains(err.Error(), want) {
		b.Fatalf("got error %v, want one for the client with %q", err, want)
	}
}

func (b *book) rejects(want string, edits ...records.Edit) {
	b.Helper()
	_, err := b.svc.Change(b.Context(), b.user, records.Request{Edits: edits})
	b.refused(err, want)
}

func (b *book) row(table string, id int64) map[string]any {
	b.Helper()
	row, err := b.svc.Row(b.Context(), b.user, table, id)
	b.ok(err)
	return row
}

func (b *book) has(table string, id int64, want fields) {
	b.Helper()
	row := b.row(table, id)
	for name, value := range want {
		if got := fmt.Sprint(row[name]); got != fmt.Sprint(value) {
			b.Errorf("%s %d: %s is %s, want %v", table, id, name, got, value)
		}
	}
}

func (b *book) account(kind string, opening string) int64 {
	b.Helper()
	f := fields{"name": fmt.Sprint(kind, time.Now().UnixNano()), "institution_slug": "manual", "account_type": kind}
	if opening != "" {
		f["opening_balance"] = opening
	}
	return b.create("accounts", f)
}

func (b *book) flow(account int64, amount string, extra fields) int64 {
	b.Helper()
	f := fields{"account_id": account, "amount": amount, "transaction_date": "2026-02-03"}
	for k, v := range extra {
		f[k] = v
	}
	return b.create("transactions", f)
}

func (b *book) holds(account, asset int64, want string) {
	b.Helper()
	var p model.Position
	b.ok(b.db.Where("account_id = ? AND asset_id = ?", account, asset).Take(&p).Error)
	folded, err := repository.NewTransactionRepository(b.db).FoldQuantity(b.Context(), b.user, account, asset)
	b.ok(err)
	if w := decimal.RequireFromString(want); !p.Quantity.Equal(w) || !folded.Equal(w) {
		b.Errorf("account %d holds %s (ledger %s), want %s", account, p.Quantity, folded, want)
	}
}

func (b *book) count(table string) (n int64) {
	b.Helper()
	b.ok(b.db.Table(table).Where("user_id = ?", b.user).Count(&n).Error)
	return n
}

func (b *book) category(name string) int64 {
	b.Helper()
	unique := fmt.Sprint(name, " ", time.Now().UnixNano())
	row := model.Category{Name: unique, Slug: unique}
	b.ok(b.db.Create(&row).Error)
	return row.ID
}

func TestChange_EveryTableAndBack(t *testing.T) {
	b := newBook(t).withUser(true)
	usd := testutil.LookupUSDAssetID(t, b.db)
	account := b.account("checking", "10")
	category := b.create("categories", fields{"name": fmt.Sprint("Trips ", b.user)})

	made := b.change(
		edit("transactions", "create", 0, fields{"account_id": account, "amount": "-5.000000000000000001", "transaction_date": "2026-02-03", "category_id": category, "tags": []string{"trip"}}),
		edit("savings_goals", "create", 0, fields{"name": "Bike", "target_amount": "100", "account_id": account, "contribute": "12.5"}),
		edit("budgets", "create", 0, fields{"category_id": category, "amount": "25"}),
		edit("categorization_rules", "create", 0, fields{"pattern": "train", "category_id": category, "account_id": account, "add_tags": []string{"rail"}}),
	)
	entry, goal, budget, rule := made.IDs[0], made.IDs[1], made.IDs[2], made.IDs[3]
	before := map[string]map[string]any{"transactions": b.row("transactions", entry), "savings_goals": b.row("savings_goals", goal), "budgets": b.row("budgets", budget), "categorization_rules": b.row("categorization_rules", rule), "accounts": b.row("accounts", account)}
	b.has("transactions", entry, fields{"amount": "-5.000000000000000001", "category_id": category, "source": "manual"})
	b.has("savings_goals", goal, fields{"current_amount": "12.5"})
	b.holds(account, usd, "4.999999999999999999")

	edited := b.change(
		edit("accounts", "update", account, fields{"name": "Pocket", "last_four": "4321"}),
		edit("transactions", "update", entry, fields{"amount": "-2", "notes": "ferry", "posted_date": "2026-02-05", "hidden": true, "tags": []string{}, "category_id": nil}),
		edit("savings_goals", "update", goal, fields{"account_id": nil, "contribute": "-2.5"}),
		edit("budgets", "update", budget, fields{"amount": "33"}),
		edit("categorization_rules", "update", rule, fields{"is_active": false, "account_id": nil, "amount_min": "3"}),
	)
	b.has("accounts", account, fields{"name": "Pocket", "last_four": "4321"})
	b.has("transactions", entry, fields{"amount": "-2", "notes": "ferry", "category_id": nil})
	b.has("savings_goals", goal, fields{"account_id": nil, "current_amount": "10"})
	b.has("categorization_rules", rule, fields{"is_active": false, "account_id": nil, "amount_min": "3"})
	b.holds(account, usd, "8")

	undone := b.undo(edited)
	for table, want := range before {
		row := b.row(table, int64From(want["id"]))
		delete(row, "updated_at")
		delete(want, "updated_at")
		if fmt.Sprint(row) != fmt.Sprint(want) {
			t.Errorf("%s after undo:\n got %v\nwant %v", table, row, want)
		}
	}
	b.holds(account, usd, "4.999999999999999999")

	b.undo(undone) // redo
	b.has("transactions", entry, fields{"amount": "-2", "notes": "ferry"})
	b.holds(account, usd, "8")

	removed := b.change(edit("transactions", "delete", entry, nil), edit("savings_goals", "delete", goal, nil), edit("budgets", "delete", budget, nil), edit("categorization_rules", "delete", rule, nil))
	b.holds(account, usd, "10")
	b.undo(removed)
	b.has("transactions", entry, fields{"deleted_at": nil, "amount": "-2"})
	b.holds(account, usd, "8")
}

func int64From(v any) int64 {
	var id int64
	_, _ = fmt.Sscan(fmt.Sprint(v), &id)
	return id
}

func TestChange_AllOrNothing(t *testing.T) {
	b := newBook(t)
	account := b.account("checking", "")
	receipts := b.count("change_receipts")
	b.rejects("edit 2 (create transactions): account_id is required",
		edit("accounts", "update", account, fields{"name": "Half done"}),
		edit("transactions", "create", 0, fields{"amount": "1", "transaction_date": "2026-01-01"}))
	if b.row("accounts", account)["name"] == "Half done" || b.count("change_receipts") != receipts {
		t.Fatal("a failed request left something behind")
	}
}

func TestChange_Preview(t *testing.T) {
	b := newBook(t)
	account := b.account("checking", "5")
	receipts := b.count("change_receipts")
	request := records.Request{Preview: true, OperationID: "look first", Edits: []records.Edit{
		edit("accounts", "update", account, fields{"name": "Preview"}),
		edit("transactions", "create", 0, fields{"account_id": account, "amount": "-1", "transaction_date": "2026-01-01"}),
	}}
	seen, err := b.svc.Change(b.Context(), b.user, request)
	b.ok(err)
	if !seen.Preview || seen.ID != 0 || len(seen.Changes) < 3 || seen.Changes[0].After["name"] != "Preview" || len(seen.Changes[0].After) != 1 {
		t.Fatalf("preview %+v", seen)
	}
	if b.row("accounts", account)["name"] == "Preview" || b.count("change_receipts") != receipts {
		t.Fatal("a preview was kept")
	}
	request.Preview = false
	done, err := b.svc.Change(b.Context(), b.user, request)
	b.ok(err)
	if len(done.Changes) != len(seen.Changes) || done.ID == 0 {
		t.Fatalf("applied %d changes, previewed %d", len(done.Changes), len(seen.Changes))
	}
}

func TestChange_RetryReturnsFirstReceipt(t *testing.T) {
	b := newBook(t)
	account := b.account("checking", "")
	request := records.Request{OperationID: "coffee", Edits: []records.Edit{
		edit("transactions", "create", 0, fields{"account_id": account, "amount": "-4", "transaction_date": "2026-01-01"})}}
	first, err := b.svc.Change(b.Context(), b.user, request)
	b.ok(err)
	again, err := b.svc.Change(b.Context(), b.user, request)
	b.ok(err)
	if again.ID != first.ID || len(again.Changes) != len(first.Changes) || b.count("transactions") != 1 {
		t.Fatalf("a retry was applied again: %+v", again)
	}
	found, err := b.svc.Receipt(b.Context(), b.user, 0, "coffee")
	b.ok(err)
	if found.ID != first.ID {
		t.Fatal("the operation ID does not find its receipt")
	}
	request.Edits[0] = edit("transactions", "create", 0, fields{"account_id": account, "amount": "-5", "transaction_date": "2026-01-01"})
	_, err = b.svc.Change(b.Context(), b.user, request)
	b.refused(err, "already used")

	undone := b.undo(first)
	if b.undo(first).ID != undone.ID {
		t.Fatal("undoing twice made another change")
	}
	list, total, err := b.svc.Receipts(b.Context(), b.user, 10, 0)
	b.ok(err)
	if total != 3 || *list[0].UndoOf != first.ID || *list[1].UndoneBy != undone.ID {
		t.Fatalf("receipts %+v", list)
	}
}

func TestChange_RejectsWhatItCannotDo(t *testing.T) {
	b := newBook(t)
	account := b.account("checking", "")
	for _, tc := range []struct {
		want string
		edit records.Edit
	}{
		{"unknown table", edit("users", "delete", 1, nil)},
		{"unknown table", edit("source_records", "update", 1, fields{"outcome": "x"})},
		{"trades supports: create, delete", edit("trades", "update", 1, nil)},
		{"accounts supports: create, update, delete", edit("accounts", "merge", account, nil)},
		{"give id", edit("accounts", "update", 0, fields{"name": "x"})},
		{"give id", edit("accounts", "create", account, fields{"name": "x"})},
		{"unknown field user_id", edit("accounts", "update", account, fields{"user_id": 1})},
		{"unknown field account_number", edit("accounts", "update", account, fields{"account_number": "1"})},
		{"opening_balance cannot be used with update", edit("accounts", "update", account, fields{"opening_balance": "1"})},
		{"name cannot be null", edit("accounts", "update", account, fields{"name": nil})},
		{"amount must be a decimal string", edit("transactions", "create", 0, fields{"account_id": account, "amount": 1.5, "transaction_date": "2026-01-01"})},
		{"amount must be a decimal string", edit("transactions", "create", 0, fields{"account_id": account, "amount": "0.0000000000000000001", "transaction_date": "2026-01-01"})},
		{"transaction_date must be a date", edit("transactions", "create", 0, fields{"account_id": account, "amount": "1", "transaction_date": "2026-02-30"})},
		{"splits must be a list", edit("transactions", "create", 0, fields{"account_id": account, "amount": "1", "transaction_date": "2026-02-03", "splits": []fields{{"share": "1"}}})},
	} {
		b.rejects(tc.want, tc.edit)
	}
	b.rejects("at least one edit")
}

func TestChange_OtherPeoplesRecords(t *testing.T) {
	b := newBook(t)
	account := b.account("checking", "3")
	entry := b.flow(account, "-1", nil)
	goal := b.create("savings_goals", fields{"name": "Mine", "target_amount": "5"})
	receipt := b.change(edit("accounts", "update", account, fields{"name": "Private"}))

	other := b.withUser(false)
	for _, e := range []records.Edit{
		edit("accounts", "update", account, fields{"name": "Taken"}),
		edit("accounts", "delete", account, nil),
		edit("transactions", "update", entry, fields{"amount": "1"}),
		edit("transactions", "delete", entry, nil),
		edit("transactions", "create", 0, fields{"account_id": account, "amount": "1", "transaction_date": "2026-01-01"}),
		edit("savings_goals", "delete", goal, nil),
		edit("savings_goals", "create", 0, fields{"name": "Linked", "target_amount": "5", "account_id": account}),
		edit("balance_reports", "create", 0, fields{"account_id": account, "balance": "1"}),
	} {
		other.rejects("", e)
	}
	other.rejects("administrator", edit("categories", "create", 0, fields{"name": "Mine now"}))
	_, err := other.svc.Row(t.Context(), other.user, "accounts", account)
	other.refused(err, "no record")
	_, err = other.svc.Receipt(t.Context(), other.user, receipt.ID, "")
	other.refused(err, "receipt not found")
	_, err = other.svc.Undo(t.Context(), other.user, receipt.ID, false)
	other.refused(err, "receipt not found")
}

func TestChange_Splits(t *testing.T) {
	b := newBook(t)
	food, home := b.category("Food"), b.category("Home")
	entry := b.flow(b.account("checking", ""), "-10", fields{"splits": []fields{
		{"category_id": food, "amount": "-4"}, {"category_id": home, "amount": "-6", "note": "lamp"}}})
	split := func(want string) {
		t.Helper()
		if got := fmt.Sprintf("%s", b.row("transactions", entry)["splits"]); !strings.Contains(got, want) {
			t.Errorf("splits %s, want %s", got, want)
		}
	}
	split(`"-6"`)
	b.rejects("", edit("transactions", "update", entry, fields{"splits": []fields{{"amount": "-4"}}}))
	edited := b.change(edit("transactions", "update", entry, fields{"amount": "-12", "splits": []fields{{"category_id": food, "amount": "-5"}, {"category_id": home, "amount": "-7"}}}))
	split(`"-7"`)
	b.undo(edited)
	split(`"-6"`)
	b.has("transactions", entry, fields{"amount": "-10"})
	cleared := b.change(edit("transactions", "update", entry, fields{"splits": []fields{}}))
	if b.row("transactions", entry)["splits"] != nil {
		t.Error("splits were not cleared")
	}
	b.undo(cleared)
	split("lamp")

	// The owner clears them again and splits it anew in the web app. The old
	// lines next to the new ones would count the amount twice.
	cleared = b.change(edit("transactions", "update", entry, fields{"splits": []fields{}}))
	b.ok(repository.NewTransactionRepository(b.db).ReplaceSplits(t.Context(), b.user, entry, []model.TransactionSplit{
		{TransactionID: entry, UserID: b.user, CategoryID: &food, Amount: decimal.NewFromInt(-3)},
		{TransactionID: entry, UserID: b.user, CategoryID: &home, Amount: decimal.NewFromInt(-7)},
	}))
	_, err := b.svc.Undo(t.Context(), b.user, cleared.ID, false)
	b.refused(err, "was split again after this receipt")
	split(`"-7"`)
	if got := fmt.Sprint(b.row("transactions", entry)["splits"]); strings.Contains(got, "lamp") {
		t.Errorf("the old lines came back: %s", got)
	}
}

func TestChange_Trades(t *testing.T) {
	b := newBook(t)
	usd := testutil.LookupUSDAssetID(t, b.db)
	stock := model.Asset{Symbol: fmt.Sprint("RT", b.user), Kind: model.AssetKindEquity}
	b.ok(b.db.Create(&stock).Error)
	account := b.account("investment", "1000")
	bought := b.change(edit("trades", "create", 0, fields{"account_id": account, "side": "buy", "asset_id": stock.ID, "quantity": "2.5", "price": "100", "trade_date": "2026-03-01"}))
	b.holds(account, stock.ID, "2.5")
	b.holds(account, usd, "750")

	// Deleting one side takes the other with it, as a trade or as an entry.
	for _, kind := range []string{"trades", "transactions"} {
		sold := b.change(edit(kind, "delete", bought.IDs[0], nil))
		b.holds(account, stock.ID, "0")
		b.holds(account, usd, "1000")
		b.undo(sold)
		b.holds(account, stock.ID, "2.5")
		b.holds(account, usd, "750")
	}

	b.undo(bought)
	b.holds(account, stock.ID, "0")
	b.holds(account, usd, "1000")
}

// Many edits are one change of the ledger. A split is judged once, after the
// last one, and goes back with them.
func TestChange_SettlesASplitOnceAfterAllEdits(t *testing.T) {
	b := newBook(t)
	stock := model.Asset{Symbol: fmt.Sprint("RS", b.user), Kind: model.AssetKindEquity}
	b.ok(b.db.Create(&stock).Error)
	account := b.account("investment", "1000")
	day := func(d int) time.Time { return time.Date(2026, 4, d, 0, 0, 0, 0, time.UTC) }
	b.ok(b.db.Create(&model.Transaction{UserID: b.user, AccountID: account, AssetID: stock.ID, Amount: decimal.NewFromInt(21),
		TransactionDate: day(10), Kind: model.KindOpeningBalance, Source: "system"}).Error)
	b.ok(b.db.Create(&model.Position{UserID: b.user, AccountID: account, AssetID: stock.ID, Quantity: decimal.NewFromInt(21)}).Error)
	for d, units := range map[int]int64{10: 21, 28: 158} {
		b.ok(b.db.Create(&model.AccountBalanceObservation{UserID: b.user, AccountID: account, AssetID: stock.ID,
			ObservedQuantity: decimal.NewFromInt(units), AsOf: day(d).Add(15 * time.Hour), Source: "plaid"}).Error)
	}
	b.ok(b.db.Exec("INSERT INTO stock_splits (asset_id, effective_on, units_after, units_before) VALUES (?, ?, 8, 1)", stock.ID, day(21)).Error)
	t.Cleanup(func() { b.db.Exec("DELETE FROM stock_splits WHERE asset_id = ?", stock.ID) })

	var reads atomic.Int64
	name := fmt.Sprint("count-splits-", b.user)
	b.ok(b.db.Callback().Row().After("gorm:row").Register(name, func(tx *gorm.DB) {
		if strings.Contains(tx.Statement.SQL.String(), "JOIN stock_splits market") {
			reads.Add(1)
		}
	}))
	t.Cleanup(func() { _ = b.db.Callback().Row().Remove(name) })
	trade := func(side, quantity, date string) records.Edit {
		return edit("trades", "create", 0, fields{"account_id": account, "side": side, "asset_id": stock.ID, "quantity": quantity, "price": "10", "trade_date": date})
	}
	sale := trade("sell", "10", "2026-04-24")

	// After the sale alone the report fits. With the purchase it does not.
	both := b.change(sale, trade("buy", "1", "2026-04-15"))
	b.holds(account, stock.ID, "12")
	if n := reads.Load(); n != 1 {
		t.Errorf("two edits looked for splits %d times, want 1", n)
	}
	b.undo(both)
	b.holds(account, stock.ID, "21")

	sold := b.change(sale)
	b.holds(account, stock.ID, "158")
	b.undo(sold)
	b.holds(account, stock.ID, "21")
	b.change(trade("sell", "4", "2026-04-24"), trade("sell", "6", "2026-04-25"))
	b.holds(account, stock.ID, "158")
}

// Undoing an earlier trade leaves the cost of the later ones.
func TestUndo_AnEarlierTradeKeepsTheCostOfLaterOnes(t *testing.T) {
	b := newBook(t)
	stock := model.Asset{Symbol: fmt.Sprint("RC", b.user), Kind: model.AssetKindEquity}
	b.ok(b.db.Create(&stock).Error)
	account := b.account("investment", "1000")
	buy := func(quantity, price, day string) *records.Receipt {
		return b.change(edit("trades", "create", 0, fields{"account_id": account, "side": "buy", "asset_id": stock.ID, "quantity": quantity, "price": price, "trade_date": day}))
	}
	costs := func(want string) {
		t.Helper()
		var cost decimal.Decimal
		b.ok(b.db.Raw("SELECT cost_basis FROM positions WHERE account_id = ? AND asset_id = ?", account, stock.ID).Row().Scan(&cost))
		if !cost.Equal(decimal.RequireFromString(want)) {
			t.Errorf("cost basis %s, want %s", cost, want)
		}
	}
	first := buy("4", "10", "2026-03-01")
	second := buy("2", "10", "2026-03-02")
	costs("60")
	b.undo(first)
	b.holds(account, stock.ID, "2")
	costs("20")

	third := buy("1", "50", "2026-03-03")
	costs("70")
	b.undo(third)
	costs("20")
	b.undo(second)
	b.holds(account, stock.ID, "0")

	// Later trades can bring the cost back to what the first one made it.
	first = buy("2", "20", "2026-03-04")
	buy("8", "5", "2026-03-05")
	b.change(edit("trades", "create", 0, fields{"account_id": account, "side": "sell", "asset_id": stock.ID, "quantity": "5", "price": "5", "trade_date": "2026-03-06"}))
	costs("40")
	b.undo(first)
	b.holds(account, stock.ID, "3")
	costs("15")
}

// Trades cannot tell what units from the bank cost, so undo puts the bank's cost
// back, unless other units came since.
func TestUndo_ATradePutsTheBanksCostBack(t *testing.T) {
	b := newBook(t)
	stock := model.Asset{Symbol: fmt.Sprint("RB", b.user), Kind: model.AssetKindEquity}
	b.ok(b.db.Create(&stock).Error)
	account := b.account("investment", "1000")
	arrive := func(quantity string) {
		b.ok(b.db.Create(&model.Transaction{UserID: b.user, AccountID: account, AssetID: stock.ID, Amount: decimal.RequireFromString(quantity),
			TransactionDate: time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC), Kind: model.KindFlow, Source: "manual"}).Error)
	}
	cost := func() string {
		var cost decimal.NullDecimal
		b.ok(b.db.Raw("SELECT cost_basis FROM positions WHERE account_id = ? AND asset_id = ?", account, stock.ID).Row().Scan(&cost))
		if !cost.Valid {
			return "unknown"
		}
		return cost.Decimal.String()
	}
	buy := func() *records.Receipt {
		return b.change(edit("trades", "create", 0, fields{"account_id": account, "side": "buy", "asset_id": stock.ID, "quantity": "5", "price": "10", "trade_date": "2026-03-01"}))
	}
	expect := func(when, want string) {
		t.Helper()
		if got := cost(); got != want {
			t.Errorf("%s: cost %s, want %s", when, got, want)
		}
	}
	arrive("10")
	bank := decimal.NewFromInt(100)
	b.ok(b.db.Create(&model.Position{UserID: b.user, AccountID: account, AssetID: stock.ID, Quantity: decimal.NewFromInt(10), CostBasis: &bank}).Error)

	bought := buy()
	expect("after a purchase", "unknown")
	b.undo(bought)
	b.holds(account, stock.ID, "10")
	expect("after its undo", "100")

	bought = buy()
	arrive("1")
	b.undo(bought)
	b.holds(account, stock.ID, "11")
	expect("after more units came", "unknown")
}

func TestChange_SharedPlans(t *testing.T) {
	b := newBook(t)
	partner, viewer, stranger := b.withUser(false), b.withUser(false), b.withUser(false)
	b.rejects("you are not in a household", edit("savings_goals", "create", 0, fields{"name": "Trip", "target_amount": "100", "shared": true}))
	home, other := model.Household{Name: "Home"}, model.Household{Name: "Other"}
	b.ok(b.db.Create(&home).Error)
	b.ok(b.db.Create(&other).Error)
	for _, m := range []model.HouseholdMember{
		{HouseholdID: home.ID, UserID: b.user, Role: model.RoleOwner}, {HouseholdID: home.ID, UserID: partner.user, Role: model.RoleContributor},
		{HouseholdID: home.ID, UserID: viewer.user, Role: model.RoleViewOnly}, {HouseholdID: other.ID, UserID: stranger.user, Role: model.RoleOwner},
	} {
		m.JoinedAt = time.Now()
		b.ok(b.db.Create(&m).Error)
	}
	var category int64
	b.ok(b.db.Raw("SELECT id FROM categories WHERE slug = 'groceries'").Scan(&category).Error)

	created := b.change(
		edit("budgets", "create", 0, fields{"category_id": category, "amount": "400", "shared": true}),
		edit("savings_goals", "create", 0, fields{"name": "Trip", "target_amount": "100", "shared": true, "contribute": "10"}),
	)
	budget, goal := created.IDs[0], created.IDs[1]
	b.has("budgets", budget, fields{"household_id": json.Number(fmt.Sprint(home.ID)), "user_id": nil, "amount": "400"})

	// Any member who may edit can, and the receipt shows it.
	changed := partner.change(
		edit("budgets", "update", budget, fields{"amount": "450"}),
		edit("savings_goals", "update", goal, fields{"contribute": "5"}),
	)
	if changed.OtherMembers != 0 {
		t.Fatalf("%d changes are hidden from the member", changed.OtherMembers)
	}
	b.has("budgets", budget, fields{"amount": "450"})
	b.has("savings_goals", goal, fields{"current_amount": "15"})

	remove := edit("budgets", "delete", budget, nil)
	viewer.has("budgets", budget, fields{"amount": "450"})
	viewer.rejects("not change it", remove)
	stranger.rejects("no record with that ID", remove)
	if _, err := stranger.svc.Row(t.Context(), stranger.user, "budgets", budget); !errors.Is(err, records.ErrRecordNotFound) {
		t.Fatalf("another household reads the budget: %v", err)
	}

	b.ok(b.db.Model(&model.HouseholdMember{}).Where("user_id = ?", partner.user).Update("role", model.RoleViewOnly).Error)
	_, err := partner.svc.Undo(t.Context(), partner.user, changed.ID, false)
	partner.refused(err, "not change it")
	b.ok(b.db.Model(&model.HouseholdMember{}).Where("user_id = ?", partner.user).Update("role", model.RoleContributor).Error)
	partner.undo(changed)
	b.has("budgets", budget, fields{"amount": "400"})
	b.has("savings_goals", goal, fields{"current_amount": "10"})

	// Managing the category list does not stand in for the household role.
	b.ok(b.db.Exec("UPDATE users SET is_admin = TRUE WHERE id = ?", partner.user).Error)
	role := func(set map[string]any) {
		b.ok(b.db.Model(&model.HouseholdMember{}).Where("user_id = ?", partner.user).Updates(set).Error)
	}
	for table, e := range map[string]records.Edit{
		"budgets":       edit("budgets", "update", budget, fields{"amount": "500"}),
		"savings_goals": edit("savings_goals", "update", goal, fields{"contribute": "7"}),
	} {
		mixed := partner.change(edit("categories", "create", 0, fields{"name": "Mixed " + table}), e)
		role(map[string]any{"role": model.RoleViewOnly})
		_, err := partner.svc.Undo(t.Context(), partner.user, mixed.ID, false)
		partner.refused(err, "not change it")
		role(map[string]any{"role": model.RoleContributor, "household_id": other.ID})
		_, err = partner.svc.Undo(t.Context(), partner.user, mixed.ID, false)
		partner.refused(err, "no record with that ID")
		role(map[string]any{"household_id": home.ID})
		partner.undo(mixed)
	}
	b.has("budgets", budget, fields{"amount": "400"})
	b.has("savings_goals", goal, fields{"current_amount": "10"})

	// A merge moves the shared budget, and a member who may edit it can undo that.
	from, to := partner.category("From shared"), partner.category("To shared")
	moved := b.create("budgets", fields{"category_id": from, "amount": "50", "shared": true})
	merged := partner.change(edit("categories", "delete", from, fields{"replace_with": to}))
	b.has("budgets", moved, fields{"category_id": to})
	partner.undo(merged)
	b.has("budgets", moved, fields{"category_id": from})

	b.undo(b.change(remove, edit("savings_goals", "delete", goal, nil)))
	b.has("budgets", budget, fields{"deleted_at": nil})
	b.undo(created)
}

func TestUndo_StopsAtLaterEdits(t *testing.T) {
	b := newBook(t)
	account := b.account("checking", "")
	entry := b.flow(account, "-3", nil)
	renamed := b.change(edit("transactions", "update", entry, fields{"notes": "first", "amount": "-4"}))
	b.change(edit("transactions", "update", entry, fields{"notes": "second"}))
	_, err := b.svc.Undo(t.Context(), b.user, renamed.ID, false)
	b.refused(err, "changed again after this receipt (notes)")
	b.has("transactions", entry, fields{"notes": "second", "amount": "-4"})

	// A later change to something else does not matter.
	amount := b.change(edit("transactions", "update", entry, fields{"amount": "-5"}))
	b.change(edit("transactions", "update", entry, fields{"notes": "third"}))
	b.undo(amount)
	b.has("transactions", entry, fields{"notes": "third", "amount": "-4"})
}

func TestUndo_KeepsAddedRecordsEditedSince(t *testing.T) {
	b := newBook(t)
	account := b.change(edit("accounts", "create", 0, fields{"name": "New", "account_type": "checking", "institution_slug": "other"}))
	entry := b.change(edit("transactions", "create", 0, fields{"account_id": account.IDs[0], "amount": "-3", "transaction_date": "2026-03-01"}))
	b.ok(b.db.Exec("UPDATE transactions SET amount = -7, updated_at = now() WHERE id = ?", entry.IDs[0]).Error)
	_, err := b.svc.Undo(t.Context(), b.user, entry.ID, false)
	b.refused(err, "changed again after this receipt (amount)")
	_, err = b.svc.Undo(t.Context(), b.user, account.ID, false)
	b.refused(err, "has entries added since")
	b.has("transactions", entry.IDs[0], fields{"amount": "-7", "deleted_at": nil})

	b.ok(b.db.Exec("UPDATE transactions SET amount = -3, updated_at = now() WHERE id = ?", entry.IDs[0]).Error)
	b.undo(entry)
	b.undo(account)
}

func TestUndo_Preview(t *testing.T) {
	b := newBook(t)
	entry := b.flow(b.account("checking", ""), "-3", nil)
	receipt := b.change(edit("transactions", "update", entry, fields{"amount": "-4"}))
	seen, err := b.svc.Undo(t.Context(), b.user, receipt.ID, true)
	b.ok(err)
	if !seen.Preview || seen.Changes[0].After["amount"] != "-3" {
		t.Fatalf("preview %+v", seen)
	}
	b.has("transactions", entry, fields{"amount": "-4"})
}

// A change to many entries leaves alone what changed since, instead of
// stopping. The categories it made go when nothing uses them.
func TestUndo_ManyEntriesKeepsWhatChangedSince(t *testing.T) {
	b := newBook(t).withUser(true)
	account := b.account("checking", "")
	first, second, noted := b.flow(account, "-1", nil), b.flow(account, "-2", nil), b.flow(account, "-3", nil)
	receipt := model.ChangeReceipt{UserID: b.user, Origin: model.OriginOrganize}
	var used, unused int64
	b.ok(b.db.Transaction(func(tx *gorm.DB) error {
		b.ok(repository.OpenReceipt(b.Context(), tx, &receipt))
		categories := service.NewCategoryService(tx)
		for _, id := range []*int64{&used, &unused} {
			made, err := categories.Create(b.Context(), b.user, service.CreateCategoryInput{Name: fmt.Sprint("Made ", time.Now().UnixNano())})
			b.ok(err)
			*id = made.ID
		}
		b.ok(tx.Exec("UPDATE transactions SET category_id = ?, categorization_method = 'model' WHERE id IN ?", used, []int64{first, second, noted}).Error)
		changed, err := repository.CloseReceipt(b.Context(), tx, &receipt)
		if changed != 3 {
			b.Errorf("%d entries changed, want 3", changed)
		}
		return err
	}))
	b.change(edit("transactions", "update", second, fields{"category_id": used}))
	b.change(edit("transactions", "update", noted, fields{"notes": "mine"}))

	undone := b.undo(&records.Receipt{ID: receipt.ID})
	want := []records.Record{{Table: "categories", ID: used}, {Table: "transactions", ID: second}}
	if !slices.Equal(undone.Kept, want) || undone.Origin != model.OriginOrganize {
		t.Errorf("kept %+v by %s, want %+v", undone.Kept, undone.Origin, want)
	}
	b.has("transactions", first, fields{"category_id": nil})
	b.has("transactions", second, fields{"category_id": used})
	b.has("transactions", noted, fields{"category_id": nil, "notes": "mine"})
	if again := b.undo(&records.Receipt{ID: receipt.ID}); again.ID != undone.ID || !slices.Equal(again.Kept, want) {
		t.Errorf("undoing again: %+v", again)
	}
	// Undoing the undo files them again.
	b.undo(undone)
	b.has("transactions", first, fields{"category_id": used})
}

// Confirming a category by hand and choosing another later are both about the
// category, so undoing the first leaves the second alone.
func TestUndo_KeepsALaterCategoryOfAConfirmedEntry(t *testing.T) {
	b := newBook(t).withUser(true)
	first, later := b.create("categories", fields{"name": fmt.Sprint("First ", time.Now().UnixNano())}), b.create("categories", fields{"name": fmt.Sprint("Later ", time.Now().UnixNano())})
	entry := b.flow(b.account("checking", ""), "-1", nil)
	b.ok(b.db.Exec("UPDATE transactions SET category_id = ?, categorization_method = 'model' WHERE id = ?", first, entry).Error)
	entries := service.NewTransactionService(repository.NewTransactionRepository(b.db), repository.NewAccountRepository(b.db), repository.NewCategoryRepository(b.db))
	confirmed, err := entries.BulkEdit(b.Context(), b.user, []int64{entry}, service.BulkEditInput{CategoryID: &first})
	b.ok(err)
	b.change(edit("transactions", "update", entry, fields{"category_id": later}))
	if out := b.undo(&records.Receipt{ID: confirmed.ReceiptID}); len(out.Kept) != 1 {
		t.Errorf("kept %+v", out.Kept)
	}
	b.has("transactions", entry, fields{"category_id": later, "categorization_method": "manual"})
}

// An edit being saved while undo runs is a later edit like any other.
func TestUndo_WaitsForAnEditBeingSaved(t *testing.T) {
	b := newBook(t)
	entry := b.flow(b.account("checking", ""), "-1", fields{"notes": "old"})
	receipt := b.change(edit("transactions", "update", entry, fields{"notes": "changed"}))

	saving := b.db.Begin()
	defer saving.Rollback()
	b.ok(saving.Exec("UPDATE transactions SET notes = 'mine' WHERE id = ?", entry).Error)
	done := make(chan error, 1)
	go func() {
		_, err := b.svc.Undo(b.Context(), b.user, receipt.ID, false)
		done <- err
	}()
	for waiting := false; !waiting; time.Sleep(5 * time.Millisecond) {
		select {
		case err := <-done:
			b.Fatalf("undo did not wait: %v", err)
		default:
		}
		b.ok(b.db.Raw(`SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock')`).Scan(&waiting).Error)
	}
	b.ok(saving.Commit().Error)
	b.refused(<-done, "changed again")
	b.has("transactions", entry, fields{"notes": "mine"})
}

// Undo after a category went away puts entries where the category's went.
// Undone in turn, the category is back and so are its entries.
func TestUndo_FollowsAReplacedCategory(t *testing.T) {
	b := newBook(t).withUser(true)
	category := func(name string) int64 {
		return b.create("categories", fields{"name": fmt.Sprint(name, time.Now().UnixNano())})
	}
	old, next, last := category("Old"), category("Next"), category("Last")
	entry := b.flow(b.account("checking", ""), "-1", fields{"category_id": old})
	moved := b.change(edit("transactions", "update", entry, fields{"category_id": last}))
	merged := b.change(edit("categories", "delete", old, fields{"replace_with": next}))
	b.undo(moved)
	b.has("transactions", entry, fields{"category_id": next})

	again := b.change(edit("transactions", "update", entry, fields{"category_id": last}))
	gone := b.change(edit("categories", "delete", next, nil))
	b.undo(gone)
	b.undo(again)
	b.has("transactions", entry, fields{"category_id": next})
	b.undo(merged)
	b.has("categories", old, fields{"name": b.row("categories", old)["name"]})
}

func TestUndo_LegacyReceipt(t *testing.T) {
	b := newBook(t)
	var id int64
	b.ok(b.db.Raw(`INSERT INTO change_receipts (user_id, origin, operation_hash, request_digest, legacy_changes)
		VALUES (?, 'assistant', sha256('old'), sha256('old'), '[{"action":"offset","transaction_id":7}]') RETURNING id`, b.user).Scan(&id).Error)
	receipt, err := b.svc.Receipt(t.Context(), b.user, id, "")
	b.ok(err)
	if !strings.Contains(string(receipt.LegacyChanges), "offset") {
		t.Fatalf("an old receipt lost its contents: %+v", receipt)
	}
	_, err = b.svc.Undo(t.Context(), b.user, id, false)
	b.refused(err, "older version")
}

func TestCategories_DeleteMovesEverythingAndBack(t *testing.T) {
	b := newBook(t).withUser(true)
	from, to := b.category("From"), b.category("To")
	entry := b.flow(b.account("checking", ""), "-3", fields{"category_id": from})
	rule := b.create("categorization_rules", fields{"pattern": "x", "category_id": from})
	member := b.withUser(false)
	theirs := member.flow(member.account("checking", ""), "-8", fields{"category_id": from, "notes": "private note"})

	removed := b.change(edit("categories", "delete", from, fields{"replace_with": to}))
	b.has("transactions", entry, fields{"category_id": to})
	b.has("categorization_rules", rule, fields{"category_id": to})
	member.has("transactions", theirs, fields{"category_id": to})
	if removed.OtherMembers != 1 || slices.ContainsFunc(removed.Changes, func(c records.Change) bool { return c.Table == "transactions" && c.ID == theirs }) {
		t.Fatalf("another member's entry should only be counted: %+v", removed)
	}

	b.undo(removed)
	b.has("categories", from, fields{"deleted_at": nil})
	b.has("transactions", entry, fields{"category_id": from})
	b.has("categorization_rules", rule, fields{"category_id": from})
	member.has("transactions", theirs, fields{"category_id": from})

	// A category in use cannot be undone away.
	made := b.change(edit("categories", "create", 0, fields{"name": fmt.Sprint("Used ", b.user)}))
	b.change(edit("transactions", "update", entry, fields{"category_id": made.IDs[0]}))
	_, err := b.svc.Undo(t.Context(), b.user, made.ID, false)
	b.refused(err, "is in use")
}

func TestBalanceReportsAndAdjustments(t *testing.T) {
	b := newBook(t)
	usd := testutil.LookupUSDAssetID(t, b.db)
	account := b.account("checking", "100")
	report := b.create("balance_reports", fields{"account_id": account, "balance": "90"})
	b.has("balance_reports", report, fields{"observed_quantity": "90"})
	b.holds(account, usd, "100") // a report is evidence and does not move money

	fixed := b.change(edit("transactions", "create", 0, fields{"account_id": account, "amount": "-10", "kind": "adjustment",
		"observation_id": report, "transaction_date": time.Now().UTC().Format(time.DateOnly)}))
	b.has("transactions", fixed.IDs[0], fields{"kind": "adjustment", "caused_by_observation_id": report})
	b.holds(account, usd, "90")
	b.undo(fixed)
	b.holds(account, usd, "100")

	edited := b.change(edit("balance_reports", "update", report, fields{"balance": "95"}))
	b.has("balance_reports", report, fields{"observed_quantity": "95"})
	b.undo(edited)
	gone := b.change(edit("balance_reports", "delete", report, nil))
	_, err := b.svc.Row(t.Context(), b.user, "balance_reports", report)
	b.refused(err, "no record")
	b.undo(gone)
	b.has("balance_reports", report, fields{"observed_quantity": "90"})
	b.has("transactions", fixed.IDs[0], fields{"caused_by_observation_id": report})
}

func TestOpeningEntries(t *testing.T) {
	b := newBook(t)
	usd := testutil.LookupUSDAssetID(t, b.db)
	account := b.account("checking", "26")
	var opening model.Transaction
	b.ok(b.db.Where("account_id = ? AND kind = ?", account, model.KindOpeningBalance).Take(&opening).Error)
	edited := b.change(edit("transactions", "update", opening.ID, fields{"amount": "2.000000000000000001", "transaction_date": "2026-01-01"}))
	b.holds(account, usd, "2.000000000000000001")
	// Sync leaves an opening the owner set alone.
	if b.row("transactions", opening.ID)["acknowledged_at"] == nil {
		t.Error("an opening set by hand is not marked")
	}
	b.undo(edited)
	b.holds(account, usd, "26")
}

func TestTablesAreDocumented(t *testing.T) {
	for _, table := range records.Tables() {
		if table.About == "" || len(table.Actions) == 0 || len(table.Fields) == 0 {
			t.Errorf("%s is not described", table.Name)
		}
		for _, field := range table.Fields {
			for _, use := range field.Use {
				if !slices.Contains(table.Actions, use) {
					t.Errorf("%s.%s is used by %s, which the table does not support", table.Name, field.Name, use)
				}
			}
		}
	}
}

// A statement decides the adjustments, also when the assistant changes what
// they follow from and takes it back.
func TestStatementsSettleChanges(t *testing.T) {
	b := newBook(t)
	usd := testutil.LookupUSDAssetID(t, b.db)
	account := b.account("checking", "")
	statement := func(day, balance string) int64 {
		at, err := time.Parse(time.DateOnly, day)
		b.ok(err)
		o := model.AccountBalanceObservation{UserID: b.user, AccountID: account, AssetID: usd, AsOf: at, ObservedQuantity: decimal.RequireFromString(balance), Source: "statement", ReportKind: "closing"}
		b.ok(b.db.Create(&o).Error)
		return o.ID
	}
	statement("2026-01-31", "100")
	march := statement("2026-03-31", "80")
	b.ok(service.SettleStatements(t.Context(), b.db))
	ledger := func(want string) {
		t.Helper()
		var rows []model.Transaction
		b.ok(b.db.Where("account_id = ?", account).Order("transaction_date, id").Find(&rows).Error)
		var got []string
		for _, r := range rows {
			got = append(got, r.Kind+" "+r.Amount.String())
		}
		if s := strings.Join(got, ", "); s != want {
			t.Errorf("ledger is %s, want %s", s, want)
		}
	}
	ledger("opening_balance 100, adjustment -20")

	added := b.change(edit("transactions", "create", 0, fields{"account_id": account, "amount": "-5", "transaction_date": "2026-02-03"}))
	ledger("opening_balance 100, flow -5, adjustment -15")
	corrected := b.change(edit("balance_reports", "update", march, fields{"balance": "95"}))
	ledger("opening_balance 100, flow -5")
	b.undo(corrected)
	ledger("opening_balance 100, flow -5, adjustment -15")
	b.undo(added)
	ledger("opening_balance 100, adjustment -20")
	gone := b.change(edit("balance_reports", "delete", march, nil))
	ledger("opening_balance 100")
	b.holds(account, usd, "100")
	b.undo(gone)
	ledger("opening_balance 100, adjustment -20")
	b.holds(account, usd, "80")

	// Deleting the adjustment does not make the statement wrong.
	var adjustment model.Transaction
	b.ok(b.db.Where("account_id = ? AND kind = 'adjustment'", account).Take(&adjustment).Error)
	b.change(edit("transactions", "delete", adjustment.ID, nil))
	b.holds(account, usd, "80")
}

// Settings are keyed by user_id, so preview, receipt and undo have to find
// the row without an id column like other editable tables.
func TestChange_SettingsTaxRatesPreviewReceiptUndoAndRow(t *testing.T) {
	b := newBook(t)
	update := edit("settings", "update", b.user, fields{"long_term_tax_rate": "20", "short_term_tax_rate": "35.5"})

	seen, err := b.svc.Change(b.Context(), b.user, records.Request{Preview: true, Edits: []records.Edit{update}})
	b.ok(err)
	if !seen.Preview || len(seen.Changes) != 1 || seen.Changes[0].Table != "user_settings" ||
		seen.Changes[0].ID != b.user || fmt.Sprint(seen.Changes[0].After["long_term_tax_rate"]) != "20" {
		t.Fatalf("preview %+v", seen)
	}
	if _, err := b.svc.Row(b.Context(), b.user, "settings", b.user); !errors.Is(err, records.ErrRecordNotFound) {
		t.Fatalf("a preview kept settings: %v", err)
	}

	applied := b.change(update)
	if len(applied.Changes) != 1 || applied.Changes[0].Table != "user_settings" || applied.Changes[0].ID != b.user {
		t.Fatalf("receipt %+v", applied)
	}
	b.has("settings", b.user, fields{"long_term_tax_rate": "20", "short_term_tax_rate": "35.5"})
	if _, err := b.svc.Row(b.Context(), b.withUser(false).user, "settings", b.user); !errors.Is(err, records.ErrRecordNotFound) {
		t.Fatalf("another user read settings: %v", err)
	}

	undone := b.undo(applied)
	if len(undone.Changes) != 1 || undone.Changes[0].Table != "user_settings" {
		t.Fatalf("undo receipt %+v", undone)
	}
	b.has("settings", b.user, fields{"long_term_tax_rate": nil, "short_term_tax_rate": nil})

	b.undo(undone) // redo
	b.has("settings", b.user, fields{"long_term_tax_rate": "20", "short_term_tax_rate": "35.5"})

	changed := b.change(edit("settings", "update", b.user, fields{"long_term_tax_rate": "22", "short_term_tax_rate": nil}))
	if len(changed.Changes) != 1 || fmt.Sprint(changed.Changes[0].Before["long_term_tax_rate"]) != "20" ||
		fmt.Sprint(changed.Changes[0].Before["short_term_tax_rate"]) != "35.5" {
		t.Fatalf("rate change receipt %+v", changed)
	}
	b.has("settings", b.user, fields{"long_term_tax_rate": "22", "short_term_tax_rate": nil})
	b.undo(changed)
	b.has("settings", b.user, fields{"long_term_tax_rate": "20", "short_term_tax_rate": "35.5"})
}
