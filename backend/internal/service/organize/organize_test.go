package organize

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

// What the ledger already knows is never a question: the model is only asked
// about the rest.
func TestTheLedgerAnswersBeforeTheModel(t *testing.T) {
	w := newWorld(t)
	groceries, shopping, transfer := w.category("groceries"), w.category("shopping"), w.category("transfer")
	w.ok(w.db.Create(&model.CategorizationRule{UserID: w.user, Pattern: "RULED", MatchType: "contains", CategoryID: &shopping, IsActive: true}).Error)
	w.spend("Known Market", "-5", filed(groceries, "manual"))
	w.spend("Known Market", "-6", filed(groceries, "manual"))
	// A file made this entry, and the bank reported it later.
	repaid := w.bank(w.spend("Rewards Credit Card Payment", "8"), "bank", says("LOAN_PAYMENTS", "LOAN_PAYMENTS_CREDIT_CARD_PAYMENT", "HIGH"))
	w.ok(w.db.Model(repaid).UpdateColumn("source", "csv").Error)
	w.ok(w.db.Exec("UPDATE source_records SET outcome = 'linked', current = true WHERE transaction_id = ?", repaid.ID).Error)

	cases := []struct {
		name   string
		txn    *model.Transaction
		source string
		to     int64
		ready  bool
	}{
		{"a rule", w.spend("Ruled Shop", "-2"), fromRule, shopping, true},
		{"an earlier choice", w.spend("Known Market", "-3"), fromHistory, groceries, true},
		{"the bank reports a transfer", w.bank(w.spend("Move", "-4"), "bank", says("TRANSFER_OUT", "TRANSFER_OUT_SAVINGS", "HIGH")), fromBank, transfer, false},
		{"the bank reports what a file showed first", repaid, fromBank, transfer, true},
		{"the bank is sure", w.bank(w.spend("Sure Food", "-5"), "bank", says("FOOD_AND_DRINK", "FOOD_AND_DRINK_GROCERIES", "VERY_HIGH")), fromBank, groceries, true},
		{"the bank guesses", w.bank(w.spend("Maybe Food", "-6"), "bank", says("FOOD_AND_DRINK", "FOOD_AND_DRINK_GROCERIES", "LOW")), fromBank, groceries, false},
		{"nobody knows", w.spend("Mystery", "-7"), "", 0, false},
	}
	for _, c := range cases {
		g := w.group(c.txn)
		if g.Source != c.source || g.Ready != c.ready || value(g.Suggestion).CategoryID != c.to {
			t.Errorf("%s: got %s ready=%v %+v", c.name, g.Source, g.Ready, g.Suggestion)
		}
	}
	w.run(false)
	var asked []string
	for _, c := range w.model.calls[0] {
		asked = append(asked, *c.MerchantName)
	}
	slices.Sort(asked)
	if len(w.model.calls) != 1 || !slices.Equal(asked, []string{"Maybe Food", "Move", "Mystery"}) {
		t.Fatalf("asked %v in %d calls", asked, len(w.model.calls))
	}
}

// A merchant the owner filed under several categories stays the owner's
// decision, whatever the bank or the model says.
func TestConflictingChoicesNeverStartSelected(t *testing.T) {
	w := newWorld(t)
	w.spend("Superstore", "-5", filed(w.category("groceries"), "manual"))
	w.spend("Superstore", "-6", filed(w.category("shopping"), "manual"))
	txn := w.spend("Superstore", "-7")
	w.model.verdicts["SUPERSTORE"] = categorization.Verdict{CategorySlug: "shopping", Confidence: 0.99}
	w.run(false)
	if g := w.group(txn); g.Source != fromAI || g.Ready {
		t.Fatalf("got %+v", g)
	}
}

func TestOneMerchantIsOneDecision(t *testing.T) {
	w := newWorld(t)
	other := w.newAccount("credit_card")
	first := w.spend("Coffee Bar #12", "-5", described("COFFEE BAR 0012 REF 99812"))
	w.spend("Coffee Bar #48", "-6", described("COFFEE BAR 0048 REF 55120"))
	w.spend("Coffee Bar", "-7", inAccount(other))
	w.model.verdicts["COFFEE BAR #12"] = categorization.Verdict{CategorySlug: "food-and-dining", Confidence: 0.9}
	w.model.verdicts["COFFEE BAR"] = categorization.Verdict{CategorySlug: "food-and-dining", Confidence: 0.8}
	w.run(false)
	if w.model.questions() != 2 {
		t.Fatalf("asked %d questions, want one per account", w.model.questions())
	}
	g := w.group(first)
	if len(w.view().Groups) != 1 || len(g.Transactions) != 3 || !g.Transactions[0].Unsettled || !g.Ready || g.Confidence != 0.8 {
		t.Fatalf("got %+v", g)
	}
}

