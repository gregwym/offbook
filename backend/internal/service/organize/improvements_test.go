package organize

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
	"github.com/gregwym/offbook/backend/internal/service/household"
	"github.com/gregwym/offbook/backend/internal/service/records"
)

func cameIn(day int) change {
	return func(t *model.Transaction) { t.CreatedAt = time.Date(2026, 6, day, 9, 0, 0, 0, time.UTC) }
}

func tagged(tags ...string) change {
	return func(t *model.Transaction) { t.Tags = tags }
}

func (w *world) newCategory(name string, parent int64, age time.Duration) int64 {
	w.Helper()
	c := model.Category{Name: name, Slug: fmt.Sprintf("test-%d", time.Now().UnixNano()), CreatedAt: time.Now().Add(-age)}
	if parent != 0 {
		c.ParentID = &parent
	}
	w.ok(w.db.Create(&c).Error)
	return c.ID
}

// look does the weekly look and returns what waits then.
func (w *world) look() []Improvement {
	w.Helper()
	w.ok(w.svc.reviewFor(w.Context(), w.user))
	return w.waiting()
}

func (w *world) waiting() []Improvement {
	w.Helper()
	out, err := w.svc.Improvements(w.Context(), w.user)
	w.ok(err)
	return out
}

func (w *world) only(list []Improvement) Improvement {
	w.Helper()
	if len(list) != 1 {
		w.Fatalf("want one suggestion, got %d: %+v", len(list), list)
	}
	return list[0]
}

func (w *world) accept(v Improvement) *Applied {
	w.Helper()
	out, err := w.svc.Accept(w.Context(), w.user, v.Key, v.Version)
	w.ok(err)
	if out.ReceiptID == 0 {
		w.Fatalf("%s cannot be undone", v.Key)
	}
	return out
}

func (w *world) filedAs(when string, t *model.Transaction, category int64, method string) {
	w.Helper()
	got := w.read(t.ID)
	if value(got.CategoryID) != category || value(got.CategorizationMethod) != method {
		w.Fatalf("%s: %s is in %d by %q, want %d by %q", when, merchantName(&got), value(got.CategoryID), value(got.CategorizationMethod), category, method)
	}
	if !got.Amount.Equal(t.Amount) || got.AccountID != t.AccountID || got.DeletedAt.Valid {
		w.Fatalf("%s: the entry itself changed: %+v", when, got)
	}
}

func shop(detail string) map[string]any { return says("GENERAL_MERCHANDISE", detail, "VERY_HIGH") }

