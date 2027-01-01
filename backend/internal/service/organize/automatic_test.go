package organize

import (
	"context"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
	"github.com/gregwym/offbook/backend/internal/service/household"
	"github.com/gregwym/offbook/backend/internal/service/records"
)

// synced is an entry as bank sync stores it: with the bank's category.
func (w *world) synced(name, amount, primary, detailed string, changes ...change) *model.Transaction {
	w.Helper()
	slug := map[string]string{"TRANSFER_IN": "transfer", "TRANSFER_OUT": "transfer", "LOAN_PAYMENTS": "transfer", "GENERAL_MERCHANDISE": "shopping", "FOOD_AND_DRINK": "groceries"}[primary]
	changes = append([]change{described(name), func(t *model.Transaction) { t.DescriptionClean = &name }, filed(w.category(slug), service.MethodBank)}, changes...)
	return w.bank(w.spend("", amount, changes...), "bank", says(primary, detailed, "VERY_HIGH"))
}

func (w *world) is(what string, t *model.Transaction, slug, method string) {
	w.Helper()
	row := w.read(t.ID)
	if want := w.category(slug); value(row.CategoryID) != want || value(row.CategorizationMethod) != method {
		w.Errorf("%s: category %d by %q, want %s (%d) by %q", what, value(row.CategoryID), value(row.CategorizationMethod), slug, want, method)
	}
}

func (w *world) sure(name, slug string) {
	w.model.verdicts[name] = categorization.Verdict{CategorySlug: slug, Confidence: 0.95}
}

func (w *world) lastReceipt() int64 {
	w.Helper()
	var last model.ChangeReceipt
	w.ok(w.db.Where("user_id = ?", w.user).Order("id DESC").First(&last).Error)
	return last.ID
}

// A bank that was just connected brings years of entries. They are classified
// like today's: a transfer or a vague category gets a second look, and what
// nobody can tell is the only thing left to ask.
func TestOldEntriesAreClassifiedToo(t *testing.T) {
	w := newWorld(t)
	w.automatic()
	old := onDay(1)
	dinner := w.synced("ZELLE TO ALEX FOR DINNER", "-31", "TRANSFER_OUT", "TRANSFER_OUT_ACCOUNT_TRANSFER", old)
	plain := w.synced("ZELLE TO SAM", "-45", "TRANSFER_OUT", "TRANSFER_OUT_ACCOUNT_TRANSFER", old)
	store := w.synced("BULK BARN 0042", "-88", "GENERAL_MERCHANDISE", "GENERAL_MERCHANDISE_SUPERSTORES", old)
	gifts := w.synced("PAPER LANE", "-12", "GENERAL_MERCHANDISE", "GENERAL_MERCHANDISE_GIFTS_AND_NOVELTIES", old)
	market := w.synced("GREEN MARKET", "-20", "FOOD_AND_DRINK", "FOOD_AND_DRINK_GROCERIES", old)
	savings := w.synced("ONLINE TRANSFER TO SAVINGS", "-300", "TRANSFER_OUT", "TRANSFER_OUT_ACCOUNT_TRANSFER", old)
	bare := w.spend("Street Cart", "-9", old)
	w.sure("ZELLE TO ALEX FOR DINNER", "food-and-dining")
	w.sure("BULK BARN 0042", "groceries")
	w.sure("ONLINE TRANSFER TO SAVINGS", "transfer")
	w.sure("STREET CART", "food-and-dining")
	w.pass()
	w.is("a payment with a note", dinner, "food-and-dining", fromAI)
	w.is("a vague kind of spending", store, "groceries", fromAI)
	w.is("a vague kind nobody can improve", gifts, "shopping", service.MethodBank)
	w.is("a clear kind", market, "groceries", service.MethodBank)
	w.is("a transfer the model confirms", savings, "transfer", service.MethodBank)
	w.is("an entry without a category", bare, "food-and-dining", fromAI)
	w.is("a payment nobody can tell", plain, "transfer", service.MethodGuess)
	if n := w.model.questions(); n != 6 {
		t.Errorf("asked %d questions, want all but the clear kind", n)
	}
	if v := w.view(); v.Unsettled != 1 || len(v.Groups) != 1 || v.Groups[0].Transactions[0].ID != plain.ID || v.Groups[0].Ready {
		t.Errorf("left for the owner: %+v", v.Groups)
	}
	w.pass()
	if n := w.model.questions(); n != 6 {
		t.Errorf("asked again: %d questions", n)
	}
	// One undo takes the whole run back, and it stays that way.
	w.undo(w.lastReceipt())
	w.pass()
	w.is("undone", dinner, "transfer", service.MethodBank)
	w.is("undone", store, "shopping", service.MethodBank)
	// A new entry is a new decision, and the answer is known.
	again := w.synced("BULK BARN 0077", "-90", "GENERAL_MERCHANDISE", "GENERAL_MERCHANDISE_SUPERSTORES")
	w.pass()
	w.is("the next purchase", again, "groceries", fromAI)
	w.is("still undone", store, "shopping", service.MethodBank)
	if n := w.model.questions(); n != 6 {
		t.Errorf("asked about a known merchant: %d questions", n)
	}
}

