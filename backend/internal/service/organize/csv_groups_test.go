package organize

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	csvmerchant "github.com/gregwym/offbook/backend/internal/merchant"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
	"github.com/gregwym/offbook/backend/internal/testutil/statementfile"
)

// names answers naming requests by a part of the bank's text.
func (w *world) names(byPart map[string]string) {
	w.model.nameHook = func(_ int, asked []categorization.NameCandidate) ([]categorization.NameVerdict, error) {
		var out []categorization.NameVerdict
		for _, c := range asked {
			for part, name := range byPart {
				if strings.Contains(c.Description, part) {
					out = append(out, categorization.NameVerdict{Ref: c.Ref, Name: name})
				}
			}
		}
		return out, nil
	}
}

// sorts answers categorization by a part of the merchant's name.
func (w *world) sorts(byPart map[string]string) {
	w.model.hook = func(_ int, asked []categorization.Candidate) ([]categorization.Verdict, error) {
		var out []categorization.Verdict
		for _, c := range asked {
			for part, slug := range byPart {
				if strings.Contains(strings.ToUpper(value(c.MerchantName)), part) {
					out = append(out, categorization.Verdict{Ref: c.Ref, CategorySlug: slug, Confidence: 0.9})
				}
			}
		}
		return out, nil
	}
}

func ids(g Group) []int64 {
	var out []int64
	for _, t := range g.Transactions {
		out = append(out, t.ID)
	}
	slices.Sort(out)
	return out
}

func (w *world) together(want bool, a, b *model.Transaction) {
	w.Helper()
	if got := slices.Contains(ids(w.group(a)), b.ID); got != want {
		w.Errorf("%q and %q in one group = %v, want %v", *a.Description, *b.Description, got, want)
	}
}

// One payee and purpose is one decision under its readable name, although the
// bank writes another code in every row. Money of a different nature, another
// payee or the other direction stays apart, even under one name.
func TestOrganizeGroupsImportedRowsByReadableName(t *testing.T) {
	w := newWorld(t)
	savings := w.newAccount("savings")
	rentRaw := "PAYMENT TO FABRIKAM CARD-HOUSING Q1W2E3R4T5"
	rent := csvTx(w, rentRaw, "-900")
	rentAgain := csvTx(w, "PAYMENT TO FABRIKAM CARD-HOUSING Z9Y8X7W6V5", "-900")
	rentOther := csvTx(w, "PAYMENT TO FABRIKAM PYMTS-RENT PMT 000111222", "-900", inAccount(savings))
	card := csvTx(w, "PAYMENT TO FABRIKAM CARD-PMT A1B2C3D4E5", "-55")
	back := csvTx(w, "PAYMENT TO FABRIKAM CARD-PMT K1L2M3N4P5", "55")
	other := csvTx(w, "PAYMENT TO CONTOSO CARD-PMT 000333444", "-70")
	// The model gives everything of one company the same name, and one name
	// that says nothing.
	w.names(map[string]string{"FABRIKAM": "Fabrikam", "CONTOSO": "Card payment"})
	w.pass()

	g := w.group(rent)
	if want := []int64{rent.ID, rentAgain.ID, rentOther.ID}; g.Merchant != "Fabrikam" || !slices.Equal(ids(g), want) {
		t.Fatalf("rent = %q %v, want Fabrikam %v", g.Merchant, ids(g), want)
	}
	for _, row := range g.Transactions {
		if row.Name != "Fabrikam" || !strings.HasPrefix(row.BankDescription, "PAYMENT TO FABRIKAM") {
			t.Errorf("row shows %q with bank text %q", row.Name, row.BankDescription)
		}
	}
	w.together(false, rent, card)
	w.together(false, card, back)
	w.together(false, card, other)
	if g := w.group(other); !strings.Contains(g.Merchant, "Contoso") {
		t.Errorf("a name without the payee was shown: %q", g.Merchant)
	}

	// The bank's text is there also when it reads the same as the name.
	plain := w.spend("", "-3", described("Corner Cafe"))
	if row := w.group(plain).Transactions[0]; row.Name != "Corner Cafe" || row.BankDescription != "Corner Cafe" {
		t.Errorf("same text: %+v", row)
	}

	// The owner's own name for a row leads, and is its own group.
	w.ok(w.db.Model(&model.Transaction{}).Where("id = ?", rentAgain.ID).Update("merchant_name", "Landlord").Error)
	if g := w.group(rentAgain); g.Merchant != "Landlord" || len(g.Transactions) != 1 {
		t.Errorf("own name = %+v", g)
	}

	// One decision files the group; undoing it brings the same group back.
	before := ids(w.group(rent))
	out := w.apply(Decision{TransactionIDs: before, CategoryID: w.category("housing")})
	for _, id := range before {
		if row := w.read(id); value(row.CategoryID) != w.category("housing") || value(row.MerchantName) != "" {
			t.Errorf("filed row: %+v", row)
		}
	}
	w.undo(out.ReceiptID)
	if got := ids(w.group(rent)); !slices.Equal(got, before) {
		t.Errorf("after undo %v, want %v", got, before)
	}
}