// A merchant the owner filed one way is gathered there. What the owner chose
// and what the bank calls another kind stay.
func TestMerchantInDifferentCategories(t *testing.T) {
	w := newWorld(t)
	groceries, shopping, gas := w.category("groceries"), w.category("shopping"), w.category("gas")
	budget := model.Budget{UserID: &w.user, CategoryID: shopping, Amount: decimal.NewFromInt(100), Period: "monthly", IsActive: true}
	w.ok(w.db.Create(&budget).Error)
	card := w.newAccount("credit_card")
	store := func(amount string, category int64, method string) *model.Transaction {
		return w.bank(w.spend("Bulk Barn", amount, filed(category, method), inAccount(card)), "bank", shop("SUPERSTORE"))
	}
	mine := w.bank(w.spend("Bulk Barn", "-1", filed(groceries, "manual")), "bank", shop("SUPERSTORE"))
	w.bank(w.spend("Bulk Barn", "-2", filed(groceries, "manual")), "bank", shop("SUPERSTORE"))
	stray, other := store("-10", shopping, service.MethodBank), store("-20.50", shopping, "ai")
	fuel := w.bank(w.spend("Bulk Barn", "-30", filed(gas, service.MethodBank)), "bank", says("TRANSPORTATION", "GAS", "VERY_HIGH"))
	refund := w.spend("Bulk Barn", "5", filed(shopping, service.MethodBank))

	if got := w.waiting(); len(got) != 0 {
		t.Fatalf("before the first look: %+v", got)
	}
	v := w.only(w.look())
	if v.Kind != fileMerchant || v.Subject != "Bulk Barn" || v.TargetID != groceries || v.Count != 2 || len(v.Transactions) != 2 {
		t.Fatalf("got %+v", v)
	}
	if len(v.Impact) != 1 || v.Impact[0].Totals[0].Amount != "-30.5" || !slices.Equal(v.BudgetMoves, []BudgetMove{{From: "Shopping"}}) {
		t.Fatalf("impact %+v", v.Impact)
	}
	if got := w.view().Suggestions; len(got) != 1 || got[0].Key != v.Key {
		t.Fatalf("Organize shows %+v", got)
	}
	done := w.accept(v)
	if done.Updated != 2 {
		t.Fatalf("updated %d", done.Updated)
	}
	expect := func(when string, category int64, stays, moved string) {
		t.Helper()
		w.filedAs(when, stray, category, moved)
		w.filedAs(when, mine, groceries, "manual")
		w.filedAs(when, fuel, gas, stays)
		w.filedAs(when, refund, shopping, stays)
	}
	expect("applied", groceries, service.MethodBank, "manual")
	if got := w.waiting(); len(got) != 0 {
		t.Fatalf("left after applying: %+v", got)
	}
	if _, err := w.svc.Accept(t.Context(), w.user, v.Key, v.Version); !errors.Is(err, ErrSuggestionGone) {
		t.Fatalf("applied twice: %v", err)
	}
	w.undo(done.ReceiptID)
	expect("undone", shopping, service.MethodBank, service.MethodBank)
	w.filedAs("undone", other, shopping, "ai")
}

// Without a choice of the owner nearly all of a merchant has to agree. An
// owner who uses several categories means it.
func TestMerchantsLeftAlone(t *testing.T) {
	w := newWorld(t)
	groceries, shopping := w.category("groceries"), w.category("shopping")
	bank := service.MethodBank
	w.spend("Both", "-1", filed(groceries, "manual"))
	w.spend("Both", "-2", filed(groceries, "manual"))
	w.spend("Both", "-3", filed(shopping, "manual"))
	w.spend("Both", "-4", filed(shopping, bank))
	for i, c := range []int64{groceries, groceries, groceries, shopping} {
		w.spend("Undecided", fmt.Sprintf("-%d", i+1), filed(c, bank))
	}
	w.spend("Sent", "-1", filed(w.category("transfer"), bank))
	for range 5 {
		w.spend("Sent", "-1", filed(groceries, bank))
	}
	pair := w.spend("Paired", "-1", filed(shopping, bank))
	w.ok(w.db.Model(pair).UpdateColumn("transfer_pair_id", pair.ID).Error)
	for range 5 {
		w.spend("Paired", "-1", filed(groceries, bank))
	}
	if got := w.look(); len(got) != 0 {
		t.Fatalf("got %+v", got)
	}
	for range 4 {
		w.spend("Undecided", "-9", filed(groceries, bank))
	}
	if v := w.only(w.look()); v.Subject != "Undecided" || v.Count != 1 || v.Reason != "7 of 8 transactions are there" {
		t.Fatalf("got %+v", v)
	}
}

