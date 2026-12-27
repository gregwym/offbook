package organize

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository/sources"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
	"github.com/gregwym/offbook/backend/internal/service/household"
	"github.com/gregwym/offbook/backend/internal/service/records"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

func TestMain(m *testing.M) { os.Exit(testutil.RunWithTestDB(m)) }

// world is one user's ledger with a scripted model behind it.
type world struct {
	*testing.T
	db      *gorm.DB
	svc     *Service
	user    int64
	account int64
	usd     int64
	target  *service.ResolvedProvider
	model   *fakeModel
	// reviews are the category reviews that were asked for.
	reviews []categorization.CategoryReviewInput
}

// fakeModel answers by merchant name and remembers what it was sent.
type fakeModel struct {
	verdicts map[string]categorization.Verdict
	// hook replaces the scripted answers when set.
	hook   func(call int, asked []categorization.Candidate) ([]categorization.Verdict, error)
	calls  [][]categorization.Candidate
	review []categorization.CategoryReviewSuggestion
	// reviewHook runs before a review is answered and may fail it.
	reviewHook func() error
	seen       *categorization.CategoryReviewInput
	// preferences came with the last request.
	preferences string
	// names answers CSV display-name requests when set.
	nameHook   func(call int, asked []categorization.NameCandidate) ([]categorization.NameVerdict, error)
	nameCalls  [][]categorization.NameCandidate
	namesInUse [][]string
}

func (m *fakeModel) NameCSV(_ context.Context, asked []categorization.NameCandidate, used []string) ([]categorization.NameVerdict, error) {
	m.nameCalls = append(m.nameCalls, asked)
	m.namesInUse = append(m.namesInUse, used)
	if m.nameHook != nil {
		return m.nameHook(len(m.nameCalls), asked)
	}
	return nil, nil
}

func (m *fakeModel) nameQuestions() int {
	n := 0
	for _, c := range m.nameCalls {
		n += len(c)
	}
	return n
}

func (m *fakeModel) Categorize(_ context.Context, asked []categorization.Candidate, _ []categorization.CategoryOption) ([]categorization.Verdict, error) {
	m.calls = append(m.calls, asked)
	if m.hook != nil {
		return m.hook(len(m.calls), asked)
	}
	return m.script(asked), nil
}

func (m *fakeModel) script(asked []categorization.Candidate) []categorization.Verdict {
	var out []categorization.Verdict
	for _, c := range asked {
		if v, ok := m.verdicts[strings.ToUpper(value(c.MerchantName))]; ok {
			v.Ref = c.Ref
			out = append(out, v)
		}
	}
	return out
}

func (m *fakeModel) ReviewCategories(_ context.Context, in categorization.CategoryReviewInput) ([]categorization.CategoryReviewSuggestion, error) {
	m.seen = &in
	if m.reviewHook != nil {
		if err := m.reviewHook(); err != nil {
			return nil, err
		}
	}
	return m.review, nil
}

func (m *fakeModel) questions() int {
	n := 0
	for _, c := range m.calls {
		n += len(c)
	}
	return n
}

func newWorld(t *testing.T) *world {
	db := testutil.OpenTestDB(t)
	w := &world{T: t, db: db, usd: testutil.LookupUSDAssetID(t, db), model: &fakeModel{verdicts: map[string]categorization.Verdict{}},
		target: &service.ResolvedProvider{ConnectionID: 1, Provider: "openai", Model: "test-model"}}
	w.user = w.newUser(true)
	w.account = w.newAccount("checking")
	w.svc = New(db, func(context.Context) (*service.ResolvedProvider, error) { return w.target, nil },
		func(p *service.ResolvedProvider) (categorization.Categorizer, error) {
			w.model.preferences = p.Preferences
			return w.model, nil
		},
		Config{Batch: 10, Threshold: 0.7, DailyCalls: 100})
	w.svc.pause = func(context.Context, time.Duration) {}
	t.Cleanup(func() {
		// Every test starts from the seeded catalog and no running work.
		db.Exec("DELETE FROM classification_runs")
		db.Exec("DELETE FROM csv_display_names")
		db.Exec("DELETE FROM csv_display_name_calls")
		db.Exec("UPDATE transactions SET deleted_at = now()")
		db.Exec("UPDATE categories SET deleted_at = now() WHERE NOT is_system")
	})
	return w
}

func (w *world) ok(err error) {
	w.Helper()
	if err != nil {
		w.Fatal(err)
	}
}

func (w *world) newUser(admin bool) int64 {
	w.Helper()
	u := model.User{Email: fmt.Sprintf("organize-%d@example.test", time.Now().UnixNano()), PasswordHash: "x", IsAdmin: admin,
		LastScope: model.ScopePersonal, DefaultScope: model.ScopePersonal, PrimaryCurrencyAssetID: w.usd}
	w.ok(w.db.Create(&u).Error)
	return u.ID
}