// Two payees stay two decisions when the model calls both the same, whether
// the name says what the money was for or only how it moved, with one
// suggestion for both and without any.
func TestOneNameForTwoPayeesStaysApart(t *testing.T) {
	for _, c := range []struct{ a, b, format, name string }{
		{"Fabrikam", "Contoso", "RENT PAYMENT TO %s HOMES", "Rent payment"},
		// The payees start like the purpose.
		{"Renton", "Rental", "RENT PAYMENT TO %s HOMES", "Rent payment"},
		{"Fabrikam", "Contoso", "PAYMENT TO %s CREDIT CARD-AUTO PAY", "Credit card payment"},
		{"Fabrikam", "Contoso", "TRANSFER TO %s", "Transfer"},
		{"Fabrikam", "Contoso", "PAYMENT TO %s INC-PAYROLL", "Payroll"},
	} {
		for _, slug := range []string{"", "housing"} {
			w := newWorld(t)
			a := csvTx(w, fmt.Sprintf(c.format, strings.ToUpper(c.a))+" Q1W2E3R4T5", "-900")
			b := csvTx(w, fmt.Sprintf(c.format, strings.ToUpper(c.b))+" Z9Y8X7W6V5", "-900")
			w.names(map[string]string{" TO ": c.name})
			if slug != "" {
				w.sorts(map[string]string{" TO ": slug})
			}
			w.run(false)
			w.together(false, a, b)
			if x, y := w.group(a).Merchant, w.group(b).Merchant; !strings.Contains(x, c.a) || !strings.Contains(y, c.b) {
				t.Errorf("titles %q and %q do not say who was paid", x, y)
			}
			// Also with such a name from the cache.
			w.ok(w.db.Model(&model.CSVDisplayName{}).Where("user_id = ?", w.user).Updates(map[string]any{"display_name": c.name, "ai_name": c.name}).Error)
			w.together(false, a, b)
		}
	}
}

// A part of a group without a suggestion joins the rest and keeps the group
// from starting selected. Different suggestions are different decisions.
func TestOneNameWithDifferentAnswers(t *testing.T) {
	w := newWorld(t)
	a := csvTx(w, "NORTHWIND STORE EAST", "-5")
	csvTx(w, "NORTHWIND STORE WEST", "-6")
	w.names(map[string]string{"NORTHWIND": "Northwind"})
	w.sorts(map[string]string{"EAST": "groceries"})
	w.run(false)
	g := w.group(a)
	if len(g.Transactions) != 2 || g.Ready || g.Pending || value(g.Suggestion).CategoryID != w.category("groceries") {
		t.Fatalf("got %+v", g)
	}

	w = newWorld(t)
	a = csvTx(w, "NORTHWIND STORE EAST", "-5")
	b := csvTx(w, "NORTHWIND STORE WEST", "-6")
	w.names(map[string]string{"NORTHWIND": "Northwind"})
	w.sorts(map[string]string{"EAST": "groceries", "WEST": "shopping"})
	w.run(false)
	w.together(false, a, b)
	if g := w.group(a); !g.Conflict || g.Ready {
		t.Fatalf("got %+v", g)
	}
}