// A choice the owner keeps repeating where Offbook cannot learn it becomes a
// rule, which also files what is still elsewhere.
func TestRepeatedChoiceBecomesARule(t *testing.T) {
	w := newWorld(t)
	groceries, shopping := w.category("groceries"), w.category("shopping")
	card := w.newAccount("credit_card")
	mine := w.bank(w.spend("Corner Kiosk", "-1", filed(groceries, "manual"), cameIn(1)), "bank", shop("KIOSK"))
	w.bank(w.spend("Corner Kiosk", "-2", filed(groceries, "manual"), cameIn(8), inAccount(card)), "bank", shop("SNACKS"))
	stray := w.bank(w.spend("Corner Kiosk", "-3", filed(shopping, service.MethodBank), inAccount(w.newAccount("cash"))), "bank", shop("KIOSK"))
	if v := w.only(w.look()); v.Kind != fileMerchant {
		t.Fatalf("twice is no habit: %+v", v)
	}
	w.bank(w.spend("Corner Kiosk", "-4", filed(groceries, "manual"), cameIn(15), inAccount(card)), "bank", shop("KIOSK"))
	v := w.only(w.look())
	if v.Kind != addRule || v.Count != 1 || len(v.Transactions) != 4 || v.Transactions[0].ID != stray.ID || v.Reason != "You chose this 3 times by hand" {
		t.Fatalf("got %+v", v)
	}
	done := w.accept(v)
	rules := func() []model.CategorizationRule {
		var out []model.CategorizationRule
		w.ok(w.db.Where("user_id = ?", w.user).Find(&out).Error)
		return out
	}
	if got := rules(); len(got) != 1 || got[0].Pattern != "Corner Kiosk" || value(got[0].CategoryID) != groceries || value(w.read(stray.ID).CategorizationRuleID) != got[0].ID {
		t.Fatalf("rules %+v", got)
	}
	w.filedAs("applied", stray, groceries, categorization.MethodRule)
	w.filedAs("applied", mine, groceries, "manual")
	w.undo(done.ReceiptID)
	if got := rules(); len(got) != 0 {
		t.Fatalf("the rule outlived the undo: %+v", got)
	}
	w.filedAs("undone", stray, shopping, service.MethodBank)
	// The name would catch another merchant as well.
	w.spend("Corner Kiosk Cinema", "-9", filed(shopping, "manual"))
	if v := w.only(w.look()); v.Kind != fileMerchant {
		t.Fatalf("too wide a rule: %+v", v)
	}
}

// Two categories with one name become one, with their budget and what the
// bank files there, and the undo brings all of it back.
func TestMergingCategoriesCanBeUndone(t *testing.T) {
	w := newWorld(t)
	groceries, shopping := w.category("groceries"), w.category("shopping")
	twin := w.newCategory("Grocery", shopping, 0)
	if nameKey("Grocery") == nameKey("Groceries") {
		t.Fatal("the test needs an exact twin")
	}
	w.ok(w.db.Exec("UPDATE categories SET name = 'groceries' WHERE id = ?", twin).Error)
	w.spend("Market", "-1", filed(groceries, "manual"))
	w.spend("Market hall", "-1", filed(groceries, "manual"))
	moved := w.spend("Stall", "-3", filed(twin, "manual"))
	budget := model.Budget{UserID: &w.user, CategoryID: twin, Amount: decimal.NewFromInt(40), Period: "monthly", IsActive: true}
	w.ok(w.db.Create(&budget).Error)
	w.ok(w.db.Exec("INSERT INTO plaid_category_map (plaid_primary, plaid_detailed, category_id) VALUES ('TWIN', 'TWIN_DETAIL', ?)", twin).Error)
	defer w.db.Exec("DELETE FROM plaid_category_map WHERE plaid_primary = 'TWIN'")
	run := model.ClassificationRun{UserID: w.user, Trigger: model.ClassifyOwner, State: model.RunDone}
	w.ok(w.db.Create(&run).Error)
	w.ok(w.db.Create(&model.ClassificationAnswer{UserID: w.user, RunID: run.ID, Question: "old", CategoryID: &twin, Confidence: 0.95}).Error)
	answer := func(want int64) {
		t.Helper()
		answers, err := repository.NewClassificationRepository(w.db).Answers(t.Context(), w.user, nil)
		w.ok(err)
		if got := value(answers["old"].CategoryID); got != want {
			t.Fatalf("cached answer refers to %d, want %d", got, want)
		}
	}
	mapped := func() int64 {
		t.Helper()
		list, err := repository.PlaidCategories(t.Context(), w.db)
		w.ok(err)
		i := slices.IndexFunc(list, func(c repository.PlaidCategory) bool { return c.PlaidPrimary == "TWIN" })
		if i < 0 {
			return 0
		}
		return list[i].CategoryID
	}
	v := w.only(w.look())
	if v.Kind != mergeCategory || v.CategoryID != twin || v.TargetID != groceries || v.Count != 1 || v.Budgets != 1 {
		t.Fatalf("got %+v", v)
	}
	if !slices.Equal(v.BudgetMoves, []BudgetMove{{From: v.Subject, To: v.Target}, {To: v.Target, Existing: true}}) {
		t.Fatalf("budget moves %+v", v.BudgetMoves)
	}
	done := w.accept(v)
	answer(groceries)
	w.filedAs("merged", moved, groceries, "manual")
	w.ok(w.db.First(&budget, budget.ID).Error)
	if budget.CategoryID != groceries || mapped() != groceries {
		t.Fatalf("budget in %d, bank category in %d", budget.CategoryID, mapped())
	}
	w.undo(done.ReceiptID)
	answer(twin)
	w.filedAs("undone", moved, twin, "manual")
	w.ok(w.db.First(&budget, budget.ID).Error)
	if budget.CategoryID != twin || mapped() != twin {
		t.Fatalf("after the undo: budget in %d, bank category in %d", budget.CategoryID, mapped())
	}
	// Only an administrator changes what everyone shares.
	w.ok(w.db.Exec("UPDATE users SET is_admin = FALSE WHERE id = ?", w.user).Error)
	if got := w.waiting(); len(got) != 0 {
		t.Fatalf("a member was offered %+v", got)
	}
}