// Money that left one account and arrived in another is a transfer whatever
// the model would say, so it is never asked.
func TestTransfersBetweenOwnAccountsAreNotAsked(t *testing.T) {
	w := newWorld(t)
	w.automatic()
	savings, card := w.newAccount("savings"), w.newAccount("credit_card")
	out := w.synced("TRF 1", "-500", "TRANSFER_OUT", "TRANSFER_OUT_ACCOUNT_TRANSFER", onDay(3))
	in := w.synced("TRF 2", "500", "TRANSFER_IN", "TRANSFER_IN_ACCOUNT_TRANSFER", onDay(5), inAccount(savings))
	// The other side came from a file, so no bank says what it is.
	toFile := w.synced("TRF 3", "-70", "TRANSFER_OUT", "TRANSFER_OUT_ACCOUNT_TRANSFER", onDay(8))
	fromFile := w.spend("Deposit", "70", onDay(8), inAccount(savings))
	paid := w.synced("CARD PAYMENT", "-210", "LOAN_PAYMENTS", "LOAN_PAYMENTS_CREDIT_CARD_PAYMENT", onDay(9))
	// The card is not in Offbook for this one. A repayment is clear anyway.
	elsewhere := w.synced("OTHER CARD PAYMENT", "-99", "LOAN_PAYMENTS", "LOAN_PAYMENTS_CREDIT_CARD_PAYMENT", onDay(9))
	received := w.spend("Payment received", "210", onDay(10), inAccount(card))
	// The same amount is no proof when the bank knows what one of them was for,
	// when it is too late, or when another entry already explains it.
	lunch := w.synced("GREEN MARKET", "-60", "FOOD_AND_DRINK", "FOOD_AND_DRINK_GROCERIES", onDay(12))
	friend := w.synced("ZELLE FROM SAM", "60", "TRANSFER_IN", "TRANSFER_IN_ACCOUNT_TRANSFER", onDay(12), inAccount(savings))
	late := w.synced("ZELLE FROM KIM", "500", "TRANSFER_IN", "TRANSFER_IN_ACCOUNT_TRANSFER", onDay(20), inAccount(savings))
	second := w.synced("ZELLE FROM LEE", "500", "TRANSFER_IN", "TRANSFER_IN_ACCOUNT_TRANSFER", onDay(7), inAccount(savings))
	var asked []string
	w.model.hook = func(_ int, batch []categorization.Candidate) (out []categorization.Verdict, _ error) {
		for _, c := range batch {
			asked = append(asked, *c.MerchantName)
			out = append(out, categorization.Verdict{Ref: c.Ref, CategorySlug: "shopping", Confidence: 0.99})
		}
		return out, nil
	}
	w.pass()
	for what, txn := range map[string]*model.Transaction{"out": out, "in": in, "to a file": toFile, "from a file": fromFile, "card payment": paid, "payment received": received, "another card": elsewhere} {
		w.is(what, txn, "transfer", service.MethodBank)
	}
	w.is("a purchase of the same amount", lunch, "groceries", service.MethodBank)
	for what, txn := range map[string]*model.Transaction{"from a friend": friend, "much later": late, "already explained": second} {
		w.is(what, txn, "shopping", fromAI)
	}
	if len(asked) != 3 {
		t.Errorf("asked about %v", asked)
	}
}