// The model names missing categories freely. Spellings of one name become
// one new category, and a name that exists is that category.
func TestNewCategoriesAreConsistent(t *testing.T) {
	w := newWorld(t)
	a, b, c, d := w.spend("A", "-1"), w.spend("A2X", "-2"), w.spend("Cc", "-3"), w.spend("Dd", "-4")
	w.model.verdicts["A"] = categorization.Verdict{NewName: "Pet Supplies", Parent: "shopping", Confidence: 0.9}
	w.model.verdicts["A2X"] = categorization.Verdict{NewName: "pet supply", Parent: "Animals", Confidence: 0.9}
	w.model.verdicts["CC"] = categorization.Verdict{NewName: "Pet Supplies", Parent: "Shopping", Confidence: 0.9}
	w.model.verdicts["DD"] = categorization.Verdict{NewName: "Subscription", Confidence: 0.9}
	w.run(false)
	shopping := w.category("shopping")
	for _, txn := range []*model.Transaction{a, c} {
		s := w.group(txn).Suggestion
		if s == nil || s.New == nil || s.New.Name != "Pet Supplies" || value(s.New.ParentID) != shopping {
			t.Errorf("got %+v", s)
		}
	}
	if s := w.group(b).Suggestion; s == nil || s.New == nil {
		t.Errorf("another new name: %+v", s)
	}
	if s := w.group(d).Suggestion; s == nil || s.CategoryID != w.category("subscriptions") {
		t.Errorf("an existing name: %+v", s)
	}
}

func TestInvestmentActivity(t *testing.T) {
	w := newWorld(t)
	broker := w.newAccount("investment")
	activity := func(kind, subtype string) map[string]any { return map[string]any{"type": kind, "subtype": subtype} }
	cases := []struct {
		kind, subtype, amount, name, slug string
		ready                             bool
	}{
		{"cash", "withdrawal", "-50", "Activity A", "transfer", true},
		{"cash", "dividend", "5", "Activity B", "dividends", true},
		{"cash", "interest", "6", "Activity C", "interest", true},
		{"fee", "account fee", "-3", "Activity D", "fees-and-charges", true},
		{"cash", "dividend", "-5", "Activity E", "", false},
		// Brokers also report what an account earned as a deposit or a bare
		// "transfer". Then the name tells, or somebody has to.
		{"transfer", "transfer", "9", "Staking reward", "rewards", true},
		{"cash", "deposit", "4", "EXAMPLE CORP REC 01/02/26 PAY 01/03/26 RATE 0.1", "dividends", true},
		{"cash", "deposit", "50", "Activity F", "", false},
		{"transfer", "transfer", "9", "Activity G", "", false},
		{"transfer", "transfer", "-9", "Interest", "", false},
	}
	for _, c := range cases {
		txn := w.bank(w.spend("", c.amount, inAccount(broker), described(c.name)), "investment", activity(c.kind, c.subtype))
		g := w.group(txn)
		want := int64(0)
		if c.slug != "" {
			want = w.category(c.slug)
		}
		if value(g.Suggestion).CategoryID != want || g.Ready != c.ready {
			t.Errorf("%s %s %s: got %+v ready=%v", c.kind, c.subtype, c.name, g.Suggestion, g.Ready)
		}
	}
	// What it was at a broker, a confident answer can settle, also a transfer.
	w.model.verdicts["ACTIVITY F"] = categorization.Verdict{CategorySlug: "transfer", Confidence: 0.9}
	w.run(false)
	for _, g := range w.view().Groups {
		if g.Merchant == "Activity F" && (!g.Ready || value(g.Suggestion).CategoryID != w.category("transfer")) {
			t.Errorf("deposit: %+v ready=%v", g.Suggestion, g.Ready)
		}
	}
	// A trade files itself, so it is never a question.
	stock := model.Asset{Symbol: fmt.Sprintf("ORG%d", w.user), Kind: "equity"}
	w.ok(w.db.Create(&stock).Error)
	leg := func(asset int64, amount string) *model.Transaction {
		return &model.Transaction{UserID: w.user, AccountID: broker, AssetID: asset, Kind: model.KindTradeLeg, Source: "manual",
			Amount: decimal.RequireFromString(amount), TransactionDate: time.Now()}
	}
	shares, cash := leg(stock.ID, "2"), leg(w.usd, "-20")
	w.ok(repository.NewTransactionRepository(w.db).CreateTradePair(w.Context(), shares, cash))
	w.bank(shares, "investment", activity("buy", "buy"))
	asked, unclear := w.model.questions(), 4
	w.run(true)
	if v := w.view(); slices.ContainsFunc(v.Groups, func(g Group) bool {
		return slices.ContainsFunc(g.Transactions, func(t Transaction) bool { return t.ID == shares.ID || t.ID == cash.ID })
	}) || w.model.questions() != asked+unclear {
		t.Fatalf("a trade became a question: %d asked, %+v", w.model.questions()-asked, v.Groups)
	}
}