func TestMergeNeedsCurrentPreview(t *testing.T) {
	w := newWorld(t)
	a := w.newCategory("Crockery", w.category("shopping"), 0)
	b := w.newCategory("Crockery", 0, 0)
	w.spend("China", "-1", filed(a, "manual"))
	first := w.only(w.look())
	w.spend("Cups", "-2", filed(b, "manual"))
	sameDirection := w.only(w.waiting())
	w.spend("Plates", "-3", filed(b, "manual"))
	reversed := w.only(w.waiting())
	if first.CategoryID != b || sameDirection.CategoryID != b || reversed.CategoryID != a || reversed.Key != first.Key {
		t.Fatalf("expected same pair with a new direction: %+v", reversed)
	}
	for _, old := range []Improvement{first, sameDirection} {
		if _, err := w.svc.Accept(w.Context(), w.user, old.Key, old.Version); !errors.Is(err, ErrSuggestionChanged) {
			t.Fatalf("stale merge: %v", err)
		}
	}
	w.accept(reversed)
}

func TestMergeHouseholdBudgetWithoutMyTransactions(t *testing.T) {
	w := newWorld(t)
	home, err := household.NewService(w.db, "").Create(t.Context(), w.user, "Our home")
	w.ok(err)
	a := w.newCategory("Tableware", w.category("shopping"), 0)
	b := w.newCategory("Tableware", 0, 0)
	preview := w.only(w.look())
	for _, id := range []int64{a, b} {
		w.ok(w.db.Create(&model.Budget{HouseholdID: &home.ID, CategoryID: id, Period: "monthly", Amount: decimal.NewFromInt(25), IsActive: true}).Error)
	}
	if _, err := w.svc.Accept(w.Context(), w.user, preview.Key, preview.Version); !errors.Is(err, ErrSuggestionChanged) {
		t.Fatalf("applied after budget changed: %v", err)
	}
	v := w.only(w.waiting())
	if v.Count != 0 || v.Budgets != 1 || !slices.Equal(v.BudgetMoves, []BudgetMove{{From: v.Subject, To: v.Target, Household: true, Added: true}}) {
		t.Fatalf("missing household budget impact: %+v", v)
	}
	done := w.accept(v)
	check := func(n int, amount int64) {
		t.Helper()
		var budgets []model.Budget
		w.ok(w.db.Where("household_id = ?", home.ID).Find(&budgets).Error)
		if len(budgets) != n || !budgets[0].Amount.Equal(decimal.NewFromInt(amount)) {
			t.Fatalf("household budgets: %+v", budgets)
		}
	}
	check(1, 50)
	w.undo(done.ReceiptID)
	check(2, 25)
}

