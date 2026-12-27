// Package organize suggests categories and applies the owner's decisions
// (ADR 0043). Automatic and owner-started classification share everything
// here: how transactions group into questions, how a question is decided from
// rules, earlier choices, bank evidence and the model, and how an answer is
// saved. They differ in what starts them and in who applies the result.
package organize

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

// Config is what an instance sets through its environment.
type Config struct {
	// Batch is how many questions one request carries.
	Batch int
	// Threshold is the confidence from which a suggestion starts selected or
	// is applied unattended.
	Threshold float64
	// DailyCalls caps the requests automatic runs make per UTC day.
	DailyCalls int
}

type Service struct {
	db      *gorm.DB
	runs    repository.ClassificationRepository
	reviews repository.SuggestionRepository
	target  service.TargetSource
	factory service.CategorizerFactory
	Config

	now   func() time.Time
	pause func(context.Context, time.Duration)
}

func New(db *gorm.DB, target service.TargetSource, factory service.CategorizerFactory, cfg Config) *Service {
	return &Service{
		db: db, runs: repository.NewClassificationRepository(db), reviews: repository.NewSuggestionRepository(db), target: target, factory: factory, Config: cfg,
		now: time.Now, pause: sleep,
	}
}

// within is the service inside a database transaction.
func (s *Service) within(tx *gorm.DB) *Service {
	in := *s
	in.db, in.runs, in.reviews = tx, repository.NewClassificationRepository(tx), repository.NewSuggestionRepository(tx)
	return &in
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

// Transaction is one entry of a group. A trade shows its cash side once.
type Transaction struct {
	ID   int64  `json:"id"`
	Date string `json:"date"`
	Name string `json:"name"`
	// BankDescription is the bank's own text, also when the name is the same.
	BankDescription string `json:"bank_description"`
	Amount          string `json:"amount"`
	Currency        string `json:"currency"`
	AccountID       int64  `json:"account_id"`
	CategoryID      *int64 `json:"category_id"`
	// Unsettled transactions have no category, or one nobody is sure of. The
	// others are here because the model disagrees with theirs.
	Unsettled bool `json:"unsettled,omitempty"`
}

// Suggestion is an existing category or a new one to create.
type Suggestion struct {
	CategoryID int64        `json:"category_id,omitempty"`
	New        *NewCategory `json:"new,omitempty"`
}

// NewCategory names a missing category under an existing or a new top-level
// category.
type NewCategory struct {
	Name       string `json:"name"`
	ParentID   *int64 `json:"parent_id,omitempty"`
	ParentName string `json:"parent_name,omitempty"`
}

// Group is one decision for the owner.
type Group struct {
	Key       string `json:"key"`
	Merchant  string `json:"merchant"`
	Direction string `json:"direction"`
	FromID    int64  `json:"from_id"`
	// FromMixed marks a group whose transactions have different categories
	// now.
	FromMixed  bool        `json:"from_mixed,omitempty"`
	Suggestion *Suggestion `json:"suggestion,omitempty"`
	// Source is where the suggestion comes from: current, rule, history,
	// bank or ai.
	Source     string  `json:"source,omitempty"`
	Reason     string  `json:"reason,omitempty"`
	Confidence float64 `json:"confidence,omitempty"`
	// Ready suggestions start selected.
	Ready bool `json:"ready"`
	// Conflict marks a merchant with several different suggestions.
	Conflict bool `json:"conflict,omitempty"`
	// Pending groups still wait for the model.
	Pending      bool          `json:"pending,omitempty"`
	Transactions []Transaction `json:"transactions"`
}

// Option is a category the owner can choose.
type Option struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	ParentID  *int64 `json:"parent_id,omitempty"`
	CanParent bool   `json:"can_parent"`
	// Budget is the active budget that counts this category, if any.
	Budget string `json:"budget"`
}

// View is everything Organize shows.
type View struct {
	Groups  []Group  `json:"groups"`
	Options []Option `json:"options"`
	// Unsettled is how many transactions still need the owner.
	Unsettled int `json:"unsettled"`
	// Pending is how many questions the model has not answered.
	Pending int    `json:"pending"`
	Model   string `json:"model,omitempty"`
	// Preferences are the owner's own classification rules; Rules are the
	// fixed ones every request starts with.
	Preferences string                   `json:"preferences"`
	Rules       string                   `json:"rules"`
	Run         *model.ClassificationRun `json:"run"`
	Suggestions []Improvement            `json:"suggestions,omitempty"`
}

// View builds the current decisions. It never writes and never asks the
// model.
func (s *Service) View(ctx context.Context, uid int64) (*View, error) {
	run, err := s.runs.OwnerRun(ctx, uid)
	if err != nil {
		return nil, err
	}
	b, err := s.load(ctx, uid, run, nil)
	if err != nil {
		return nil, err
	}
	out := &View{
		Groups: b.display(), Unsettled: b.unsettled, Pending: len(b.pending()),
		Preferences: b.preferences, Rules: categorization.SystemPrompt(""), Run: run,
	}
	if b.target != nil {
		if run != nil {
			// The run counted these when it last asked, and an account may have
			// been hidden since.
			run.Remaining, run.Failed = out.Pending, b.failed()
		}
		out.Model = b.target.Provider + " / " + b.target.Model
	}
	budgets, err := s.budgets(ctx, b)
	if err != nil {
		return nil, err
	}
	for _, c := range b.cats.order {
		out.Options = append(out.Options, Option{
			ID: c.ID, Name: c.Name, ParentID: c.ParentID, CanParent: b.cats.canParent(c.ID), Budget: budgets.of(c),
		})
	}
	out.Suggestions, err = s.improvements(ctx, b)
	return out, err
}

// budgeted are the names of the categories with an active budget.
type budgeted map[int64]string

func (s *Service) budgets(ctx context.Context, b *book) (budgeted, error) {
	list, err := repository.NewBudgetRepository(s.db).List(ctx, repository.UserOwner(b.uid))
	if err != nil {
		return nil, err
	}
	out := budgeted{}
	for _, v := range list {
		if v.IsActive {
			out[v.CategoryID] = b.cats.byID[v.CategoryID].Name
		}
	}
	return out, nil
}

// of names the budget that counts a category: its own, or that of the
// category above it.
func (v budgeted) of(c model.Category) string {
	return cmp.Or(v[c.ID], v[value(c.ParentID)])
}

func (s *Service) preferences(ctx context.Context, uid int64) (string, error) {
	saved, err := service.NewUserSettingsService(repository.NewUserSettingsRepository(s.db)).Get(ctx, uid)
	if err != nil {
		return "", err
	}
	return saved.ClassificationPreferences, nil
}

func value[T any](v *T) (zero T) {
	if v != nil {
		return *v
	}
	return zero
}

func digest(fields ...any) string {
	data, _ := json.Marshal(fields)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func squash(s string) string { return strings.Join(strings.Fields(s), " ") }