// A transfer to an account that the owner hid stays a transfer, and the hidden
// side is neither asked about nor changed.
func TestAHiddenAccountStillProvesATransfer(t *testing.T) {
	w := newWorld(t)
	w.automatic()
	hidden := w.newAccount("savings")
	out := w.synced("TRF 1", "-500", "TRANSFER_OUT", "TRANSFER_OUT_ACCOUNT_TRANSFER")
	in := w.spend("TRF 2", "500", inAccount(hidden))
	w.hide(hidden, true)
	w.pass()
	w.is("the side that is shown", out, "transfer", service.MethodBank)
	if row := w.read(in.ID); row.CategoryID != nil || len(w.model.calls) != 0 {
		t.Errorf("hidden side %+v after %d calls", row, len(w.model.calls))
	}
}

// What the ledger knows is saved while the model is unavailable, and the
// model's part is done once it is back.
func TestTheLedgersPartDoesNotWaitForTheModel(t *testing.T) {
	w := newWorld(t)
	w.automatic()
	w.synced("ZELLE TO SAM", "-45", "TRANSFER_OUT", "TRANSFER_OUT_ACCOUNT_TRANSFER", onDay(1))
	w.model.hook = func(int, []categorization.Candidate) ([]categorization.Verdict, error) {
		return nil, service.AnalysisDenied
	}
	w.pass()
	calls := len(w.model.calls)
	w.spend("Corner Cafe", "-4", filed(w.category("food-and-dining"), "manual"))
	known := w.spend("Corner Cafe", "-5", onDay(2))
	w.pass()
	w.is("an earlier choice", known, "food-and-dining", service.MethodHistory)
	if len(w.model.calls) != calls {
		t.Error("asked again at once")
	}
	w.model.hook = nil
	w.svc.now = func() time.Time { return time.Now().Add(25 * time.Hour) }
	w.pass()
	if len(w.model.calls) != calls+1 {
		t.Errorf("%d calls, want one more once it is back", len(w.model.calls)-calls)
	}
}

// What stays as it is: the owner's and a rule's categories, entries the bank
// has nothing on, loans, and everything while the model may not decide.
func TestAutomaticRunsLeaveTheRest(t *testing.T) {
	w := newWorld(t)
	w.automatic()
	loan := w.newAccount("loan")
	shopping := w.category("shopping")
	w.ok(w.db.Create(&model.CategorizationRule{UserID: w.user, Pattern: "RULED", MatchType: "contains", CategoryID: &shopping, IsActive: true}).Error)
	by := func(method string) change { return filed(w.category("transfer"), method) }
	kept := map[string]*model.Transaction{
		"chosen":      w.synced("ZELLE TO A", "-1", "TRANSFER_OUT", "TRANSFER_OUT_ACCOUNT_TRANSFER", by("manual")),
		"by a rule":   w.synced("ZELLE TO B", "-2", "TRANSFER_OUT", "TRANSFER_OUT_ACCOUNT_TRANSFER", by("rule")),
		"a new rule":  w.synced("RULED", "-3", "TRANSFER_OUT", "TRANSFER_OUT_ACCOUNT_TRANSFER"),
		"from a file": w.spend("Statement line", "-4", by(service.MethodBank)),
		"on a loan":   w.synced("PAYMENT", "5", "TRANSFER_IN", "TRANSFER_IN_ACCOUNT_TRANSFER", inAccount(loan)),
	}
	none := w.spend("ZELLE TO D", "-6", filed(0, "manual"))
	w.pass()
	for what, txn := range kept {
		if row := w.read(txn.ID); value(row.CategoryID) != w.category("transfer") || value(row.CategorizationMethod) != value(txn.CategorizationMethod) {
			t.Errorf("%s: %+v", what, row)
		}
	}
	if w.read(none.ID).CategoryID != nil || len(w.model.calls) != 0 {
		t.Errorf("asked %d times", len(w.model.calls))
	}
	w.svc.Threshold = 0
	off := w.synced("ZELLE TO SAM", "-45", "TRANSFER_OUT", "TRANSFER_OUT_ACCOUNT_TRANSFER")
	w.sure("ZELLE TO SAM", "shopping")
	w.pass()
	w.is("the model may not decide", off, "transfer", service.MethodBank)
}