// Merging a budget into a subcategory gives it its own budget, so its existing
// spending leaves its parent's budget. The preview shows both moves and the
// ledger follows them through the undo.
func TestMergeBudgetTakesTargetExistingSpendingFromParent(t *testing.T) {
	w := newWorld(t)
	home, err := household.NewService(w.db, "").Create(t.Context(), w.user, "Our home")
	w.ok(err)
	_, err = household.NewService(w.db, "").SetShare(t.Context(), w.user, w.account, home.ID, model.VisibilityFullRead)
	w.ok(err)
	shopping, groceries := w.category("shopping"), w.category("groceries")
	a := w.newCategory("Bakeware", groceries, 0)
	b := w.newCategory("Bakeware", shopping, 0)
	for _, budget := range []model.Budget{
		{HouseholdID: &home.ID, CategoryID: a, Period: "monthly", Amount: decimal.NewFromInt(25), IsActive: true},
		{HouseholdID: &home.ID, CategoryID: shopping, Period: "monthly", Amount: decimal.NewFromInt(100), IsActive: true},
	} {
		w.ok(w.db.Create(&budget).Error)
	}
	w.spend("Whisk", "-12", filed(b, "manual"))
	v := w.only(w.look())
	if v.Kind != mergeCategory || v.CategoryID != a || v.TargetID != b || v.Count != 0 {
		t.Fatalf("got %+v", v)
	}
	if want := []BudgetMove{
		{Household: true, From: v.Subject, To: v.Target},
		{Household: true, From: "Shopping", To: v.Target, Existing: true},
	}; !slices.Equal(v.BudgetMoves, want) {
		t.Fatalf("budget moves = %+v, want %+v", v.BudgetMoves, want)
	}
	budgets := service.NewBudgetService(repository.NewBudgetRepository(w.db), repository.NewCategoryRepository(w.db))
	shared, err := household.NewService(w.db, "").Book(t.Context(), w.user)
	w.ok(err)
	spent := func() map[int64]decimal.Decimal {
		t.Helper()
		list, err := budgets.Spend(t.Context(), shared, time.Now())
		w.ok(err)
		out := map[int64]decimal.Decimal{}
		for _, s := range list {
			out[s.CategoryID] = s.Spent
		}
		return out
	}
	before := spent()
	if !before[shopping].Equal(decimal.NewFromInt(12)) || !before[a].Equal(decimal.Zero) {
		t.Fatalf("before: parent=%s source=%s, want 12 and 0", before[shopping], before[a])
	}
	if _, ok := before[b]; ok {
		t.Fatalf("before: target already has a budget: %+v", before)
	}
	done := w.accept(v)
	after := spent()
	if !after[shopping].Equal(decimal.Zero) || !after[b].Equal(decimal.NewFromInt(12)) {
		t.Fatalf("after: parent=%s target=%s, want 0 and 12", after[shopping], after[b])
	}
	w.undo(done.ReceiptID)
	undone := spent()
	if !undone[shopping].Equal(decimal.NewFromInt(12)) || !undone[a].Equal(decimal.Zero) {
		t.Fatalf("after undo: parent=%s source=%s, want 12 and 0", undone[shopping], undone[a])
	}
	if _, ok := undone[b]; ok {
		t.Fatalf("after undo: target still has a budget: %+v", undone)
	}
}