// Asking about everything reconsiders settled transactions, but only a
// confident, different answer reaches the owner, and nothing is selected.
func TestAskingAboutEverything(t *testing.T) {
	w := newWorld(t)
	groceries, shopping := w.category("groceries"), w.category("shopping")
	moved := w.spend("Moved", "-1", filed(groceries, "ai"))
	w.spend("Same", "-2", filed(groceries, "history"))
	w.spend("Unsure", "-3", filed(groceries, service.MethodBank))
	w.spend("Between accounts", "-4", filed(w.category("transfer"), service.MethodBank))
	// The bank is sure of another category, and so is an earlier choice.
	banked := w.bank(w.spend("Banked", "-8", filed(shopping, "ai")), "bank", says("FOOD_AND_DRINK", "FOOD_AND_DRINK_GROCERIES", "VERY_HIGH"))
	w.spend("Habit", "-9", filed(groceries, "manual"))
	habit := w.spend("Habit", "-10", filed(shopping, "ai"))
	// What the owner chose is not a question any more, by hand or by rule.
	w.spend("Moved", "-5", filed(groceries, "manual"))
	w.spend("Moved", "-6", filed(groceries, "rule"))
	w.spend("Moved", "-7", filed(0, "manual"))
	w.model.verdicts["MOVED"] = categorization.Verdict{CategorySlug: "shopping", Confidence: 0.9}
	w.model.verdicts["SAME"] = categorization.Verdict{CategorySlug: "groceries", Confidence: 0.9}
	w.model.verdicts["UNSURE"] = categorization.Verdict{CategorySlug: "shopping", Confidence: 0.4}
	w.model.review = []categorization.CategoryReviewSuggestion{
		{Action: "rename", CategorySlug: "groceries", NewName: "Food at home", Confidence: 0.9, Reason: "Clearer"},
		{Action: "merge", CategorySlug: "groceries", TargetSlug: "missing", Confidence: 0.9},
		{Action: "rename", CategorySlug: "travel", NewName: "Trips", Confidence: 0.9},
	}
	if run := w.run(true); run.State != model.RunDone || run.Remaining != 0 {
		t.Fatalf("run: %+v", run)
	}
	if w.model.questions() != 5 {
		t.Fatalf("asked %d", w.model.questions())
	}
	v := w.view()
	if len(v.Groups) != 3 {
		t.Fatalf("groups: %+v", v.Groups)
	}
	for _, txn := range []*model.Transaction{banked, habit} {
		if g := w.group(txn); g.FromID != shopping || g.Suggestion.CategoryID != groceries || g.Ready {
			t.Errorf("%s: got %+v", value(txn.Description), g)
		}
	}
	g := w.group(moved)
	if g.FromID != groceries || g.Suggestion.CategoryID != shopping || g.Ready || len(g.Transactions) != 1 {
		t.Fatalf("got %+v", g)
	}
	if len(v.Suggestions) != 1 || v.Suggestions[0].Target != "Food at home" || v.Suggestions[0].Count == 0 {
		t.Fatalf("category suggestions: %+v", v.Suggestions)
	}
	// They are read against the catalog of the moment.
	w.ok(w.db.Exec("UPDATE categories SET name = 'Food at home' WHERE id = ?", groceries).Error)
	defer w.db.Exec("UPDATE categories SET name = 'Groceries' WHERE id = ?", groceries)
	if v := w.view(); len(v.Suggestions) != 0 {
		t.Fatalf("already accepted: %+v", v.Suggestions)
	}
}

// A dismissed change stays away, also from the next analysis, while the others
// stay.
func TestDismissedCategoryChangeIsGone(t *testing.T) {
	w := newWorld(t)
	groceries, shopping := w.category("groceries"), w.category("shopping")
	w.spend("Market", "-1", filed(groceries, "manual"))
	w.spend("Mall", "-2", filed(shopping, "manual"))
	w.model.review = []categorization.CategoryReviewSuggestion{
		{Action: "rename", CategorySlug: "groceries", NewName: "Food at home", Confidence: 0.9},
		{Action: "move", CategorySlug: "groceries", NewParentSlug: "shopping", Confidence: 0.9},
		{Action: "rename", CategorySlug: "shopping", NewName: "Shops", Confidence: 0.9},
	}
	w.run(true)
	expect := func(when string, want ...int64) {
		t.Helper()
		var got []int64
		for _, s := range w.view().Suggestions {
			got = append(got, s.CategoryID)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("%s: suggestions for %v, want %v", when, got, want)
		}
	}
	expect("analyzed", groceries, shopping)
	dismiss := func(id int64) {
		t.Helper()
		w.ok(w.svc.Dismiss(t.Context(), w.user, fmt.Sprintf("rename:%d", id)))
	}
	dismiss(groceries)
	expect("dismissed", shopping)
	dismiss(groceries)
	dismiss(shopping)
	expect("dismissed all")
	w.run(true)
	expect("analyzed again")
}