// The bank can correct its own category later, and an update counts.
func TestTheBankChangesItsMind(t *testing.T) {
	w := newWorld(t)
	w.automatic()
	txn := w.synced("GREEN MARKET", "-20", "FOOD_AND_DRINK", "FOOD_AND_DRINK_GROCERIES", filed(w.category("shopping"), service.MethodBank))
	w.pass()
	w.is("corrected by the bank", txn, "groceries", service.MethodBank)
}

// The owner decides about a merchant while its question is on the way.
func TestTheOwnerDecidesDuringARun(t *testing.T) {
	w := newWorld(t)
	w.automatic()
	first := w.synced("BULK BARN", "-88", "GENERAL_MERCHANDISE", "GENERAL_MERCHANDISE_SUPERSTORES", onDay(1))
	second := w.synced("BULK BARN", "-89", "GENERAL_MERCHANDISE", "GENERAL_MERCHANDISE_SUPERSTORES", onDay(2))
	w.model.hook = func(_ int, asked []categorization.Candidate) ([]categorization.Verdict, error) {
		w.edit(first, "travel")
		return []categorization.Verdict{{Ref: asked[0].Ref, CategorySlug: "groceries", Confidence: 0.99}}, nil
	}
	w.pass()
	w.is("the owner's", first, "travel", "manual")
	w.is("its merchant", second, "travel", service.MethodHistory)
}

func (w *world) transactions() *service.TransactionService {
	return service.NewTransactionService(repository.NewTransactionRepository(w.db), repository.NewAccountRepository(w.db), repository.NewCategoryRepository(w.db)).
		WithStatementPositions(w.db, repository.NewAssetRepository(w.db))
}

func (w *world) edit(t *model.Transaction, slug string) *service.EditResult {
	w.Helper()
	out, err := w.transactions().Edit(w.Context(), w.user, t.ID, service.UpdateTransactionInput{CategoryID: new(w.category(slug))})
	w.ok(err)
	return out
}