func TestUnusedCategories(t *testing.T) {
	w := newWorld(t)
	shopping, old := w.category("shopping"), 100*24*time.Hour
	empty := w.newCategory("Lamps", 0, old)
	rare := w.newCategory("Candles", shopping, old)
	w.newCategory("Rugs", 0, time.Hour)
	// Another member uses this one.
	theirs := w.newCategory("Vases", 0, old)
	one := w.spend("Wax", "-1", filed(rare, "manual"))
	owner, account := w.user, w.account
	w.user = w.newUser(false)
	w.account = w.newAccount("checking")
	for range 3 {
		w.spend("Clay", "-1", filed(theirs, "manual"))
	}
	w.user, w.account = owner, account
	got := w.look()
	if len(got) != 2 {
		t.Fatalf("got %+v", got)
	}
	for _, v := range got {
		done := w.accept(v)
		switch v.CategoryID {
		case empty:
			if v.Kind != removeCategory || v.Count != 0 {
				t.Fatalf("empty: %+v", v)
			}
		case rare:
			if v.Kind != mergeCategory || v.TargetID != shopping {
				t.Fatalf("rare: %+v", v)
			}
			w.filedAs("merged", one, shopping, "manual")
		default:
			t.Fatalf("unexpected %+v", v)
		}
		w.undo(done.ReceiptID)
		var n int64
		w.ok(w.db.Model(&model.Category{}).Where("id = ?", v.CategoryID).Count(&n).Error)
		if n != 1 {
			t.Fatalf("%s did not come back", v.Subject)
		}
	}
	w.filedAs("undone", one, rare, "manual")
}

func TestTags(t *testing.T) {
	w := newWorld(t)
	groceries := w.category("groceries")
	long := func(t *model.Transaction) { t.TransactionDate = time.Now().AddDate(-2, 0, 0) }
	for range 3 {
		w.spend("Hotel", "-1", filed(groceries, "manual"), tagged("Holiday"))
	}
	two := w.spend("Bar", "-1", filed(groceries, "manual"), tagged("work", "holidays", "Holiday"))
	stale := w.spend("Moving van", "-1", filed(groceries, "manual"), tagged("move"), long)
	w.spend("Old but ruled", "-1", filed(groceries, "manual"), tagged("club"), long)
	w.spend("Recent", "-1", filed(groceries, "manual"), tagged("once"))
	rule := model.CategorizationRule{UserID: w.user, Pattern: "nothing", MatchType: "contains", CategoryID: &groceries, IsActive: true, AddTags: model.Tags{"club", "holidays"}}
	w.ok(w.db.Create(&rule).Error)
	got := w.look()
	if len(got) != 2 {
		t.Fatalf("got %+v", got)
	}
	expect := func(when string, twoTags, staleTags, ruleTags []string) {
		t.Helper()
		w.ok(w.db.First(&rule, rule.ID).Error)
		if a, b := w.read(two.ID).Tags, w.read(stale.ID).Tags; !slices.Equal(a, twoTags) || !slices.Equal(b, staleTags) || !slices.Equal(rule.AddTags, ruleTags) {
			t.Fatalf("%s: %v, %v, rule %v", when, a, b, rule.AddTags)
		}
	}
	var receipts []int64
	for _, v := range got {
		if v.Count != 1 || v.Impact != nil {
			t.Fatalf("got %+v", v)
		}
		receipts = append(receipts, w.accept(v).ReceiptID)
	}
	expect("applied", []string{"work", "Holiday"}, []string{}, []string{"club", "Holiday"})
	for _, id := range receipts {
		w.undo(id)
	}
	expect("undone", []string{"work", "holidays", "Holiday"}, []string{"move"}, []string{"club", "holidays"})
}