func TestApplyIsFinal(t *testing.T) {
	w := newWorld(t)
	groceries, shopping := w.category("groceries"), w.category("shopping")
	chosen, kept, blank := w.spend("Chosen", "-1", filed(groceries, service.MethodGuess)), w.spend("Kept", "-2", filed(groceries, service.MethodGuess)), w.spend("Blank", "-3")
	fresh, twin := w.spend("Fresh", "-4"), w.spend("Twin", "-5")
	split := w.spend("Split", "-6")
	w.ok(w.db.Create(&[]model.TransactionSplit{
		{TransactionID: split.ID, UserID: w.user, CategoryID: &groceries, Amount: decimal.NewFromInt(-4)},
		{TransactionID: split.ID, UserID: w.user, CategoryID: &shopping, Amount: decimal.NewFromInt(-2)},
	}).Error)
	hobby := &NewCategory{Name: "Model Trains", ParentName: "Hobbies"}
	out := w.apply(
		Decision{Key: "chosen", TransactionIDs: []int64{chosen.ID}, CategoryID: shopping},
		Decision{Key: "kept", TransactionIDs: []int64{kept.ID}, Keep: true},
		Decision{Key: "blank", TransactionIDs: []int64{blank.ID}, Keep: true},
		Decision{Key: "fresh", TransactionIDs: []int64{fresh.ID}, New: hobby},
		Decision{Key: "twin", TransactionIDs: []int64{twin.ID}, New: &NewCategory{Name: "model  trains", ParentName: "hobbies"}},
		Decision{Key: "split", TransactionIDs: []int64{split.ID}, CategoryID: shopping},
		Decision{Key: "gone", TransactionIDs: []int64{twin.ID}, CategoryID: 1 << 40},
		Decision{Key: "bad", TransactionIDs: []int64{twin.ID}, New: &NewCategory{Name: strings.Repeat("x", 200)}},
	)
	if !slices.Equal(out.Skipped, []int64{split.ID}) {
		t.Errorf("a category does not apply to a split entry: %+v", out.Skipped)
	}
	if out.Updated != 5 || len(out.Refused) != 2 || out.Refused[0].Key != "gone" || out.Refused[1].Key != "bad" {
		t.Fatalf("got %+v", out)
	}
	if row := w.read(chosen.ID); value(row.CategoryID) != shopping || value(row.CategorizationMethod) != "manual" {
		t.Errorf("chosen: %+v", row)
	}
	if row := w.read(kept.ID); value(row.CategoryID) != groceries || value(row.CategorizationMethod) != "manual" {
		t.Errorf("kept: %+v", row)
	}
	if row := w.read(blank.ID); row.CategoryID != nil || row.Unsettled() {
		t.Errorf("blank: %+v", row)
	}
	if row := w.read(split.ID); row.CategoryID != nil || row.CategorizationMethod != nil {
		t.Errorf("a category changed a split entry: %+v", row)
	}
	trains := w.category("model-trains")
	if value(w.read(fresh.ID).CategoryID) != trains || value(w.read(twin.ID).CategoryID) != trains {
		t.Error("both decisions use one new category")
	}
	if v := w.view(); v.Unsettled != 0 || len(v.Groups) != 0 {
		t.Errorf("nothing is left: %+v", v)
	}
	w.undo(out.ReceiptID)
	if row := w.read(chosen.ID); value(row.CategoryID) != groceries || !row.Unsettled() {
		t.Errorf("undone: %+v", row)
	}
	if v := w.view(); v.Unsettled != 5 || slices.ContainsFunc(v.Options, func(o Option) bool { return o.Name == "Model Trains" || o.Name == "Hobbies" }) {
		t.Errorf("undo also removes the new categories: %+v", v.Options)
	}
}

// A category made by Organize stays when someone else in the family uses it by
// the time the owner undoes the run.
func TestUndoKeepsACategoryTheFamilyUses(t *testing.T) {
	w := newWorld(t)
	mine, gone := w.spend("Fresh", "-4"), w.spend("Gone", "-5")
	w.ok(w.db.Delete(&gone).Error)
	out := w.apply(Decision{Key: "fresh", TransactionIDs: []int64{mine.ID, gone.ID}, New: &NewCategory{Name: "Family Trains"}})
	if out.Updated != 1 || !slices.Equal(out.Skipped, []int64{gone.ID}) {
		t.Errorf("got %+v", out)
	}
	trains := w.category("family-trains")
	other := newWorld(t)
	theirs := other.spend("Station", "-6", filed(trains, "manual"))
	w.undo(out.ReceiptID)
	if w.read(mine.ID).CategoryID != nil {
		t.Error("the run was not undone")
	}
	if value(other.read(theirs.ID).CategoryID) != trains || w.category("family-trains") != trains {
		t.Error("the category in use is gone")
	}
}