// However the owner chooses a category, the merchant's other entries take it
// over in the same receipt, and one undo takes all of it back.
func TestAChoiceReachesTheWholeMerchant(t *testing.T) {
	ways := map[string]func(w *world, t *model.Transaction) int64{
		"Transactions": func(w *world, t *model.Transaction) int64 {
			out := w.edit(t, "food-and-dining")
			if out.Followed != 4 {
				w.Errorf("%d followed", out.Followed)
			}
			return out.ReceiptID
		},
		"several at once": func(w *world, t *model.Transaction) int64 {
			out, err := w.transactions().BulkEdit(w.Context(), w.user, []int64{t.ID}, service.BulkEditInput{CategoryID: new(w.category("food-and-dining"))})
			w.ok(err)
			if out.Updated != 1 || out.Followed != 4 {
				w.Errorf("%+v", out)
			}
			return out.ReceiptID
		},
		"Organize": func(w *world, t *model.Transaction) int64 {
			return w.apply(Decision{TransactionIDs: []int64{t.ID}, CategoryID: w.category("food-and-dining")}).ReceiptID
		},
		"the assistant": func(w *world, t *model.Transaction) int64 {
			out, err := records.New(w.db, household.NewService(w.db, "").Book).Change(w.Context(), w.user, records.Request{Edits: []records.Edit{{
				Table: "transactions", Action: "update", ID: t.ID, Fields: json.RawMessage(fmt.Sprintf(`{"category_id": %d}`, w.category("food-and-dining")))}}})
			w.ok(err)
			return out.ID
		},
	}
	for name, choose := range ways {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.automatic()
			card := w.newAccount("credit_card")
			zelle := func(amount string, changes ...change) *model.Transaction {
				return w.synced("ZELLE TO ALEX CONF# "+map[bool]string{true: "QWERTYUI", false: "ASDFGHJK"}[amount == "-31"], amount, "TRANSFER_OUT", "TRANSFER_OUT_ACCOUNT_TRANSFER", changes...)
			}
			chosen := zelle("-31", onDay(9))
			old, guessed, predicted, other := zelle("-32", onDay(1)), zelle("-33", filed(w.category("transfer"), service.MethodGuess)),
				zelle("-34", filed(w.category("shopping"), fromAI)), zelle("-35", inAccount(card))
			ruled, none, back := zelle("-36", filed(w.category("travel"), "rule")), zelle("-37", filed(0, "manual")), zelle("37")
			someone := w.synced("ZELLE TO SAM", "-38", "TRANSFER_OUT", "TRANSFER_OUT_ACCOUNT_TRANSFER")
			w.ok(w.db.Model(none).UpdateColumn("category_id", nil).Error)
			lent := zelle("-39", inAccount(w.newAccount("loan")), filed(w.category("transfer"), service.MethodBank))
			receipt := choose(w, chosen)
			w.is("a loan's own", lent, "transfer", service.MethodBank)
			w.is("chosen", chosen, "food-and-dining", "manual")
			for what, txn := range map[string]*model.Transaction{"old": old, "guessed": guessed, "predicted": predicted, "another account": other} {
				w.is(what, txn, "food-and-dining", service.MethodHistory)
			}
			w.is("a rule's", ruled, "travel", "rule")
			w.is("money back", back, "transfer", service.MethodBank)
			w.is("another person", someone, "transfer", service.MethodBank)
			if w.read(none.ID).CategoryID != nil {
				t.Error("left without a category on purpose, and changed")
			}
			// The next one follows too, although the bank says transfer.
			next := zelle("-39")
			w.pass()
			w.is("the next one", next, "food-and-dining", service.MethodHistory)
			w.undo(receipt)
			w.is("undone", chosen, "transfer", service.MethodBank)
			w.is("undone", old, "transfer", service.MethodBank)
			w.is("undone", guessed, "transfer", service.MethodGuess)
			w.is("undone", predicted, "shopping", fromAI)
			// Another choice after the undo counts like the first.
			w.edit(chosen, "gifts-and-donations")
			w.is("chosen again", old, "gifts-and-donations", service.MethodHistory)
		})
	}
}

// Two choices for one merchant mean that it has no one category.
func TestDifferentChoicesDoNotSpread(t *testing.T) {
	w := newWorld(t)
	w.spend("Superstore", "-5", filed(w.category("groceries"), "manual"))
	one, other := w.spend("Superstore", "-6"), w.spend("Superstore", "-7", filed(w.category("groceries"), service.MethodHistory))
	if out := w.edit(one, "shopping"); out.Followed != 0 {
		t.Errorf("%d followed", out.Followed)
	}
	w.is("the rest", other, "groceries", service.MethodHistory)
	// One entry alone is undone by editing it again, so it is not listed as a run.
	var receipts int64
	w.ok(w.db.Model(&model.ChangeReceipt{}).Where("user_id = ?", w.user).Count(&receipts).Error)
	if receipts != 0 {
		t.Errorf("%d receipts", receipts)
	}
}