// A dismissed suggestion comes back only when much more speaks for it.
func TestDismissedUntilMuchChanged(t *testing.T) {
	w := newWorld(t)
	groceries, shopping := w.category("groceries"), w.category("shopping")
	stray := func(n int) {
		for range n {
			w.spend("Bulk Barn", "-1", filed(shopping, service.MethodBank))
		}
	}
	w.spend("Bulk Barn", "-1", filed(groceries, "manual"))
	w.spend("Bulk Barn", "-1", filed(groceries, "manual"))
	stray(2)
	v := w.only(w.look())
	w.ok(w.svc.Dismiss(t.Context(), w.user, v.Key))
	if got := w.waiting(); len(got) != 0 {
		t.Fatalf("dismissed: %+v", got)
	}
	stray(2)
	if got := w.look(); len(got) != 0 {
		t.Fatalf("two more: %+v", got)
	}
	stray(1)
	if v := w.only(w.look()); v.Count != 5 {
		t.Fatalf("got %+v", v)
	}
	// Someone else's answer is their own.
	w.user = w.newUser(false)
	w.ok(w.svc.Dismiss(t.Context(), w.user, v.Key))
	if _, err := w.svc.Accept(t.Context(), w.user, v.Key, v.Version); !errors.Is(err, ErrSuggestionGone) {
		t.Fatalf("applied for another user: %v", err)
	}
}

// Looks are a week apart whatever restarts in between, and what waits does not
// pile up.
func TestWeeklyLook(t *testing.T) {
	w := newWorld(t)
	groceries, shopping := w.category("groceries"), w.category("shopping")
	mixed := func(name string, strays int) {
		w.spend(name, "-1", filed(groceries, "manual"))
		w.spend(name, "-1", filed(groceries, "manual"))
		for range strays {
			w.spend(name, "-1", filed(shopping, service.MethodBank))
		}
	}
	for _, name := range []string{"Ash", "Birch", "Cedar", "Doug", "Elm", "Fir"} {
		mixed(name, 1)
	}
	now := time.Now()
	at := func(after time.Duration) []Improvement {
		t.Helper()
		w.svc.now = func() time.Time { return now.Add(after) }
		_, err := w.svc.Review(t.Context())
		w.ok(err)
		return w.waiting()
	}
	names := func(list []Improvement) (out []string) {
		for _, v := range list {
			out = append(out, v.Subject)
		}
		slices.Sort(out)
		return out
	}
	first := names(at(0))
	if len(first) != maxOffered {
		t.Fatalf("got %v", first)
	}
	mixed("Zelkova", 4)
	day := 24 * time.Hour
	if got := names(at(6 * day)); !slices.Equal(got, first) {
		t.Fatalf("too early: %v", got)
	}
	if got := names(at(7 * day)); !slices.Equal(got, first) {
		t.Fatalf("what waits goes first: %v", got)
	}
	w.accept(w.waiting()[0])
	if got := names(at(8 * day)); len(got) != maxOffered-1 {
		t.Fatalf("filled up before the week was over: %v", got)
	}
	if got := names(at(14 * day)); len(got) != maxOffered || !slices.Contains(got, "Zelkova") {
		t.Fatalf("next week: %v", got)
	}
	if n := len(w.model.calls); n != 0 {
		t.Fatalf("asked the model about %d batches", n)
	}
}

// The model is asked about overlapping categories once for each list.
func TestOverlapsAreAskedOnce(t *testing.T) {
	w := newWorld(t)
	groceries, shopping := w.category("groceries"), w.category("shopping")
	w.spend("Market", "-1", filed(groceries, "manual"))
	w.spend("Mall", "-1", filed(shopping, "manual"))
	w.model.review = []categorization.CategoryReviewSuggestion{
		{Action: "rename", CategorySlug: "shopping", NewName: "Shops", Confidence: 0.9},
		{Action: "merge", CategorySlug: "groceries", TargetSlug: "shopping", Confidence: 0.9, Reason: "Both are shops"},
	}
	v := w.only(w.look())
	if v.Kind != mergeCategory || v.Reason != "Both are shops" {
		t.Fatalf("got %+v", v)
	}
	w.model.seen = nil
	w.only(w.look())
	if w.model.seen != nil {
		t.Fatal("asked again about the same list")
	}
	w.newCategory("Garden", 0, 0)
	w.look()
	if w.model.seen == nil {
		t.Fatal("did not ask about a new list")
	}
	w.target = nil
	w.newCategory("Balcony", 0, 0)
	w.model.seen = nil
	w.only(w.look())
	if w.model.seen != nil {
		t.Fatal("asked without a connection")
	}
}