// Transactions that are gone by now leave no category behind.
func TestNoCategoryForNothing(t *testing.T) {
	w := newWorld(t)
	gone := w.spend("Gone", "-5")
	w.ok(w.db.Delete(&gone).Error)
	out := w.apply(Decision{Key: "gone", TransactionIDs: []int64{gone.ID}, New: &NewCategory{Name: "Ghost Trains", ParentName: "Ghosts"}})
	if out.ReceiptID != 0 || !slices.Equal(out.Skipped, []int64{gone.ID}) {
		t.Errorf("got %+v", out)
	}
	if slices.ContainsFunc(w.view().Options, func(o Option) bool { return strings.HasPrefix(o.Name, "Ghost") }) {
		t.Error("an empty category was left behind")
	}
}

// Transfer takes subcategories here as it does in Settings.
func TestTransferSubcategory(t *testing.T) {
	w := newWorld(t)
	transfer := w.category(model.TransferCategorySlug)
	if !slices.ContainsFunc(w.view().Options, func(o Option) bool { return o.ID == transfer && o.CanParent }) {
		t.Error("Transfer is not offered as a parent")
	}
	out := w.apply(Decision{Key: "x", TransactionIDs: []int64{w.spend("Rent share", "-5").ID}, New: &NewCategory{Name: "Family Money", ParentID: &transfer}})
	if out.Updated != 1 || w.category("family-money") == 0 {
		t.Errorf("got %+v", out)
	}
	w.undo(out.ReceiptID)
}

// Categories are shared, so only an administrator adds one. The rest of the
// submission is saved.
// Leaving something uncategorized settles it.
func TestLeftUncategorizedStaysAway(t *testing.T) {
	w := newWorld(t)
	spent := w.spend("Aa", "-1")
	fee := w.bank(w.spend("", "-2", described("Synthetic fee"), inAccount(w.newAccount("investment"))), "investment",
		map[string]any{"type": "fee", "subtype": "miscellaneous fee"})
	w.apply(Decision{Key: "a", TransactionIDs: []int64{spent.ID}, Keep: true}, Decision{Key: "b", TransactionIDs: []int64{w.group(fee).Transactions[0].ID}, Keep: true})
	if v := w.view(); len(v.Groups) != 0 {
		t.Fatalf("still asking about %+v", v.Groups)
	}
	if row := w.read(fee.ID); row.CategoryID != nil || value(row.CategorizationMethod) != "manual" {
		t.Fatalf("got %+v", row)
	}
}

// An entry the owner deleted and the bank sent again is a question with its
// reason, and no model decides it.
func TestEntryBackAfterDelete(t *testing.T) {
	w := newWorld(t)
	w.automatic()
	back := w.spend("Back", "-5", filed(w.category("groceries"), service.MethodGuess), func(t *model.Transaction) {
		t.RestoredAfterUserDeleteAt = new(time.Now())
	})
	w.model.verdicts["BACK"] = categorization.Verdict{CategorySlug: "shopping", Confidence: 0.95}
	w.pass()
	w.run(false)
	g := w.group(back)
	if g.Reason != restoredReason || g.Ready || value(g.Suggestion).CategoryID != w.category("groceries") || w.model.questions() != 0 {
		t.Fatalf("got %+v after %d questions", g, w.model.questions())
	}
	out := w.apply(Decision{TransactionIDs: []int64{back.ID}, Keep: true})
	if len(w.view().Groups) != 0 {
		t.Fatal("still asked after it was kept")
	}
	w.undo(out.ReceiptID)
	if g := w.group(back); g.Reason != restoredReason {
		t.Fatalf("undone: %+v", g)
	}
}

// A bank's guess that money moved between accounts needs a second opinion.
func TestBankGuessesATransfer(t *testing.T) {
	w := newWorld(t)
	w.automatic()
	guess := func(name string) *model.Transaction {
		return w.bank(w.spend(name, "-5", filed(w.category("transfer"), service.MethodGuess)), "bank", says("TRANSFER_OUT", "TRANSFER_OUT_ACCOUNT_TRANSFER", "LOW"))
	}
	moved, lunch, unclear := guess("Moved"), guess("Lunch"), guess("Unclear")
	w.model.verdicts["MOVED"] = categorization.Verdict{CategorySlug: "transfer", Confidence: 0.9}
	w.model.verdicts["LUNCH"] = categorization.Verdict{CategorySlug: "shopping", Confidence: 0.9}
	w.model.verdicts["UNCLEAR"] = categorization.Verdict{CategorySlug: "transfer", Confidence: 0.4}
	w.pass()
	for txn, slug := range map[*model.Transaction]string{moved: "transfer", lunch: "shopping"} {
		if row := w.read(txn.ID); value(row.CategoryID) != w.category(slug) || value(row.CategorizationMethod) != fromAI {
			t.Errorf("%s: %+v", *txn.MerchantName, row)
		}
	}
	if v := w.view(); len(v.Groups) != 1 || v.Groups[0].Transactions[0].ID != unclear.ID || v.Unsettled != 1 {
		t.Errorf("left for the owner: %+v", v.Groups)
	}
}