// Rules, earlier choices and answers of the model keep comparing the bank's
// text, so a new or changed readable name loses none of them.
func TestReadableNamesKeepWhatIsKnown(t *testing.T) {
	w := newWorld(t)
	groceries, shopping := w.category("groceries"), w.category("shopping")
	w.ok(w.db.Create(&model.CategorizationRule{UserID: w.user, Pattern: "FABRIKAM CARD-PMT", MatchType: "contains", CategoryID: &shopping, IsActive: true}).Error)
	csvTx(w, "NORTHWIND MARKET 000111", "-5", filed(groceries, "manual"))
	history := csvTx(w, "NORTHWIND MARKET 000222", "-6")
	ruled := csvTx(w, "PAYMENT TO FABRIKAM CARD-PMT 000333", "-7")
	asked := csvTx(w, "CONTOSO STORE", "-8")
	w.sorts(map[string]string{"CONTOSO": "shopping"})

	check := func(when string) {
		t.Helper()
		for txn, want := range map[*model.Transaction]struct {
			source   string
			category int64
		}{history: {fromHistory, groceries}, ruled: {fromRule, shopping}, asked: {fromAI, shopping}} {
			if g := w.group(txn); g.Source != want.source || value(g.Suggestion).CategoryID != want.category || !g.Ready {
				t.Errorf("%s: %q got %+v", when, *txn.Description, g)
			}
		}
	}
	w.run(false)
	check("local names")
	questions := w.model.questions()

	w.svc.now = func() time.Time { return time.Now().Add(25 * time.Hour) }
	w.names(map[string]string{"NORTHWIND": "Northwind Grocers", "FABRIKAM": "Fabrikam credit card", "CONTOSO": "Contoso Stores"})
	w.run(false)
	check("model names")
	if g := w.group(asked); g.Merchant != "Contoso Stores" {
		t.Fatalf("title = %q", g.Merchant)
	}
	if w.model.questions() != questions {
		t.Errorf("a new name asked the model again: %d -> %d", questions, w.model.questions())
	}
}

// Names of an earlier version stay until the model named the template again:
// one question per template, within the daily budget.
func TestUpgradeNamesTemplatesAgainOnce(t *testing.T) {
	w := newWorld(t)
	var rows []*model.Transaction
	for i := range 6 {
		payee, old := "FABRIKAM", "Fabrikm Crd"
		if i%2 == 1 {
			payee, old = "CONTOSO", "Contso Crd"
		}
		tx := csvTx(w, fmt.Sprintf("PAYMENT TO %s CARD A%dB2C3D4E5", payee, i), "-5")
		rows = append(rows, tx)
		// The cleaning of earlier releases gave every row its own key.
		w.ok(w.db.Create(&model.CSVDisplayName{UserID: w.user, TransactionID: tx.ID, InputKey: fmt.Sprintf("%064x", i), DisplayName: old, AIName: &old}).Error)
	}
	show := func(when, fabrikam, contoso string) {
		t.Helper()
		for i, tx := range rows {
			want := fabrikam
			if i%2 == 1 {
				want = contoso
			}
			if got := getDisplayName(t, w, w.user, tx.ID); got != want {
				t.Errorf("%s: row %d = %q, want %q", when, i, got, want)
			}
		}
	}
	show("before the first pass", "Fabrikm Crd", "Contso Crd")

	w.svc.DailyCalls = 0
	w.pass()
	if len(w.model.nameCalls) != 0 {
		t.Fatalf("asked without a budget: %d", len(w.model.nameCalls))
	}
	show("no budget", "Fabrikm Crd", "Contso Crd")

	w.svc.DailyCalls = 100
	w.model.nameHook = func(int, []categorization.NameCandidate) ([]categorization.NameVerdict, error) {
		return nil, service.AnalysisUnavailable
	}
	w.pass()
	show("provider down", "Fabrikm Crd", "Contso Crd")
	failed := w.model.nameQuestions()

	w.svc.now = func() time.Time { return time.Now().Add(25 * time.Hour) }
	w.names(map[string]string{"FABRIKAM": "Fabrikam card payment", "CONTOSO": "Card payment"})
	w.pass()
	// The answer without a payee is refused and asked once more.
	show("answered", "Fabrikam card payment", "Contso Crd")
	if got := w.model.nameQuestions() - failed; got != 3 {
		t.Errorf("asked %d questions for 2 templates and one retry", got)
	}

	w.svc.now = func() time.Time { return time.Now().Add(50 * time.Hour) }
	w.names(map[string]string{"CONTOSO": "Contoso card payment"})
	w.pass()
	show("recovered", "Fabrikam card payment", "Contoso card payment")
	calls := len(w.model.nameCalls)
	w.pass()
	if len(w.model.nameCalls) != calls {
		t.Errorf("named again: %d -> %d", calls, len(w.model.nameCalls))
	}
}