// Suggestions that contradict each other or an open question wait their turn.
func TestSuggestionsAgree(t *testing.T) {
	w := newWorld(t)
	groceries, shopping := w.category("groceries"), w.category("shopping")
	twin := w.newCategory("groceries", shopping, 0)
	w.spend("Market", "-1", filed(groceries, "manual"))
	w.spend("Market hall", "-1", filed(groceries, "manual"))
	for range 2 {
		w.spend("Bulk Barn", "-1", filed(twin, "manual"))
	}
	w.spend("Bulk Barn", "-1", filed(shopping, service.MethodBank))
	merge := w.only(w.look())
	if merge.Kind != mergeCategory || merge.CategoryID != twin {
		t.Fatalf("got %+v", merge)
	}
	w.accept(merge)
	file := w.only(w.look())
	if file.Kind != fileMerchant || file.TargetID != groceries {
		t.Fatalf("after merging: %+v", file)
	}
	w.spend("Bulk Barn", "-1")
	if got := w.waiting(); len(got) != 0 {
		t.Fatalf("next to an open question: %+v", got)
	}
}

// Undoing on the Rules page is about entries, so a change to categories alone
// does not hide the last run there.
func TestRulesPageShowsRunsWithEntries(t *testing.T) {
	w := newWorld(t)
	w.newCategory("Lamps", 0, 100*24*time.Hour)
	w.accept(w.only(w.look()))
	runs, err := records.New(w.db, nil).LastRuns(t.Context(), w.user)
	w.ok(err)
	if len(runs) != 0 {
		t.Fatalf("got %+v", runs)
	}
}

// A share for reports only still counts in household budgets, so a budget
// suggestion that moves its spending between categories still moves the
// household budget.
func TestMergeBudgetCountsReportsOnlyHouseholdSpending(t *testing.T) {
	w := newWorld(t)
	home, err := household.NewService(w.db, "").Create(t.Context(), w.user, "Our home")
	w.ok(err)
	_, err = household.NewService(w.db, "").SetShare(t.Context(), w.user, w.account, home.ID, model.VisibilityReportsOnly)
	w.ok(err)
	shopping, groceries := w.category("shopping"), w.category("groceries")
	a := w.newCategory("Bakeware", groceries, 0)
	b := w.newCategory("Bakeware", shopping, 0)
	for _, budget := range []model.Budget{
		{HouseholdID: &home.ID, CategoryID: a, Period: "monthly", Amount: decimal.NewFromInt(25), IsActive: true},
		{HouseholdID: &home.ID, CategoryID: shopping, Period: "monthly", Amount: decimal.NewFromInt(100), IsActive: true},
	} {
		w.ok(w.db.Create(&budget).Error)
	}
	w.spend("Whisk", "-12", filed(b, "manual"))
	v := w.only(w.look())
	if v.Kind != mergeCategory || v.CategoryID != a || v.TargetID != b || v.Count != 0 {
		t.Fatalf("got %+v", v)
	}
	if want := []BudgetMove{
		{Household: true, From: v.Subject, To: v.Target},
		{Household: true, From: "Shopping", To: v.Target, Existing: true},
	}; !slices.Equal(v.BudgetMoves, want) {
		t.Fatalf("budget moves = %+v, want %+v", v.BudgetMoves, want)
	}
}