func TestOnlyAnAdministratorAddsCategories(t *testing.T) {
	w := newWorld(t)
	w.user = w.newUser(false)
	w.account = w.newAccount("checking")
	a, b := w.spend("A", "-1"), w.spend("B", "-2")
	out := w.apply(
		Decision{Key: "a", TransactionIDs: []int64{a.ID}, New: &NewCategory{Name: "Hobbies"}},
		Decision{Key: "b", TransactionIDs: []int64{b.ID}, CategoryID: w.category("shopping")},
	)
	if out.Updated != 1 || len(out.Refused) != 1 || out.Refused[0].Reason != service.ErrCategoryAdminRequired.Error() {
		t.Fatalf("got %+v", out)
	}
}

func TestApplyLeavesOtherPeopleAlone(t *testing.T) {
	w := newWorld(t)
	theirs := w.spend("Theirs", "-1")
	w.user = w.newUser(true)
	if out := w.apply(Decision{TransactionIDs: []int64{theirs.ID}, CategoryID: w.category("shopping")}); out.Updated != 0 || out.ReceiptID != 0 {
		t.Fatalf("got %+v", out)
	}
}

func TestTheModelSeesNoIdentifiers(t *testing.T) {
	w := newWorld(t)
	w.spend("Corner Shop", "-12.34", filed(w.category("shopping"), "manual"), described("Corner Shop visit"))
	w.spend("Corner Shop Two", "-12.34", described("Corner Shop Two user@example.test 415-555-0100 acct: 99887766 ref 123456789012 https://pay.example.test/x"))
	var prompt string
	w.model.hook = func(_ int, asked []categorization.Candidate) ([]categorization.Verdict, error) {
		prompt = categorization.BuildCompactPrompt(asked, nil)
		return nil, nil
	}
	w.run(false)
	for _, secret := range []string{"user@example.test", "555-0100", "99887766", "123456789012", "pay.example.test"} {
		if strings.Contains(prompt, secret) {
			t.Errorf("prompt contains %q", secret)
		}
	}
	if !strings.Contains(prompt, "Corner Shop Two") || !strings.Contains(prompt, "shopping") {
		t.Errorf("prompt lacks the name or how similar ones were filed: %s", prompt)
	}
}

func TestNothingWorksWithoutAModel(t *testing.T) {
	w := newWorld(t)
	w.target = nil
	known := w.bank(w.spend("Sure Food", "-5"), "bank", says("FOOD_AND_DRINK", "FOOD_AND_DRINK_GROCERIES", "VERY_HIGH"))
	if _, err := w.svc.Start(context.Background(), w.user, false); err != service.ErrCategorizationSettings {
		t.Fatalf("start: %v", err)
	}
	if g := w.group(known); !g.Ready || g.Pending {
		t.Fatalf("the ledger's own answers stay: %+v", g)
	}
}

// The model is not asked about a hidden account, and what was filed there
// suggests nothing elsewhere. Showing it leaves the rest to the usual rules.
func TestHiddenAccountIsNotClassified(t *testing.T) {
	w := newWorld(t)
	w.automatic()
	hidden := w.newAccount("savings")
	hide := func(is bool) {
		w.Helper()
		w.ok(w.db.Exec("UPDATE accounts SET is_active = ? WHERE id = ?", !is, hidden).Error)
	}
	hide(true)
	w.spend("Known", "-1", filed(w.category("groceries"), "manual"), inAccount(hidden))
	inside, twin, outside := w.spend("Inside", "-2", inAccount(hidden)), w.spend("Known", "-3"), w.spend("Outside", "-4")
	for _, name := range []string{"INSIDE", "OUTSIDE"} {
		w.model.verdicts[name] = categorization.Verdict{CategorySlug: "shopping", Confidence: 0.9}
	}
	asked := func() []string {
		var names []string
		for _, call := range w.model.calls {
			for _, c := range call {
				names = append(names, value(c.MerchantName))
			}
		}
		slices.Sort(names)
		return names
	}
	w.pass()
	w.run(true)
	if got := slices.Compact(asked()); !slices.Equal(got, []string{"Known", "Outside"}) {
		t.Errorf("asked about %v", got)
	}
	if row := w.read(inside.ID); row.CategoryID != nil {
		t.Errorf("filed %+v", row)
	}
	if w.read(outside.ID).CategoryID == nil || w.read(twin.ID).CategoryID != nil {
		t.Errorf("filed %+v and %+v", w.read(outside.ID), w.read(twin.ID))
	}
	for _, g := range w.view().Groups {
		for _, row := range g.Transactions {
			if row.AccountID == hidden {
				t.Errorf("offers %+v", row)
			}
		}
	}

	hide(false)
	w.pass()
	if row := w.read(inside.ID); value(row.CategoryID) != w.category("shopping") {
		t.Errorf("after showing it: %+v", row)
	}
}