// The merchant of a payment app is the app, so one person's payments say
// nothing about another's.
func TestAPaymentAppIsNotAMerchant(t *testing.T) {
	w := newWorld(t)
	pay := func(to, amount string) *model.Transaction {
		return w.synced("PAYAPP "+to, amount, "TRANSFER_OUT", "TRANSFER_OUT_ACCOUNT_TRANSFER", func(t *model.Transaction) { t.MerchantName = new("PayApp") })
	}
	alex, again, sam := pay("ALEX", "-5"), pay("ALEX", "-6"), pay("SAM", "-7")
	w.edit(alex, "food-and-dining")
	w.is("the same person", again, "food-and-dining", service.MethodHistory)
	w.is("another person", sam, "transfer", service.MethodBank)
}

// One member's choices never reach another's entries.
func TestChoicesStayWithTheirOwner(t *testing.T) {
	w := newWorld(t)
	w.automatic()
	mine, me := w.spend("Corner Cafe", "-4"), w.user
	w.user = w.newUser(false)
	w.account = w.newAccount("checking")
	theirs := w.spend("Corner Cafe", "-5")
	w.edit(theirs, "food-and-dining")
	w.pass()
	if w.user = me; w.read(mine.ID).CategoryID != nil {
		t.Error("another member's choice was used")
	}
}

type counter struct{ n atomic.Int64 }

func (c *counter) LogMode(logger.LogLevel) logger.Interface { return c }
func (*counter) Info(context.Context, string, ...any)       {}
func (*counter) Warn(context.Context, string, ...any)       {}
func (*counter) Error(context.Context, string, ...any)      {}
func (c *counter) Trace(context.Context, time.Time, func() (string, int64), error) {
	c.n.Add(1)
}

// A bigger ledger takes no more statements.
func TestStatementsDoNotGrowWithTheLedger(t *testing.T) {
	w := newWorld(t)
	savings := w.newAccount("savings")
	plain := w.db
	grow := func(n int) {
		for range n {
			w.synced("TRF", "-500", "TRANSFER_OUT", "TRANSFER_OUT_ACCOUNT_TRANSFER")
			w.synced("TRF", "500", "TRANSFER_IN", "TRANSFER_IN_ACCOUNT_TRANSFER", inAccount(savings))
			w.synced("ZELLE TO ALEX", "-31", "TRANSFER_OUT", "TRANSFER_OUT_ACCOUNT_TRANSFER")
			w.spend("Known", "-1", onDay(2))
		}
	}
	measure := func() (load, follow int64) {
		count := &counter{}
		counted := plain.Session(&gorm.Session{Logger: count})
		w.db, w.svc.db, w.svc.runs = counted, counted, repository.NewClassificationRepository(counted)
		defer func() { w.db, w.svc.db, w.svc.runs = plain, plain, repository.NewClassificationRepository(plain) }()
		b, err := w.svc.load(w.Context(), w.user, nil, true)
		w.ok(err)
		w.ok(w.svc.settle(w.Context(), b))
		load = count.n.Swap(0)
		_, err = service.FollowChoices(w.Context(), counted, w.user, []int64{w.spend("ZELLE TO ALEX", "-31", filed(w.category("shopping"), "manual")).ID})
		w.ok(err)
		return load, count.n.Load()
	}
	w.spend("Known", "-1", filed(w.category("shopping"), "manual"))
	grow(2)
	load, follow := measure()
	grow(10)
	if l, f := measure(); l != load || f != follow {
		t.Errorf("load and save took %d statements, then %d; following took %d, then %d", load, l, follow, f)
	}
}