func (w *world) newAccount(kind string) int64 {
	w.Helper()
	a := model.Account{UserID: w.user, Name: "Synthetic " + kind, InstitutionSlug: "generic", AccountType: kind, PrimaryQuoteAssetID: w.usd, IsActive: true}
	w.ok(w.db.Create(&a).Error)
	return a.ID
}

func (w *world) hide(account int64, hidden bool) {
	w.Helper()
	w.ok(w.db.Exec("UPDATE accounts SET is_active = ? WHERE id = ?", !hidden, account).Error)
}

type change func(*model.Transaction)

func onDay(day int) change {
	return func(t *model.Transaction) { t.TransactionDate = time.Date(2026, 6, day, 0, 0, 0, 0, time.UTC) }
}
func described(s string) change { return func(t *model.Transaction) { t.Description = &s } }
func inAccount(id int64) change { return func(t *model.Transaction) { t.AccountID = id } }
func filed(category int64, method string) change {
	return func(t *model.Transaction) {
		if t.CategorizationMethod = &method; category != 0 {
			t.CategoryID = &category
		}
	}
}

func (w *world) spend(merchant, amount string, changes ...change) *model.Transaction {
	w.Helper()
	t := &model.Transaction{UserID: w.user, AccountID: w.account, AssetID: w.usd, Kind: model.KindFlow, Source: "manual",
		Amount: decimal.RequireFromString(amount), TransactionDate: time.Now().UTC().Truncate(24 * time.Hour)}
	if merchant != "" {
		t.MerchantName = &merchant
	}
	for _, c := range changes {
		c(t)
	}
	w.ok(w.db.Create(t).Error)
	return t
}

// bank attaches what the bank reported about a transaction.
func (w *world) bank(t *model.Transaction, product string, payload map[string]any) *model.Transaction {
	w.Helper()
	item := model.PlaidItem{UserID: w.user, PlaidItemID: fmt.Sprintf("item-%d", t.ID), AccessTokenEnc: []byte("x"), Status: "active", LastSyncStatus: "ok"}
	w.ok(w.db.Create(&item).Error)
	raw, err := json.Marshal(payload)
	w.ok(err)
	event := "added"
	if product == "investment" {
		event = "investment"
	}
	w.ok(sources.New(w.db).Save(w.Context(), &model.SourceRecord{
		Source: model.SourcePlaid, UserID: w.user, PlaidItemID: &item.ID, AccountID: &t.AccountID, TransactionID: &t.ID, SourceKey: fmt.Sprintf("p-%d", t.ID),
		Product: product, Event: event, Outcome: "booked", FirstSeenAt: time.Now(), LastSeenAt: time.Now(),
	}, sources.Saved{Payload: string(raw)}))
	w.ok(w.db.Model(t).UpdateColumn("source", "plaid").Error)
	return t
}

func says(primary, detailed, confidence string) map[string]any {
	return map[string]any{"personal_finance_category": map[string]any{"primary": primary, "detailed": detailed, "confidence_level": confidence}}
}

func (w *world) category(slug string) int64 {
	w.Helper()
	var c model.Category
	w.ok(w.db.Where("slug = ?", slug).First(&c).Error)
	return c.ID
}

func (w *world) read(id int64) model.Transaction {
	w.Helper()
	var t model.Transaction
	w.ok(w.db.First(&t, id).Error)
	return t
}

func (w *world) view() *View {
	w.Helper()
	v, err := w.svc.View(w.Context(), w.user)
	w.ok(err)
	return v
}

// group finds the group that holds a transaction.
func (w *world) group(t *model.Transaction) Group {
	w.Helper()
	for _, g := range w.view().Groups {
		for _, row := range g.Transactions {
			if row.ID == t.ID {
				return g
			}
		}
	}
	w.Fatalf("transaction %d is in no group", t.ID)
	return Group{}
}

// run starts the owner's run and works until nothing is left.
func (w *world) run(everything bool) *model.ClassificationRun {
	w.Helper()
	_, err := w.svc.Start(w.Context(), w.user, everything)
	w.ok(err)
	return w.pass()
}

func (w *world) pass() *model.ClassificationRun {
	w.Helper()
	w.ok(w.svc.Pass(w.Context()))
	run, err := w.svc.Progress(w.Context(), w.user)
	w.ok(err)
	return run
}

func (w *world) apply(decisions ...Decision) *Applied {
	w.Helper()
	out, err := w.svc.Apply(w.Context(), w.user, decisions)
	w.ok(err)
	return out
}

func (w *world) undo(receipt int64) {
	w.Helper()
	_, err := records.New(w.db, household.NewService(w.db, "").Book).Undo(w.Context(), w.user, receipt, false)
	w.ok(err)
}