// A request that waits to be repeated is put together again when an account
// was hidden meanwhile, whatever it asks.
func TestHidingAnAccountStopsWaitingRequests(t *testing.T) {
	for name, tc := range map[string]struct {
		// first fails the first request.
		first func(w *world, fail func() error)
		// sent is the text of every request.
		sent func(w *world) []any
	}{
		"questions": {
			func(w *world, fail func() error) {
				w.model.hook = func(_ int, asked []categorization.Candidate) ([]categorization.Verdict, error) {
					return w.model.script(asked), fail()
				}
			},
			func(w *world) (out []any) {
				for _, call := range w.model.calls {
					out = append(out, call)
				}
				return out
			},
		},
		"category review": {
			func(w *world, fail func() error) {
				w.model.reviewHook = func() error {
					w.reviews = append(w.reviews, *w.model.seen)
					return fail()
				}
			},
			func(w *world) (out []any) {
				for _, call := range w.reviews {
					out = append(out, call)
				}
				return out
			},
		},
		"names": {
			func(w *world, fail func() error) {
				w.model.nameHook = func(int, []categorization.NameCandidate) ([]categorization.NameVerdict, error) { return nil, fail() }
			},
			func(w *world) (out []any) {
				for _, call := range w.model.nameCalls {
					out = append(out, call)
				}
				return out
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			// The older account is asked about first.
			hidden, shown := w.account, w.newAccount("savings")
			for account, word := range map[int64]string{hidden: "SECRETSHOP", shown: "OPENSHOP"} {
				w.spend(word, "-2", inAccount(account))
				w.spend(word, "-2", inAccount(account), filed(w.category("groceries"), "manual"))
				csvTx(w, word+" PURCHASE", "-3", inAccount(account))
			}
			waiting := false
			tc.first(w, func() error {
				if waiting {
					return nil
				}
				waiting = true
				return service.AnalysisTimeout
			})
			before := 0
			w.svc.pause = func(context.Context, time.Duration) {
				if waiting && before == 0 {
					before = len(tc.sent(w))
					w.ok(w.db.Exec("UPDATE accounts SET is_active = FALSE WHERE id = ?", hidden).Error)
				}
			}
			run := w.run(true)
			sent := tc.sent(w)
			if before != 1 || len(sent) < 2 {
				t.Fatalf("%d requests before hiding, %d in all", before, len(sent))
			}
			if first := upperJSON(t, sent[:1]); !strings.Contains(first, "SECRETSHOP") {
				t.Errorf("the first request had nothing to hide: %s", first)
			}
			rest := upperJSON(t, sent[1:])
			if strings.Contains(rest, "SECRETSHOP") || !strings.Contains(rest, "OPENSHOP") {
				t.Errorf("sent after hiding: %s", rest)
			}
			if run.State != model.RunDone {
				t.Errorf("run %+v", run)
			}
		})
	}
}