// A saved name whose template is still the same is asked about again only when
// it would be refused today.
func TestUpgradeAsksOnlyAboutNamesRefusedToday(t *testing.T) {
	w := newWorld(t)
	saved := func(description, name string) *model.Transaction {
		tx := csvTx(w, description, "-5")
		w.ok(w.db.Create(&model.CSVDisplayName{UserID: w.user, TransactionID: tx.ID, InputKey: csvmerchant.CSVDisplayKey(description, true), DisplayName: name, AIName: &name}).Error)
		return tx
	}
	good := saved("PAYMENT TO NORTHWIND CARD", "Northwind card payment")
	nobody := saved("PAYMENT TO FABRIKAM CARD-RENT PMT", "Rent payment")
	capitals := saved("PAYMENT TO IRS TREAS", "Irs payment")

	w.svc.DailyCalls = 0
	w.pass()
	if got := getDisplayName(t, w, w.user, nobody.ID); got != "Rent payment" {
		t.Errorf("without a budget the old name became %q", got)
	}

	w.svc.DailyCalls = 100
	w.names(map[string]string{"NORTHWIND": "Not asked", "FABRIKAM": "Fabrikam rent payment", "IRS": "IRS tax payment"})
	w.pass()
	w.pass()
	if got := w.model.nameQuestions(); got != 2 {
		t.Errorf("asked %d questions, want one for each refused name", got)
	}
	for tx, want := range map[*model.Transaction]string{good: "Northwind card payment", nobody: "Fabrikam rent payment", capitals: "IRS tax payment"} {
		if got := getDisplayName(t, w, w.user, tx.ID); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

// One payee has one name in two accounts and two files, and the model sees the
// names it gave before.
func TestOneNameAcrossAccountsAndImports(t *testing.T) {
	w := newWorld(t)
	savings := w.newAccount("savings")
	w.names(map[string]string{"FABRIKAM": "Fabrikam rent payment", "CONTOSO": "Contoso"})
	load := func(account int64, desc, amount string) *model.Transaction {
		t.Helper()
		res, err := statementfile.Rows(t.Context(), worldTxService(w), service.ImportReview{}, w.user, account, extractCSV(t, "Date,Description,Amount\n2026-06-15,"+desc+","+amount+"\n"), true)
		if err != nil || res.InsertedCount != 1 {
			t.Fatalf("import: %+v, %v", res, err)
		}
		var tx model.Transaction
		w.ok(w.db.Where("user_id = ? AND description = ?", w.user, desc).First(&tx).Error)
		return &tx
	}
	first := load(w.account, "PAYMENT TO FABRIKAM CARD-HOUSING Q1W2E3R4T5", "-30.00")
	w.pass()
	second := load(savings, "PAYMENT TO FABRIKAM CARD-HOUSING Z9Y8X7W6V5", "-30.00")
	w.pass()
	if w.model.nameQuestions() != 1 {
		t.Errorf("the same template was asked %d times", w.model.nameQuestions())
	}
	for _, tx := range []*model.Transaction{first, second} {
		if got := getDisplayName(t, w, w.user, tx.ID); got != "Fabrikam rent payment" {
			t.Errorf("name = %q", got)
		}
	}
	w.together(true, first, second)

	load(savings, "PAYMENT TO CONTOSO 000444", "-41.00")
	w.pass()
	if last := w.model.namesInUse[len(w.model.namesInUse)-1]; !slices.Equal(last, []string{"Fabrikam rent payment"}) {
		t.Errorf("names in use = %q", last)
	}
}