// The progress of an analysis is that of the accounts that are shown, wherever
// it is read.
func TestHiddenAccountLeavesTheCountsOfARun(t *testing.T) {
	type count struct{ done, total, failed int }
	answer := func(w *world, asked []categorization.Candidate) ([]categorization.Verdict, error) {
		return w.model.script(asked), nil
	}
	pause := func(w *world) {
		_, err := w.svc.Pause(w.Context(), w.user)
		w.ok(err)
	}
	for name, tc := range map[string]struct {
		// reply is what the model does about each account's merchant, in order.
		reply func(w *world, call int, asked []categorization.Candidate) ([]categorization.Verdict, error)
		state string
		// before counts both accounts, after only the second.
		before, after count
	}{
		"paused, both wait": {nil, model.RunPaused, count{0, 2, 0}, count{0, 1, 0}},
		"paused, the hidden one is answered": {func(w *world, _ int, asked []categorization.Candidate) ([]categorization.Verdict, error) {
			pause(w)
			return answer(w, asked)
		}, model.RunPaused, count{1, 2, 0}, count{0, 1, 0}},
		"failed, both wait": {func(*world, int, []categorization.Candidate) ([]categorization.Verdict, error) {
			return nil, service.AnalysisQuota
		}, model.RunFailed, count{0, 2, 0}, count{0, 1, 0}},
		"failed, the hidden one is answered": {func(w *world, call int, asked []categorization.Candidate) ([]categorization.Verdict, error) {
			if call > 1 {
				return nil, service.AnalysisQuota
			}
			return answer(w, asked)
		}, model.RunFailed, count{1, 2, 0}, count{0, 1, 0}},
		"done, the hidden one was unreadable": {func(w *world, call int, asked []categorization.Candidate) ([]categorization.Verdict, error) {
			if call == 1 {
				return nil, service.AnalysisTruncated
			}
			return answer(w, asked)
		}, model.RunDone, count{2, 2, 1}, count{1, 1, 0}},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.svc.Batch = 1
			w.spend("First", "-1")
			w.spend("Second", "-1", inAccount(w.newAccount("savings")))
			check := func(when string, want count) {
				t.Helper()
				polled, err := w.svc.Progress(t.Context(), w.user)
				w.ok(err)
				for where, run := range map[string]*model.ClassificationRun{"page": w.view().Run, "poll": polled} {
					if got := (count{run.Total - run.Remaining, run.Total, run.Failed}); got != want || run.State != tc.state {
						t.Errorf("%s, %s: %s %+v, want %s %+v", when, where, run.State, got, tc.state, want)
					}
				}
			}
			if tc.reply == nil {
				_, err := w.svc.Start(t.Context(), w.user, true)
				w.ok(err)
				pause(w)
			} else {
				w.model.hook = func(call int, asked []categorization.Candidate) ([]categorization.Verdict, error) {
					return tc.reply(w, call, asked)
				}
				w.run(true)
			}
			check("both shown", tc.before)
			w.hide(w.account, true)
			check("one hidden", tc.after)
			if tc.state == model.RunPaused {
				if run, err := w.svc.Start(t.Context(), w.user, false); err != nil || run.Total != tc.after.total || run.Remaining != 1 {
					t.Errorf("continued with %+v, %v", run, err)
				}
				pause(w)
			}
			w.hide(w.account, false)
			check("shown again", tc.before)
		})
	}
}

// What the model said about the category list came from the accounts shown at
// the time. It waits while one of them is hidden.
func TestHiddenAccountLeavesTheCategorySuggestions(t *testing.T) {
	setup := func(t *testing.T) (*world, int64) {
		w := newWorld(t)
		groceries, shopping := w.category("groceries"), w.category("shopping")
		second := w.newAccount("savings")
		w.spend("SECRETSHOP", "-1", filed(groceries, "manual"))
		w.spend("Market", "-1", filed(groceries, "manual"), inAccount(second))
		w.spend("Mall", "-1", filed(shopping, "manual"), inAccount(second))
		w.model.reviewHook = func() error {
			reason := "Both are shops"
			if strings.Contains(upperJSON(t, w.model.seen), "SECRETSHOP") {
				reason = "SECRETSHOP is a shop"
			}
			w.model.review = []categorization.CategoryReviewSuggestion{
				{Action: "merge", CategorySlug: "groceries", TargetSlug: "shopping", Confidence: 0.9, Reason: reason},
			}
			return nil
		}
		// Someone else's hidden account says nothing about this owner.
		stranger := model.Account{UserID: w.newUser(false), Name: "Synthetic", InstitutionSlug: "generic", AccountType: "checking", PrimaryQuoteAssetID: w.usd, IsActive: true}
		w.ok(w.db.Create(&stranger).Error)
		t.Cleanup(func() { w.db.Exec("DELETE FROM accounts WHERE id = ?", stranger.ID) })
		return w, stranger.ID
	}
	gone := func(w *world, v Improvement) {
		w.Helper()
		if got := append(w.view().Suggestions, w.waiting()...); len(got) != 0 {
			w.Errorf("hidden: %+v", got)
		}
		if _, err := w.svc.Accept(w.Context(), w.user, v.Key, v.Version); err == nil {
			w.Error("accepted a suggestion that is not shown")
		}
	}

	t.Run("of a run", func(t *testing.T) {
		w, stranger := setup(t)
		w.run(true)
		v := w.only(w.view().Suggestions)
		w.hide(stranger, true)
		w.only(w.view().Suggestions)
		w.hide(w.account, true)
		gone(w, v)
		w.hide(w.account, false)
		w.only(w.view().Suggestions)
		// Hidden before the analysis, the account has no part in it.
		w.hide(w.account, true)
		w.run(true)
		for _, hidden := range []bool{true, false} {
			w.hide(w.account, hidden)
			if v := w.only(w.view().Suggestions); v.Reason != "Both are shops" {
				t.Errorf("hidden %v: %q", hidden, v.Reason)
			}
		}
	})
	t.Run("of the weekly look", func(t *testing.T) {
		w, _ := setup(t)
		v := w.only(w.look())
		w.hide(w.account, true)
		gone(w, v)
		// The next look asks again, without the hidden account.
		if v := w.only(w.look()); v.Reason != "Both are shops" {
			t.Errorf("asked again: %q", v.Reason)
		}
	})
}

// upperJSON is v as text in capitals, for a search that ignores case.
func upperJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return strings.ToUpper(string(b))
}
