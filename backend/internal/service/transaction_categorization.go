package service

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

type CategorizerFactory func(*ResolvedProvider) (categorization.Categorizer, error)

func (s *CategorizationRuleService) WithPatterns(settings *UserSettingsService, factory CategorizerFactory, batch int) *CategorizationRuleService {
	s.settings = settings
	s.factory = factory
	s.batchSize = batch
	return s
}

// WithGlobalPatterns is the #960 wiring: categorization reads the one global
// use-case row (and only that row) instead of per-user provider settings.
func (s *CategorizationRuleService) WithGlobalPatterns(settings *GlobalAISettingsService, factory CategorizerFactory, batch int) *CategorizationRuleService {
	s.globalSettings = settings
	s.settings = nil
	s.factory = factory
	s.batchSize = batch
	return s
}

var ErrPatternChanged = errors.New("patterns changed; preview again")

// OrganizeSelectionError refuses an invalid Organize request without treating
// it as a stale preview. The message names the group and reason in English,
// without transaction details.
type OrganizeSelectionError struct {
	Group  string
	Reason string
}

func (e *OrganizeSelectionError) Error() string {
	return fmt.Sprintf("group %q: %s", e.Group, e.Reason)
}

func selectionInvalid(g *pattern, reason string) error {
	label := strings.TrimSpace(g.Merchant)
	if label == "" || strings.HasPrefix(label, "Unidentified #") {
		label = "unidentified " + g.Direction + " group"
	}
	return &OrganizeSelectionError{Group: label, Reason: reason}
}

// logPatternChanged records why a request still needs a fresh preview without
// logging transaction details, keys, or amounts.
func logPatternChanged(uid int64, check string, fields ...any) {
	parts := make([]string, 0, len(fields)/2)
	for i := 0; i+1 < len(fields); i += 2 {
		parts = append(parts, fmt.Sprintf("%s=%v", fields[i], fields[i+1]))
	}
	line := fmt.Sprintf("categorization: pattern changed user=%d check=%s", uid, check)
	if len(parts) > 0 {
		line += " " + strings.Join(parts, " ")
	}
	log.Print(line)
}

var ErrAnalysisBusy = errors.New("analysis already running")
var ErrAnalysisSave = errors.New("could not save analysis")
var errAnalysisBudget = errors.New("analysis budget exhausted")

// Only these fixed classifications cross the provider boundary.
type AnalysisFailure string

func (e AnalysisFailure) Error() string { return string(e) }

const (
	AnalysisDenied      AnalysisFailure = "ANALYSIS_DENIED"
	AnalysisRejected    AnalysisFailure = "ANALYSIS_REJECTED"
	AnalysisLimited     AnalysisFailure = "ANALYSIS_LIMITED"
	AnalysisQuota       AnalysisFailure = "ANALYSIS_QUOTA"
	AnalysisTimeout     AnalysisFailure = "ANALYSIS_TIMEOUT"
	AnalysisTruncated   AnalysisFailure = "ANALYSIS_TRUNCATED"
	AnalysisInvalid     AnalysisFailure = "ANALYSIS_INVALID"
	AnalysisUnavailable AnalysisFailure = "ANALYSIS_UNAVAILABLE"
)

// The scheduler and the HTTP router have separate service instances.
// Claim the user before reading the cache so overlapping calls cannot both miss.
var activeAnalyses sync.Map

type PatternCategory struct {
	Name       string `json:"name"`
	ParentID   *int64 `json:"parent_id,omitempty"`
	ParentName string `json:"parent_name,omitempty"`
}

type PatternRequest struct {
	ClassificationPrompt string                     `json:"classification_prompt,omitempty"`
	Creates              map[string]PatternCategory `json:"creates"`
	AnalysisKey          string                     `json:"analysis_key"`
	Analyze              bool                       `json:"analyze"`
	Choices              map[string]int64           `json:"choices"`
	Selected             []string                   `json:"selected"`
	// Reanalyze asks the model again about every analyzable merchant,
	// including categories the owner set (#954). Since is the start of that
	// pass: verdicts saved before it are stale. The server sets it on the
	// first preview; the client sends it back on every later call.
	Reanalyze bool       `json:"reanalyze"`
	Since     *time.Time `json:"since"`
	// Deferred lists analysis tasks whose batch already came back unusable
	// in this client run. They stay pending; the server sends other work
	// first so one bad reply cannot stall the rest of the analysis.
	Deferred []string `json:"deferred"`
}

type PatternGroup struct {
	CanKeep   bool   `json:"can_keep,omitempty"`
	Purpose   string `json:"purpose,omitempty"`
	Key       string `json:"key"`
	Merchant  string `json:"merchant"`
	Direction string `json:"direction"`
	Source    string `json:"source"`
	AccountID int64  `json:"account_id"`
	Sample    string `json:"sample"`
	Count     int    `json:"count"`
	// Rows still awaiting review, which applying the group settles.
	Unreviewed      int             `json:"unreviewed"`
	From            string          `json:"from"`
	To              string          `json:"to"`
	Parent          string          `json:"parent,omitempty"`
	ParentNew       bool            `json:"parent_new,omitempty"`
	Create          bool            `json:"create,omitempty"`
	Reason          string          `json:"reason"`
	Evidence        string          `json:"evidence,omitempty"`
	Reliable        bool            `json:"reliable,omitempty"`
	Review          bool            `json:"review"`
	ReviewOnly      bool            `json:"review_only,omitempty"`
	Status          string          `json:"status,omitempty"`
	NoSuggestion    bool            `json:"no_suggestion,omitempty"`
	Pending         bool            `json:"pending,omitempty"`
	Limitation      string          `json:"limitation,omitempty"`
	FromID          int64           `json:"from_id"`
	ChangesCategory bool            `json:"changes_category"`
	ChangesTags     bool            `json:"changes_tags"`
	MarksReviewed   bool            `json:"marks_reviewed"`
	Amount          decimal.Decimal `json:"amount"`
	Symbol          string          `json:"symbol"`
	BudgetFrom      string          `json:"budget_from"`
	BudgetTo        string          `json:"budget_to"`
}
type patternRow struct {
	before, after model.Transaction
	changedRule   bool
	src           repository.BankCategory
	pairKey       string
	fixed         bool
	// ordinaryTrade marks a reviewed or unreviewed uncategorized trade leg
	// considered by ordinary Organize for a display group.
	ordinaryTrade bool
}
type pattern struct {
	evidenceOnly bool
	// The owner dismissed this snapshot earlier. It stays visible but never
	// starts selected.
	skipped bool
	PatternGroup
	rows                                       []patternRow
	candidate                                  categorization.Candidate
	cacheKey, skipKey                          string
	bank                                       repository.BankCategory
	mapped                                     int64
	bankDetail                                 string
	verdict                                    *categorization.Verdict
	fixed, mixed, eligible, conflictingChoices bool
	// exactHistory means the owner has one valid manual category for this
	// row's exact non-empty bank purpose, account, asset, direction and merchant.
	exactHistory bool
	// Only a trusted bank mapping settled this group, and it could be analyzed.
	bankOnly bool
	parentID *int64
	// historySig binds a repeat-history suggestion to the exact prior rows.
	historySig string
	// reopenUncategorized marks ordinary posted expenses that were reviewed
	// but never received a category or manual choice. The organizer offers
	// them a category decision or suggestion without new model requests.
	reopenUncategorized bool
	// reviewedWhilePending marks an ordinary posted bank-default expense whose
	// review happened before its first linked posting while exact same-purpose
	// manual history predates it. Explicit organizer decisions still win.
	reviewedWhilePending bool
	// Investment activity uses BankCategories Kind/Subtype evidence; paired
	// trade legs are one proposal and can carry a report limitation.
	isInvestment, investmentPair bool
	newParent                    string
	proposalConflict             bool
	proposalConflictNames        []string
}
type repeatHistoryEntry struct {
	id       int64
	date     string
	category int64
}

// analysisTask is one model request unit. Display groups stay separate
// (reviewed:, posted:, ordinary), while groups that share one inference
// purpose and the same model input except the row count are sent once with
// the combined count of participating rows. The saved verdict is then reused
// by each display group under the same cache key.
type analysisTask struct {
	cacheKey  string
	candidate categorization.Candidate
	// representativeID anchors a persisted manual queue row to a live ledger
	// row of the participant group. It is never sent to the model.
	representativeID        int64
	representativeUpdatedAt time.Time
}

// id identifies a pending task to the client without exposing its key.
func (t *analysisTask) id() string { return digest(t.cacheKey) }

type patternBook struct {
	prompt, namespace  string
	daily              bool
	includePredictions bool
	ctx                context.Context
	db                 *gorm.DB
	uid                int64
	accountCache       map[int64]classificationAccount
	historyCache       map[int64]accountHistorySnapshot
	bankCache          *bankCategoryCache
	groups             []*pattern
	pending            []*analysisTask
	cats               map[int64]model.Category
	slugs              map[string]int64
	options            []categorization.CategoryOption
	// The owner can also choose Transfer. The model cannot.
	picks   []categorization.CategoryOption
	cache   map[string]model.AICategorizationVerdict
	config  *model.UserSettings
	budgets map[int64]bool
	// since is set during a re-analysis (#954).
	since            *time.Time
	targetConnection int64
	targetRevision   int64
	globalTarget     bool
	globalEffort     string
	officialTarget   bool
	// repeatHistory holds reviewed ordinary expenses from the same scan,
	// keyed like owner choices. Explicit organizer previews only.
	repeatHistory map[merchantKey][]repeatHistoryEntry
	// history is a small, deduplicated summary of prior manual choices.
	history map[string]map[string]int
	// discardedRound advances previews past an abandoned round so an old tab
	// cannot start another paid pass with its stale confirmation.
	discardedRound int64
	// reviewIDs is the Needs review set (ReviewRows). Only these rows count
	// toward PatternGroup.Unreviewed.
	reviewIDs map[int64]bool
}

func digest(fields ...any) string {
	data, _ := json.Marshal(fields)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}
func value[T any](v *T) (zero T) {
	if v != nil {
		return *v
	}
	return zero
}
func (b *patternBook) budget(id int64) string {
	if !b.budgets[id] {
		id = value(b.cats[id].ParentID)
	}
	if b.budgets[id] {
		return b.cats[id].Name
	}
	return "No active budget"
}

func (s *CategorizationRuleService) patterns(ctx context.Context, uid int64, daily bool, since *time.Time, res *ApplyResult) (*patternBook, error) {
	b := &patternBook{prompt: res.ClassificationPrompt, daily: daily, ctx: ctx, db: s.db, uid: uid,
		accountCache: map[int64]classificationAccount{}, historyCache: map[int64]accountHistorySnapshot{},
		bankCache: newBankCategoryCache(ctx, s.db, uid),
		cats:      map[int64]model.Category{0: {Name: "Uncategorized"}}, slugs: map[string]int64{}, budgets: map[int64]bool{}, since: since, officialTarget: true}
	var settings *model.UserSettings
	var err error
	if s.globalSettings != nil {
		var p *ResolvedProvider
		p, err = s.globalSettings.ResolveCategorizationForUser(ctx, uid)
		if err != nil {
			return nil, err
		}
		if p != nil {
			sinceGlobal := p.Since
			if sinceGlobal == nil {
				return nil, ErrCategorizationSettings
			}
			modelID, endpoint := p.Model, p.Endpoint
			effort := categorization.EffortNone
			if p.Effort != "" {
				effort = p.Effort
			}
			settings = &model.UserSettings{
				UserID:            uid,
				PreferredProvider: p.Provider,
				PreferredModel:    &modelID,
				APIEndpoint:       &endpoint,
				ReasoningEffort:   effort,
				AutoCategorize:    true,
				CategorizeSince:   sinceGlobal,
				APITokenEnc:       []byte{1},
			}
			b.targetConnection, b.targetRevision = p.ConnectionID, p.Revision
			b.globalTarget, b.globalEffort = true, p.Effort
			b.config = settings
			res.Model = p.Provider + " / " + p.Model
		} else if daily {
			return b, nil
		}
	} else {
		var err error
		settings, err = repository.NewUserSettingsRepository(s.db).Get(ctx, uid)
		if err != nil && !errors.Is(err, repository.ErrNotFound) {
			return nil, err
		}
		if settings != nil && settings.AutoCategorize && settings.CategorizeSince != nil && settings.PreferredModel != nil && len(settings.APITokenEnc) > 0 && (settings.PreferredProvider == "claude" || settings.PreferredProvider == "openai" || settings.PreferredProvider == "ollama") {
			b.config = settings
			res.Model = settings.PreferredProvider + " / " + *settings.PreferredModel
		} else if daily {
			return b, nil
		}
	}
	if b.config != nil {
		b.officialTarget = officialModelPriceTarget(b.config.PreferredProvider, value(b.config.APIEndpoint))
	}
	b.cache, err = repository.PatternVerdicts(ctx, s.db, uid)
	if err != nil {
		return nil, err
	}
	if !daily && s.db != nil {
		if err := s.db.WithContext(ctx).Raw(`
			SELECT COALESCE(MAX(id), 0) FROM classification_analysis_jobs
			WHERE user_id = ? AND state = 'discarded'`, uid).Scan(&b.discardedRound).Error; err != nil {
			return nil, err
		}
		reviewRows, err := repository.ReviewRows(ctx, s.db, uid)
		if err != nil {
			return nil, err
		}
		b.reviewIDs = make(map[int64]bool, len(reviewRows))
		for i := range reviewRows {
			b.reviewIDs[reviewRows[i].ID] = true
		}
	}
	if b.prompt != "" {
		b.namespace = "draft:" + digest(b.prompt)[:24] + ":"
	}
	for k := range b.cache {
		key := strings.TrimPrefix(k, "skip:")
		if (b.namespace != "" && !strings.HasPrefix(key, b.namespace)) || (b.namespace == "" && strings.HasPrefix(key, "draft:")) {
			delete(b.cache, k)
		}
	}
	// A legacy empty refusal (no category, new-category name or reason) is not
	// an analyzed result: treat it as never analyzed so the group re-enters
	// pending analysis. New refusals always keep a reason.
	for k, cached := range b.cache {
		if strings.HasPrefix(k, "skip:") || cached.CategoryID != 0 {
			continue
		}
		if cached.Pattern == nil || strings.TrimSpace(*cached.Pattern) == "" {
			delete(b.cache, k)
			continue
		}
		var verdict categorization.Verdict
		if json.Unmarshal([]byte(*cached.Pattern), &verdict) != nil {
			continue
		}
		if !verdict.HasUsableContent() {
			delete(b.cache, k)
		}
	}
	if since != nil {
		for k, v := range b.cache {
			if !strings.HasPrefix(k, "skip:") && v.UpdatedAt.Before(*since) {
				delete(b.cache, k)
			}
		}
	}
	cats, err := s.catRepo.List(ctx, uid)
	if err != nil {
		return nil, err
	}
	for _, c := range cats {
		if c.IsReconciliationCategory() {
			continue
		}
		b.cats[c.ID] = c
		b.slugs[c.Slug] = c.ID
	}
	budgets, err := repository.NewBudgetRepository(s.db).List(ctx, repository.UserOwner(uid))
	if err != nil {
		return nil, err
	}
	for _, v := range budgets {
		if v.IsActive {
			b.budgets[v.CategoryID] = true
		}
	}
	mappings, err := repository.NewPlaidCategoryMapRepository(s.db).LoadAll(ctx)
	if err != nil {
		return nil, err
	}
	mapped := map[string]int64{}
	details := map[int64]int{}
	for _, m := range mappings {
		mapped[m.PlaidPrimary+"|"+m.PlaidDetailed] = m.CategoryID
		if !strings.HasPrefix(m.PlaidDetailed, m.PlaidPrimary+"_OTHER_") {
			details[m.CategoryID]++
		}
	}
	stored, err := s.repo.List(ctx, uid)
	if err != nil {
		return nil, err
	}
	rules := categorization.Compile(stored)
	o, err := loadOrganizer(ctx, s.db, uid, b.bankCache)
	if err != nil {
		return nil, err
	}
	var settled, reviewOnlyAcknowledged map[int64]bool
	if !daily {
		settled, err = repository.ReviewedInOrganization(ctx, s.db, uid)
		if err != nil {
			return nil, err
		}
		reviewOnlyAcknowledged, err = repository.ReviewOnlyAcknowledged(ctx, s.db, uid)
		if err != nil {
			return nil, err
		}
	}
	counts := map[int64]int{}
	purposes := map[merchantKey]map[string]bool{}
	byKey := map[string]*pattern{}
	symbols := map[int64]string{}
	scope := repository.CategorizationScopeOrganize
	if daily {
		scope = repository.CategorizationScopeAIEligible
	}
	var after int64
	for {
		rows, err := s.txRepo.ListForCategorizationScope(ctx, uid, scope, after, 1000)
		if err != nil {
			return nil, err
		}
		if len(rows) == 0 {
			break
		}
		after = rows[len(rows)-1].ID
		var ids []int64
		for i := range rows {
			if rows[i].Source == "plaid" {
				ids = append(ids, rows[i].ID)
			}
		}
		bank, err := b.bankCache.load(ids)
		if err != nil {
			return nil, err
		}
		var postingEvidence map[int64]repository.BankPostingEvidence
		var retainedReview map[int64]bool
		if !daily {
			var postingCandidates []int64
			for i := range rows {
				r := &rows[i]
				if r.Source == "plaid" && r.ReviewedAt != nil && !r.Pending && r.CategoryID != nil && value(r.CategorizationMethod) == "plaid_default" {
					postingCandidates = append(postingCandidates, r.ID)
				}
			}
			if len(postingCandidates) > 0 {
				postingEvidence, err = repository.PendingPostingEvidence(ctx, s.db, uid, postingCandidates)
				if err != nil {
					return nil, err
				}
				if len(postingEvidence) > 0 {
					retainedReview, err = repository.OrganizerRetainedReview(ctx, s.db, uid, postingCandidates)
					if err != nil {
						return nil, err
					}
				}
			}
		}
		pairRoots := pairRootsForRows(rows)
		for i := range rows {
			t := &rows[i]
			if daily && (t.CreatedAt.Before(*settings.CategorizeSince) || t.TransactionDate.Format("2006-01-02") < settings.CategorizeSince.UTC().Format("2006-01-02")) {
				continue
			}
			src := bank[t.ID]
			if t.Kind == model.KindTradeLeg && (src.Product != "investment" || src.Kind == "" && src.Subtype == "" && src.Primary == "" && src.Detailed == "") {
				continue
			}
			res.Scanned++
			cat := value(t.CategoryID)
			// The scope returns Transfer rows only while unreviewed. Their
			// category already keeps them out of reports, so reviewing them
			// keeps it, whatever matched the amount (ADR 0036).
			filed := b.transfer(cat)
			m := mapped[src.Primary+"|"+src.Detailed]
			if src.Product == "investment" {
				if daily {
					continue
				}
				m = b.slugs[investmentCategory(src.Subtype, t.Amount.IsNegative())]
			}
			isInv := !daily && src.Product == "investment"
			isInvTrade := isInv && t.Kind == model.KindTradeLeg
			reopenInvestment := !daily && reviewedInvestmentUncategorized(t, src)
			transfer := filed || bankTransfer(src.Primary, src.Detailed) || strings.EqualFold(src.Kind, "transfer") || strings.EqualFold(src.Subtype, "transfer") || b.cats[m].Slug == "transfer"
			if (since != nil || reopenInvestment) && isInv && t.Kind == model.KindFlow && !filed && !t.IsTransfer && t.TransferPairID == nil && strings.EqualFold(src.Kind, "transfer") && strings.EqualFold(src.Subtype, "transfer") {
				transfer = false
			}
			pendingName := strings.TrimSpace(value(t.MerchantName)) != "" || transactionClassificationName(t) != ""
			if t.Pending && !daily && (b.config == nil || t.Kind != model.KindFlow || cat != 0 || value(t.CategorizationMethod) != "" || !pendingName) {
				continue
			}
			if filed {
				m = cat
			} else if transfer {
				m = b.slugs["transfer"]
			}
			if src.Primary == "INCOME" && t.Amount.IsNegative() {
				m = 0
			}
			if !daily {
				b.recordRepeatHistory(t, src, cat, transfer)
			}
			key := choiceKey(t, "")
			txName := transactionClassificationName(t)
			if key.name == "" && !daily && txName != "" {
				key.name = strings.ToUpper(txName)
			}
			if !daily && t.ReviewedAt != nil && cat != 0 && b.cats[cat].ID != 0 &&
				(manualCategory(t) || value(t.CategorizationMethod) == "history" || value(t.CategorizationMethod) == "manual") {
				hk := categorization.NormalizeMerchantKey(t.MerchantName, t.DescriptionClean)
				if hk == "" {
					hk = strings.ToUpper(txName)
				}
				b.recordHistory(hk, b.cats[cat].Name)
			}
			manual := manualCategory(t)
			if manual {
				res.SkippedManual++
			}
			next, changedRule := o.local(rules, t, src.Detailed)
			ruled := value(next.CategorizationMethod) == "rule"
			if filed || manual && !daily {
				// The owner's own category, or a Transfer row, only needs
				// the review settled.
				next, changedRule = *t, false
				categorization.Decision{MarkReviewed: true}.SetActions(&next)
			} else if !manual && !ruled && transfer {
				next = *t
				if src.SecurityMovement {
					categorization.Decision{MarkReviewed: true}.SetActions(&next)
				} else if m != 0 {
					setCategory(&next, m, "plaid_default")
				}
			}
			if b.cats[value(next.CategoryID)].Slug == "transfer" && !transfer {
				continue
			}
			if !transfer {
				counts[cat]++
			}
			choice := o.choices[choiceKey(t, src.Detailed)]
			// An applied verdict without competing bank evidence is settled.
			// Analyzing its new state again would repeat a paid request.
			corroborated := value(t.CategorizationMethod) == "ai" && t.ReviewedAt != nil && cat != 0 && (m == 0 || cat == m)
			fixed := manual || ruled || transfer || choice.count > 0 || corroborated
			// An investment cash type is the institution's own statement.
			bankOnly := false
			if !fixed && m != 0 && (trusted(src.Confidence) || src.Product == "investment") {
				setCategory(&next, m, "plaid_default")
				fixed, bankOnly = true, true
			}
			if key.name != "" && !transfer {
				if purposes[key] == nil {
					purposes[key] = map[string]bool{}
				}
				if src.Detailed != "" {
					purposes[key][src.Detailed] = true
				}
			}
			if daily {
				next.Tags, next.AutoTags = t.Tags, t.AutoTags
			}
			if daily && fixed {
				continue
			}
			name := key.name
			if name == "" {
				name = fmt.Sprintf("Unidentified #%d", t.ID)
			}
			direction := categorization.AmountSignCredit
			if key.debit {
				direction = categorization.AmountSignDebit
			}
			reviewedWhilePending := false
			if !daily && t.Source == "plaid" && t.ReviewedAt != nil && !manual && m != 0 && t.CategoryID != nil && *t.CategoryID == m &&
				value(t.CategorizationMethod) == "plaid_default" && !retainedReview[t.ID] && !settled[t.ID] &&
				b.ordinaryPostedExpenseShape(t, src, cat, value(next.CategoryID)) {
				if ev, ok := postingEvidence[t.ID]; ok && !ev.FirstPending.IsZero() && !ev.FirstPosted.IsZero() &&
					!t.ReviewedAt.Before(ev.FirstPending) && t.ReviewedAt.Before(ev.FirstPosted) {
					reviewedWhilePending = true
				}
			}
			// Keeping the category settles this decision, not the bank evidence.
			// Reuse its pre-review verdict, but keep it out of any new request.
			// A re-analysis reopens settled decisions as suggestions.
			evidenceOnly := since == nil && settled[t.ID] && !changedRule && slices.Equal(t.Tags, next.Tags)
			reopen := !daily && (reviewOnlyAcknowledged[t.ID] && reviewedUncategorized(t, src) || reopenInvestment)
			var purpose, groupKey, pairKey string
			ordinaryTrade := false
			if isInvTrade {
				pairKey = investmentPairKey(t, pairRoots)
				ordinaryTrade = !daily && since == nil && uncategorizedInvestmentTrade(t, src)
				invName := txName
				if invName == "" {
					invName = name
				}
				purpose = digest("investment", pairKey, t.AccountID, t.Source, src.Product, src.Kind, src.Subtype, src.Primary, src.Detailed,
					invName, cat, value(t.CategorizationMethod), value(next.CategoryID), value(t.CategorizationRuleID), fixed)
				groupKey = "investment:" + pairKey
				// A reviewed but uncategorized trade pair stays visible in
				// ordinary Organize for an explicit choice, counted once and
				// never added to a paid analysis batch. Full re-analysis keeps
				// its existing proposal flow.
				if since != nil {
					reopen = false
				}
				evidenceOnly, reviewedWhilePending = false, false
			} else {
				purpose = digest(t.Source, t.AccountID, t.AssetID, direction, name, classificationPurposeName(t), cat, src,
					value(t.CategorizationMethod), value(next.CategoryID), value(t.CategorizationRuleID),
					t.MerchantName != nil, t.ReviewedAt != nil && !evidenceOnly, fixed, !slices.Equal(t.Tags, next.Tags))
				groupKey = purpose
				if reopen {
					groupKey = "posted:" + purpose
				} else if evidenceOnly {
					groupKey = "settled:" + purpose
				} else if reviewedWhilePending {
					groupKey = "reviewed:" + purpose
				}
			}
			g := byKey[groupKey]
			if g == nil {
				if symbols[t.AssetID] == "" {
					a, err := repository.NewAssetRepository(s.db).GetByID(ctx, t.AssetID)
					if err != nil {
						return nil, err
					}
					symbols[t.AssetID] = a.Symbol
				}
				g = &pattern{
					PatternGroup: PatternGroup{
						Merchant: name, Direction: direction, AccountID: t.AccountID, Source: t.Source,
						Symbol: symbols[t.AssetID], From: b.cats[cat].Name,
						Evidence: strings.TrimSpace(src.Detailed + " " + src.Confidence + " " + src.Kind + " " + src.Subtype),
					},
					mapped: m, bank: src, fixed: fixed, conflictingChoices: choice.count > 0 && choice.category == 0,
					exactHistory:         choice.count > 0 && choice.category != 0 && strings.TrimSpace(src.Detailed) != "",
					reopenUncategorized:  reopen,
					reviewedWhilePending: reviewedWhilePending,
					isInvestment:         isInv,
					investmentPair:       isInvTrade,
				}
				g.candidate = categorization.Candidate{MerchantName: t.MerchantName, AmountSign: direction, Current: b.cats[cat].Slug}
				if m != 0 {
					g.candidate.Bank = src.Detailed
				}
				// Unlinked Plaid bank rows lack original evidence needed to exclude
				// transfers. Active organizer analysis may also use a sanitized
				// transaction name and investment Kind/Subtype evidence.
				knownBank := t.Source == "plaid" && src.Product == "bank" && src.Primary != "" && src.Primary != "LOAN_PAYMENTS"
				knownInvestment := isInv && t.Source == "plaid" && (strings.TrimSpace(src.Kind) != "" || strings.TrimSpace(src.Subtype) != "" || strings.TrimSpace(src.Primary) != "")
				owned := manual || ruled || choice.count > 0 || value(t.CategorizationMethod) == "history"
				if !daily && knownBank && !owned && !transfer && (cat == 0 || cat == m) && details[m] > 1 && b.canParent(m) {
					g.bankDetail = bankPurpose(src)
				}
				hasName := strings.TrimSpace(value(t.MerchantName)) != "" || !daily && txName != ""
				analyzable := hasName && (t.Source == "manual" || knownBank || knownInvestment)
				g.eligible = !fixed && analyzable && (!isInv || !src.SecurityMovement || isInvTrade || (reopenInvestment && !isInvTrade))
				// A reviewed row that never received a category only belongs to
				// active analysis when Organize itself acknowledged it earlier.
				if !daily && t.ReviewedAt != nil && cat == 0 && value(t.CategorizationMethod) == "" && !reopen {
					g.eligible = false
				}
				if since != nil {
					// Real transfers stay untouched. Investment activities stay
					// proposals, including security movements with a report limit.
					g.eligible = analyzable && !transfer
					if !isInv {
						g.eligible = g.eligible && !src.SecurityMovement
					}
				}
				// Reviewed trade-pair history stays visible for an explicit choice,
				// outside new paid batches. Reviewed investment flows may read a
				// saved verdict or join pending analysis in the ordinary preview.
				if reopenInvestment && since == nil && isInvTrade {
					g.eligible = false
				}
				g.bankOnly = bankOnly && analyzable
				g.cacheKey = purpose
				g.evidenceOnly = evidenceOnly
				byKey[groupKey] = g
				b.groups = append(b.groups, g)
			}
			g.rows = append(g.rows, patternRow{before: *t, after: next, changedRule: changedRule, src: src, pairKey: pairKey, fixed: fixed, ordinaryTrade: ordinaryTrade})
			g.Count++
		}
	}
	// Eligibility differs by trigger, but both paths need the same transaction evidence.
	for _, g := range b.groups {
		b.populateCandidate(g)
	}
	for _, c := range cats {
		if c.IsReconciliationCategory() {
			continue
		}
		option := categorization.CategoryOption{ID: c.ID, Slug: c.Slug, Name: c.Name, Parent: b.cats[value(c.ParentID)].Slug, Count: counts[c.ID]}
		b.picks = append(b.picks, option)
		if !b.transfer(c.ID) {
			b.options = append(b.options, option)
		}
	}
	baseKeys := map[*pattern]string{}
	variants := map[string]map[string]bool{}
	for _, g := range b.groups {
		g.candidate.Count = g.Count
		g.mixed = !b.transfer(g.mapped) && (g.conflictingChoices || len(purposes[choiceKey(&g.rows[0].before, "")]) > 1)
		// Another purpose does not make an owner's unambiguous choice for this
		// exact purpose ambiguous. Only ordinary posted expenses in the
		// explicit organizer let that exact history set the mixed flag aside;
		// a reviewed bank-default target needs verified pending-time review
		// evidence and must not have an explicit organizer retain decision.
		ordinary := b.ordinaryPostedExpense(g) ||
			g.reviewedWhilePending && b.ordinaryPostedExpenseShape(&g.rows[0].before, g.bank, value(g.rows[0].before.CategoryID), value(g.rows[0].after.CategoryID))
		if !daily && g.exactHistory && ordinary && o.exactChoiceBefore(g) {
			g.mixed = false
		}
		if b.config != nil {
			g.cacheKey = digest(g.cacheKey, b.config.PreferredProvider, value(b.config.PreferredModel), value(b.config.APIEndpoint), b.sentEffort(), b.targetConnection)
		}
		baseKeys[g] = g.cacheKey
		if variants[g.cacheKey] == nil {
			variants[g.cacheKey] = map[string]bool{}
		}
		variants[g.cacheKey][analysisInputKey(g.candidate)] = true
	}
	// Groups with one base key but different actual model inputs (for example
	// a differently spelled raw merchant name) must not reuse each other's
	// verdict. Preserve the usual single-input key for old cache rows.
	for _, g := range b.groups {
		if len(variants[baseKeys[g]]) > 1 {
			g.cacheKey = digest(baseKeys[g], analysisInputKey(g.candidate))
		}
	}
	var pending []*pattern
	for _, g := range b.groups {
		var state []any
		for i := range g.rows {
			r := &g.rows[i]
			state = append(state, r.before.ID, r.before.UpdatedAt, r.after.Tags, value(r.after.CategorizationRuleID))
		}
		baseKey := b.namespace + baseKeys[g]
		g.skipKey = "skip:" + b.namespace + digest(baseKey, state)
		g.cacheKey = b.namespace + g.cacheKey
		if !daily && (len(g.candidate.History) > 0 || len(g.candidate.Examples) > 0) {
			g.cacheKey = b.namespace + digest(g.cacheKey, g.candidate.History, g.candidate.Examples)
		}
		_, g.skipped = b.cache[g.skipKey]
		// The owner dismissed this bank mapping before. In the organizer it
		// becomes an open question again, so Analyze can weigh in.
		if !daily && g.skipped && g.bankOnly {
			g.fixed, g.eligible = false, true
			for i := range g.rows {
				r := &g.rows[i]
				r.after.CategoryID, r.after.CategorizationMethod = r.before.CategoryID, r.before.CategorizationMethod
				r.after.CategorizationRuleID, r.after.ReviewedAt = r.before.CategorizationRuleID, r.before.ReviewedAt
			}
		}
		if _, hit := b.cache[g.cacheKey]; b.config != nil && g.eligible && !g.evidenceOnly && !hit && (!daily || !g.skipped) {
			pending = append(pending, g)
		}
	}
	b.pending = buildAnalysisTasks(pending)
	if !daily {
		b.refreshPriorProposals()
	}
	res.PendingPatterns = len(b.pending)
	if b.config != nil && !daily {
		res.AnalysisKey = b.analysisKey()
	}
	return b, nil
}

// mergeOrdinaryInvestmentPairs groups complete uncategorized trade pairs in
// ordinary Organize when they share the same account, source, original
// kind/subtype, normalized name and compatible decision. Both reviewed and
// unreviewed pairs qualify; pair-level analysis evidence keeps its own cache
// keys and pending tasks, while conflicting suggestions stay separate. Full
// re-analysis, paid analysis and automatic classification keep their per-pair
// groups and inputs.
func mergeOrdinaryInvestmentPairs(groups []*pattern) []*pattern {
	merged := make(map[string]*pattern)
	out := make([]*pattern, 0, len(groups))
	for _, g := range groups {
		key, ok := ordinaryInvestmentPairMergeKey(g)
		if !ok {
			out = append(out, g)
			continue
		}
		if prior := merged[key]; prior != nil {
			prior.rows = append(prior.rows, g.rows...)
			prior.Count += g.Count
			prior.Unreviewed += g.Unreviewed
			prior.Amount = prior.Amount.Add(g.Amount)
			prior.MarksReviewed = prior.MarksReviewed || g.MarksReviewed
			prior.skipped = prior.skipped || g.skipped
			prior.Key = digest(prior.Key, g.Key)
			if prior.verdict == nil {
				prior.verdict = g.verdict
			}
			continue
		}
		merged[key] = g
		out = append(out, g)
	}
	// Never describe a group that contains an unreviewed pair as reviewed.
	for _, g := range out {
		if !g.isInvestment || !g.investmentPair || !strings.Contains(g.Reason, "Reviewed investment activity") {
			continue
		}
		for i := range g.rows {
			if g.rows[i].before.ReviewedAt == nil {
				g.Reason = "No reliable match"
				break
			}
		}
	}
	return out
}

func normalizedInvestmentTradeName(t *model.Transaction) string {
	name := transactionClassificationName(t)
	if name == "" {
		key := choiceKey(t, "")
		if key.name != "" {
			name = key.name
		}
	}
	if name == "" {
		return strings.ToUpper(fmt.Sprintf("Unidentified #%d", t.ID))
	}
	return normalizeInvestmentTradePurpose(name)
}

// normalizeInvestmentTradePurpose strips broker execution quantities and
// prices (for sample "BOT 3 AQTX @ 102.50" -> "BOT AQTX") so ordinary trade
// grouping uses the stable account/direction/purpose identity instead of
// varying share counts or fill prices. Non-trade names stay unchanged.
func normalizeInvestmentTradePurpose(name string) string {
	replaced := strings.ReplaceAll(strings.ToUpper(name), "@", " @ ")
	fields := strings.Fields(replaced)
	if len(fields) == 0 {
		return ""
	}
	hasPrice := false
	for _, f := range fields {
		if strings.Trim(f, "(),;:") == "@" {
			hasPrice = true
			break
		}
	}
	first := strings.Trim(strings.Trim(fields[0], "(),;:"), "\"")
	tradeAction := map[string]bool{
		"BOT": true, "BUY": true, "BOUGHT": true, "SLD": true, "SELL": true, "SOLD": true,
		"DRIP": true, "REINVEST": true, "REINVESTED": true,
	}
	trade := hasPrice || tradeAction[first]
	if !trade {
		return strings.Join(fields, " ")
	}
	out := make([]string, 0, len(fields))
	for _, field := range fields {
		token := strings.Trim(field, "(),;:")
		if token == "" || token == "@" {
			continue
		}
		if trade && (tradeNumberToken(token) || tradeCurrencyToken(token)) {
			continue
		}
		out = append(out, token)
	}
	if len(out) == 0 {
		return strings.Join(fields, " ")
	}
	return strings.Join(out, " ")
}

func tradeNumberToken(token string) bool {
	s := strings.TrimSpace(strings.Trim(token, "(),;:"))
	s = strings.TrimPrefix(s, "US$")
	s = strings.TrimPrefix(s, "$")
	s = strings.TrimPrefix(s, "€")
	s = strings.TrimPrefix(s, "£")
	for _, suffix := range []string{"USD", "EUR", "CAD", "GBP", "JPY", "CHF", "AUD", "NZD", "HKD", "SGD"} {
		if len(s) > len(suffix) && strings.HasSuffix(s, suffix) {
			s = strings.TrimSuffix(s, suffix)
			break
		}
	}
	if s == "" {
		return false
	}
	digit, dot := false, false
	for i, r := range s {
		switch {
		case r >= '0' && r <= '9':
			digit = true
		case (r == '.' || r == ',') && !dot:
			dot = true
		case (r == '+' || r == '-') && i == 0:
		default:
			return false
		}
	}
	return digit
}

func tradeCurrencyToken(token string) bool {
	switch strings.Trim(token, "(),;:") {
	case "USD", "EUR", "CAD", "GBP", "JPY", "CHF", "AUD", "NZD", "HKD", "SGD", "US$":
		return true
	}
	return false
}

func verdictMergeKey(v *categorization.Verdict) string {
	if v == nil {
		return ""
	}
	return digest(v.CategorySlug, v.NewName, v.Parent)
}

// ordinaryInvestmentPairMergeKey returns a merge key only for a complete
// two-leg uncategorized trade pair (reviewed or unreviewed) whose legs agree
// on identity, normalized name and decision conditions, and whose final
// decision agrees with other pairs in the display group.
func ordinaryInvestmentPairMergeKey(g *pattern) (string, bool) {
	if !g.isInvestment || !g.investmentPair || len(g.rows) != 2 {
		return "", false
	}
	first, second := &g.rows[0], &g.rows[1]
	if first.pairKey == "" || first.pairKey != second.pairKey {
		return "", false
	}
	for _, r := range g.rows {
		if !uncategorizedInvestmentTrade(&r.before, r.src) || r.src.Product != "investment" {
			return "", false
		}
	}
	if first.before.AccountID == 0 || first.before.AccountID != second.before.AccountID ||
		first.before.Source != second.before.Source ||
		first.src.Product != second.src.Product || first.src.Kind != second.src.Kind || first.src.Subtype != second.src.Subtype {
		return "", false
	}
	name := normalizedInvestmentTradeName(&first.before)
	if name == "" || name != normalizedInvestmentTradeName(&second.before) {
		return "", false
	}
	conditions := func(r *patternRow) string {
		return digest(value(r.before.CategoryID), value(r.before.CategorizationMethod),
			value(r.after.CategoryID), value(r.after.CategorizationMethod),
			value(r.before.CategorizationRuleID), value(r.after.CategorizationRuleID),
			r.fixed, r.changedRule)
	}
	cond := conditions(first)
	if cond != conditions(second) {
		return "", false
	}
	decision := digest(
		g.From, g.FromID, g.To, g.Parent, g.ParentNew, value(g.parentID),
		g.Create, g.Reliable, g.Review, g.ReviewOnly, g.NoSuggestion,
		g.ChangesCategory, g.ChangesTags, g.Limitation, g.BudgetFrom, g.BudgetTo,
		g.Purpose, g.fixed, g.mixed, g.conflictingChoices, g.skipped,
		g.evidenceOnly, g.bankOnly, g.proposalConflict, g.mapped,
		g.historySig, g.verdict != nil, verdictMergeKey(g.verdict),
	)
	return digest("investment-ordinary", first.before.AccountID, first.before.Source, first.src.Product,
		first.src.Kind, first.src.Subtype, g.Direction, name, cond, decision), true
}

// analysisInputKey identifies what the model actually receives for a group
// apart from the aggregated participating row count.
func analysisInputKey(c categorization.Candidate) string {
	c.Ref = 0
	c.Count = 0
	c.PriorProposals = nil
	return digest(c)
}

// buildAnalysisTasks collapses display groups that share one cache key and
// model input into one task, summing the rows that actually participate.
func buildAnalysisTasks(groups []*pattern) []*analysisTask {
	tasks := make([]*analysisTask, 0, len(groups))
	byKey := make(map[string]*analysisTask, len(groups))
	for _, g := range groups {
		key := digest(g.cacheKey, analysisInputKey(g.candidate))
		if task := byKey[key]; task != nil {
			task.candidate.Count += g.analysisCount()
			continue
		}
		c := g.candidate
		c.Ref = 0
		c.Count = g.analysisCount()
		task := &analysisTask{cacheKey: g.cacheKey, candidate: c}
		if len(g.rows) > 0 {
			task.representativeID = g.rows[0].before.ID
			task.representativeUpdatedAt = g.rows[0].before.UpdatedAt
		}
		byKey[key] = task
		tasks = append(tasks, task)
	}
	return tasks
}

// Bind each preview to the exact remaining work, including the category
// context sent with the candidates. A completed batch advances this key.
func (b *patternBook) analysisKey() string {
	settings := b.config
	scope := make([]string, len(b.pending))
	for i, task := range b.pending {
		scope[i] = digest(task.cacheKey, task.candidate)
	}
	fields := []any{settings.PreferredProvider, value(settings.PreferredModel), value(settings.APIEndpoint), settings.CategorizeSince, b.effectiveEffort(), b.options, scope}
	if b.targetConnection != 0 {
		fields = append(fields, b.targetConnection, b.targetRevision)
	}
	if b.since != nil {
		fields = append(fields, "reanalyze", b.since.UTC(), b.prompt)
	}
	if b.discardedRound != 0 {
		fields = append(fields, "discarded-round", b.discardedRound)
	}
	return digest(fields...)
}

func setCategory(t *model.Transaction, id int64, method string) {
	t.CategoryID = &id
	t.CategorizationMethod = &method
	t.CategorizationRuleID = nil
	if t.ReviewedAt == nil {
		t.ReviewedAt = new(time.Now().UTC())
	}
}

// firstAccountBatch takes candidates from one account only, preserving order
// and splitting on both the configured row count and compact prompt size.
func firstAccountBatch(tasks []*analysisTask, options []categorization.CategoryOption, maxRows, maxChars int) []*analysisTask {
	if len(tasks) == 0 {
		return nil
	}
	if maxRows <= 0 {
		maxRows = 1
	}
	if maxChars <= 0 {
		maxChars = categorization.MaxCompactPromptChars
	}
	accountID := tasks[0].candidate.AccountID
	var selected []*analysisTask
	var candidates []categorization.Candidate
	for _, task := range tasks {
		if task.candidate.AccountID != accountID || len(selected) >= maxRows {
			continue
		}
		candidate := task.candidate
		candidate.Ref = len(candidates)
		trial := append(append([]categorization.Candidate(nil), candidates...), candidate)
		if len(selected) > 0 && len(categorization.BuildCompactPrompt(trial, options)) > maxChars {
			break
		}
		selected = append(selected, task)
		candidates = trial
	}
	return selected
}

func (s *CategorizationRuleService) analyze(ctx context.Context, uid int64, b *patternBook, budget *int, deferred map[string]bool, res *ApplyResult) error {
	return s.analyzeWithHook(ctx, uid, b, budget, deferred, res, nil)
}

func (s *CategorizationRuleService) analyzeWithHook(ctx context.Context, uid int64, b *patternBook, budget *int, deferred map[string]bool, res *ApplyResult, beforeCall func(context.Context) error) error {
	if b.config == nil || (s.settings == nil && s.globalSettings == nil) || s.batchSize <= 0 {
		return ErrCategorizationSettings
	}
	repo := repository.NewAICategorizationVerdictRepository(s.db)
	// Manual previews keep usable rows from a bad reply and move on; the
	// unanswered tasks stay pending for a retry. Daily runs keep failing closed.
	tolerant := res.DryRun && !b.daily
	batchInfo := categorization.AnalysisBatch(ctx)
	if batchInfo.Sequence <= 0 {
		batchInfo.Sequence = 1
	}
	for *budget > 0 {
		open := b.pending
		if len(deferred) > 0 {
			open = slices.DeleteFunc(slices.Clone(b.pending), func(task *analysisTask) bool { return deferred[task.id()] })
		}
		if len(open) == 0 {
			break
		}
		batch := firstAccountBatch(open, b.options, s.batchSize, categorization.MaxCompactPromptChars)
		var p *ResolvedProvider
		var err error
		if s.globalSettings != nil {
			p, err = s.globalSettings.ResolveCategorizationForUser(ctx, uid)
		} else {
			p, err = s.settings.Resolve(ctx, uid)
		}
		if err != nil {
			return err
		}
		if p == nil || p.Since == nil || !p.Since.Equal(*b.config.CategorizeSince) || p.Provider != b.config.PreferredProvider || p.Model != value(b.config.PreferredModel) || p.Endpoint != value(b.config.APIEndpoint) || p.Effort != b.sentEffort() {
			return ErrCategorizationSettings
		}
		if s.globalSettings != nil && (p.ConnectionID != b.targetConnection || p.Revision != b.targetRevision) {
			return ErrCategorizationSettings
		}
		runtime := *p
		runtime.ClassificationPrompt = ""
		runtime.ScanAnalysis = !b.daily
		if !b.daily {
			runtime.ClassificationPrompt = b.prompt
		}
		cat, err := s.factory(&runtime)
		if err != nil {
			return err
		}
		candidates := make([]categorization.Candidate, len(batch))
		for i, task := range batch {
			candidates[i] = task.candidate
			candidates[i].Ref = i
		}
		callCtx := categorization.WithAnalysisBatch(ctx, categorization.AnalysisBatchInfo{JobID: batchInfo.JobID, Sequence: batchInfo.Sequence})
		if beforeCall != nil {
			if err := beforeCall(callCtx); err != nil {
				return err
			}
		}
		*budget--
		res.Calls++
		verdicts, err := cat.Categorize(callCtx, candidates, b.options)
		if err != nil && !errors.Is(err, AnalysisInvalid) {
			var failure AnalysisFailure
			if errors.As(err, &failure) {
				log.Printf("categorization: analysis batch failed user=%d job=%d batch=%d failure=%s rows=%d", uid, batchInfo.JobID, batchInfo.Sequence, failure, len(batch))
				return failure
			}
			log.Printf("categorization: analysis batch failed user=%d job=%d batch=%d failure=%s rows=%d", uid, batchInfo.JobID, batchInfo.Sequence, AnalysisUnavailable, len(batch))
			return AnalysisUnavailable
		}
		failed := tolerant && errors.Is(err, AnalysisInvalid)
		if errors.Is(err, AnalysisInvalid) && !failed {
			log.Printf("categorization: analysis batch failed user=%d job=%d batch=%d failure=%s rows=%d", uid, batchInfo.JobID, batchInfo.Sequence, AnalysisInvalid, len(batch))
			return AnalysisInvalid
		}
		approved := map[int]categorization.Verdict{}
		rejected := map[int]bool{}
		for _, v := range verdicts {
			_, dup := approved[v.Ref]
			if dup || rejected[v.Ref] || v.Ref < 0 || v.Ref >= len(batch) || v.Confidence < 0 || v.Confidence > 1 || v.CategorySlug != "" && b.slugs[v.CategorySlug] == 0 || v.CategorySlug == "transfer" {
				if !tolerant {
					log.Printf("categorization: analysis batch failed user=%d job=%d batch=%d failure=%s rows=%d", uid, batchInfo.JobID, batchInfo.Sequence, AnalysisInvalid, len(batch))
					return AnalysisInvalid
				}
				delete(approved, v.Ref)
				rejected[v.Ref] = true
				failed = true
				continue
			}
			approved[v.Ref] = v
		}
		failedNow := 0
		for i, task := range batch {
			v, ok := approved[i]
			if failed && !ok {
				res.FailedTasks = append(res.FailedTasks, task.id())
				if deferred == nil {
					deferred = map[string]bool{}
				}
				deferred[task.id()] = true
				failedNow++
				continue
			}
			savedVerdict := v
			savedVerdict.EnsureNoSuggestionReason()
			savedVerdict.AnalyzedCount = task.candidate.Count
			savedVerdict.GuidanceDigest = digest(categorization.SystemPrompt(b.prompt))[:16]
			if !b.daily {
				savedVerdict.Guidance = categorization.DefaultGuidance
				if b.prompt != "" {
					savedVerdict.Guidance = b.prompt
				}
			}
			data, err := json.Marshal(savedVerdict)
			if err != nil {
				return err
			}
			saved := model.AICategorizationVerdict{UserID: uid, MerchantKey: task.cacheKey, Pattern: new(string(data)), CategoryID: b.slugs[v.CategorySlug], Confidence: v.Confidence, Provider: cat.Name()}
			if batchInfo.JobID > 0 {
				err = repository.NewClassificationQueueRepository(s.db).UpsertAnalysisVerdict(ctx, batchInfo.JobID, uid, &model.ClassificationAnalysisVerdict{
					JobID: batchInfo.JobID, UserID: uid, MerchantKey: task.cacheKey, Pattern: saved.Pattern,
					CategoryID: saved.CategoryID, Confidence: saved.Confidence, Provider: saved.Provider,
				})
				if errors.Is(err, repository.ErrAnalysisJobInactive) || errors.Is(err, repository.ErrAnalysisJobNotFound) {
					return repository.ErrAnalysisJobInactive
				}
			} else {
				err = repo.Upsert(ctx, &saved)
			}
			if err != nil {
				return ErrAnalysisSave
			}
			b.cache[task.cacheKey] = saved
			res.PendingPatterns--
			res.SavedPatterns++
		}
		if failed {
			log.Printf("categorization: analysis batch unusable user=%d job=%d batch=%d failure=%s rows=%d saved=%d failed=%d", uid, batchInfo.JobID, batchInfo.Sequence, AnalysisInvalid, len(batch), len(approved), failedNow)
		}
		// A saved verdict settles every pending task that shares its
		// conclusion, wherever it sits in the remaining work set. Refresh the
		// cross-batch proposal summary before recomputing the next key so the
		// server and the client agree on the exact remaining work.
		b.pending = slices.DeleteFunc(b.pending, func(task *analysisTask) bool {
			_, saved := b.cache[task.cacheKey]
			return saved
		})
		if !b.daily {
			b.refreshPriorProposals()
		}
		batchInfo.Sequence++
	}
	return nil
}

// Daily runs apply a verdict only with corroborating bank evidence. The
// organizer can also preselect a confident verdict for an uncategorized flow,
// because the owner applies the preview. Overriding a category always needs
// a decision. A verdict below the threshold is no suggestion at all.
func (b *patternBook) propose(g *pattern, threshold float64, daily bool) bool {
	first := &g.rows[0]
	from := value(first.before.CategoryID)
	id := value(first.after.CategoryID)
	g.BudgetFrom = b.budget(from)
	g.Reason = "Rules and previous choices"
	if g.bank.SecurityMovement {
		g.Reason = "Security movement · mark reviewed and keep the cash flow valuation"
	} else if b.transfer(id) {
		g.Reason = "Transfer · excluded from spending and income"
		// Moving another category to Transfer drops it from reports, so
		// the owner decides.
		if !daily && from != 0 && id != from && !b.transfer(from) {
			g.Review = true
			g.Reason = "The bank marks this as a transfer"
		}
	} else if g.fixed && value(first.after.CategorizationMethod) == "plaid_default" {
		g.Reason = "Bank mapping"
		if from != 0 && id != from {
			g.Review = true
			g.Reason = "Bank mapping differs from the current category"
		}
	}
	if g.Create {
		g.Review = true
		g.BudgetTo = b.budget(value(g.parentID))
		ownerSuggestion := b.since != nil && g.fixed && g.verdict != nil && from != 0 && id == from && !g.bank.SecurityMovement && !b.transfer(from)
		if g.bankDetail != "" {
			g.Reason = "Bank records show repeated spending on " + g.To + " under " + g.Parent + "."
			if g.bank.Confidence == "MEDIUM" {
				g.Reason += " AI agrees on the parent category."
			}
		} else if ownerSuggestion {
			// A new category proposed for the owner's own category is still
			// only a suggestion, never preselected.
			g.Reliable = false
			g.Reason = fmt.Sprintf("AI suggests %s instead of %s · %.0f%% · %s", g.To, g.From, g.verdict.Confidence*100, g.verdict.Reason)
		} else {
			g.Reason = fmt.Sprintf("AI %.0f%% · %s", g.verdict.Confidence*100, g.verdict.Reason)
		}
		if g.mixed {
			g.Reason = "Mixed uses · " + g.Reason
		}
	} else if b.since != nil && g.fixed && g.verdict != nil && from != 0 && id == from && (!g.bank.SecurityMovement || g.isInvestment) && !b.transfer(from) {
		// Re-analysis: a settled category only gets a suggestion, which the
		// owner has to pick (#954).
		if ai := b.cache[g.cacheKey].CategoryID; b.cats[ai].ID != 0 && ai != from && !b.transfer(ai) && threshold > 0 && g.verdict.Confidence >= threshold {
			id = ai
			g.Review = true
			g.Reason = fmt.Sprintf("AI suggests %s instead of %s · %.0f%% · %s", b.cats[ai].Name, g.From, g.verdict.Confidence*100, g.verdict.Reason)
			for i := range g.rows {
				setCategory(&g.rows[i].after, id, "ai")
			}
		}
	} else if !g.fixed || g.mixed && !manualCategory(&first.before) && value(first.after.CategorizationMethod) != "rule" {
		g.Review = true
		g.Reason = "No reliable match"
		if g.reopenUncategorized {
			g.Reason = "Posted · choose a category"
			if g.isInvestment {
				if g.verdict == nil {
					g.Reason = "Pending analysis · choose Analyze new merchants to get a category suggestion"
				} else {
					g.Reason = "Reviewed investment activity · choose a category"
				}
			}
		}
		method := "plaid_default"
		if v := g.verdict; v != nil {
			id = b.cache[g.cacheKey].CategoryID
			if _, ok := b.cats[id]; !ok || threshold <= 0 || v.Confidence < threshold {
				id = 0
			}
			if id != 0 {
				method = "ai"
				g.Reason = fmt.Sprintf("AI %.0f%% · %s", v.Confidence*100, v.Reason)
				corroborated := g.mapped == id && g.bank.Confidence == "MEDIUM" && !g.mixed
				conflict := g.mapped != 0 && g.mapped != id || from != 0 && from != id || g.conflictingChoices
				g.Review = conflict || !corroborated && (daily || from != 0)
			} else if reason := strings.TrimSpace(v.Reason); reason != "" {
				// Keep a model's explicit no-suggestion explanation instead of
				// falling back to the generic choose-a-category prompt.
				if strings.HasPrefix(strings.ToLower(reason), "ai ") {
					g.Reason = reason
				} else {
					g.Reason = "AI · " + reason
				}
			}
		}
		if id == 0 && g.mapped == 0 && from != 0 {
			id = from
		}
		// For an uncategorized flow, only a trusted bank mapping is a
		// suggestion. It starts selected in the organizer, like a confident
		// verdict. A weak one changes no category, so it is no suggestion.
		if id == 0 && g.mapped != 0 && (from != 0 || trusted(g.bank.Confidence)) {
			id = g.mapped
		}
		if method != "ai" && id != 0 && id == g.mapped && trusted(g.bank.Confidence) {
			g.Reason = "Bank mapping"
			g.Review = daily || from != 0 || g.conflictingChoices
		}
		if id == 0 && !daily && !g.fixed && from == 0 && g.Direction == categorization.AmountSignDebit && g.rows[0].before.ReviewedAt == nil && g.bank.Product != "investment" && !g.bank.SecurityMovement {
			if cat, count, sig, conflict := b.repeatHistorySuggestion(g); cat != 0 && b.cats[cat].ID != 0 && !b.transfer(cat) {
				id = cat
				method = "history"
				g.historySig = sig
				g.Review = true
				g.Reason = repeatHistoryReason(count)
			} else if conflict {
				g.historySig = sig
				g.Reason = "Earlier reviewed purchases had different categories"
			}
		}
		if g.mixed {
			g.Reason = "Mixed uses · " + g.Reason
		}
		if id != 0 && (!g.Review || id != from) {
			for i := range g.rows {
				setCategory(&g.rows[i].after, id, method)
			}
		}
	}
	g.FromID = from
	g.ChangesCategory = g.Create || id != from
	g.ChangesTags = !slices.Equal(first.before.Tags, first.after.Tags)
	if !g.Create && id == 0 && g.ChangesTags && !g.conflictingChoices {
		g.Review = false
		g.Reason = "Update automatic tags only"
	}
	// In the organizer, support for the current category without competing
	// evidence only settles the review. Category provenance stays.
	if !daily && g.Review && !g.Create && !g.ChangesCategory && from != 0 && b.supports(g, from, threshold) {
		g.Review = false
		g.Reason = "Matches the current category"
		for i := range g.rows {
			r := &g.rows[i]
			if !r.changedRule {
				r.after.CategorizationMethod, r.after.CategorizationRuleID = r.before.CategorizationMethod, r.before.CategorizationRuleID
			}
			if r.after.ReviewedAt == nil {
				r.after.ReviewedAt = new(time.Now().UTC())
			}
		}
	}
	if g.skipped && !g.Review && (g.ChangesCategory || first.after.ReviewedAt != nil && first.before.ReviewedAt == nil) {
		g.Review = true
	}
	// Review gates writes. Only surface a decision when there is a change
	// or competing evidence, not just another use of the same merchant.
	if g.Review && !g.ChangesCategory {
		switch {
		case g.conflictingChoices:
			g.Reason = "Your previous categories for this purchase type differ"
		case from != 0 && g.mapped != 0 && g.mapped != from:
			g.Reason = "The bank suggests " + b.cats[g.mapped].Name + " instead of " + g.From
		default:
			g.NoSuggestion = true
		}
	}
	g.MarksReviewed = first.before.ReviewedAt == nil && (g.Review || first.after.ReviewedAt != nil)
	if !g.Create {
		g.To = b.cats[id].Name
		g.BudgetTo = b.budget(id)
	}
	if limit := b.investmentLimit(g, id, g.Create); limit != "" {
		g.Limitation = limit
		g.Review = true
		g.Reliable = false
		g.NoSuggestion = false
		if !strings.Contains(g.Reason, limit) {
			if g.Reason != "" {
				g.Reason += " · "
			}
			g.Reason += limit
		}
	} else {
		g.Limitation = ""
	}
	if g.proposalConflict {
		g.Create = false
		g.Review = true
		g.Reliable = false
		g.NoSuggestion = true
		g.ChangesCategory = false
		g.ChangesTags = false
		g.To = g.From
		g.BudgetTo = g.BudgetFrom
		if len(g.proposalConflictNames) > 0 {
			names := g.proposalConflictNames
			joined := strings.Join(names, " and ")
			if len(names) > 2 {
				joined = strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
			}
			g.Reason = "AI suggested " + joined + " · choose one"
		} else {
			g.Reason = "AI suggested different categories · choose one"
		}
		for i := range g.rows {
			r := &g.rows[i]
			r.after = r.before
			r.changedRule = false
		}
	}
	g.Count, g.Unreviewed = 0, 0
	g.Amount = decimal.Zero
	included := g.rows[:0]
	seenReview := map[int64]bool{}
	for i := range g.rows {
		r := &g.rows[i]
		if g.Create || r.changed() || g.Review && (r.before.ReviewedAt == nil || g.reopenUncategorized || r.ordinaryTrade) {
			included = append(included, *r)

			if g.Count == 0 {
				g.Sample = r.before.TransactionDate.Format("2006-01-02") + " · " + r.before.Amount.String() + " " + g.Symbol
			}
			g.Count++
			if b.reviewIDs[r.before.ID] && !seenReview[r.before.ID] {
				seenReview[r.before.ID] = true
				g.Unreviewed++
			}
			g.Amount = g.Amount.Add(r.before.Amount)
		}
	}
	g.rows = included
	if g.investmentPair && len(g.rows) > 0 {
		type pairAmount struct {
			hasCash bool
			cash    decimal.Decimal
			sum     decimal.Decimal
		}
		pairs := make(map[string]*pairAmount)
		order := make([]string, 0, len(g.rows)/2)
		for i := range g.rows {
			r := &g.rows[i]
			key := r.pairKey
			if key == "" {
				key = fmt.Sprintf("row:%d", r.before.ID)
			}
			p := pairs[key]
			if p == nil {
				p = &pairAmount{}
				pairs[key] = p
				order = append(order, key)
			}
			p.sum = p.sum.Add(r.before.Amount)
			if !p.hasCash && r.src.Product == "investment" && !r.src.SecurityMovement {
				p.hasCash, p.cash = true, r.before.Amount
			}
		}
		g.Count = len(order)
		g.Amount = decimal.Zero
		for _, key := range order {
			if p := pairs[key]; p.hasCash {
				g.Amount = g.Amount.Add(p.cash)
			} else {
				g.Amount = g.Amount.Add(p.sum)
			}
		}
	}
	fields := []any{g.skipKey, id, g.To, g.Parent, g.ParentNew, g.Create, g.Reliable, g.Review, g.NoSuggestion, g.BudgetFrom, g.BudgetTo, g.Limitation}
	if g.historySig != "" {
		fields = append(fields, g.historySig)
	}
	if !b.daily {
		pending := make([]bool, len(g.rows))
		for i := range g.rows {
			pending[i] = g.rows[i].before.Pending
		}
		fields = append(fields, pending)
		if b.discardedRound != 0 {
			// A stale page cannot apply a selection from before a discard.
			// The refreshed preview recomputes fresh keys, including for
			// unowned legacy suggestions that were deliberately retained.
			fields = append(fields, "discarded-round", b.discardedRound)
		}
	}
	g.Key = digest(fields...)
	return g.Count > 0
}

// recordRepeatHistory keeps the owner's prior posted, reviewed ordinary
// expenses in the same scan for repeat-merchant suggestions. Pending, split,
// hidden, restored, investment and transfer rows never become evidence.
func (b *patternBook) recordRepeatHistory(t *model.Transaction, src repository.BankCategory, cat int64, transfer bool) {
	if t.ReviewedAt == nil || t.Pending || t.HiddenAt != nil || t.RestoredAfterUserDeleteAt != nil || t.IsTransfer || t.TransferPairID != nil || src.SecurityMovement || src.Product == "investment" || transfer {
		return
	}
	key := choiceKey(t, src.Detailed)
	if !key.debit || key.name == "" || strings.TrimSpace(key.purpose) == "" {
		return
	}
	c, ok := b.cats[cat]
	if !ok || c.ID == 0 || c.Slug == model.ReconciliationCategorySlug || b.transfer(cat) {
		return
	}
	if b.repeatHistory == nil {
		b.repeatHistory = map[merchantKey][]repeatHistoryEntry{}
	}
	b.repeatHistory[key] = append(b.repeatHistory[key], repeatHistoryEntry{id: t.ID, date: t.TransactionDate.Format("2006-01-02"), category: cat})
}

func repeatHistoryBefore(h repeatHistoryEntry, t *model.Transaction) bool {
	day := t.TransactionDate.Format("2006-01-02")
	return h.date < day || h.date == day && h.id < t.ID
}

// repeatHistorySuggestion counts prior reviewed expenses with one key. A
// single category is a suggestion; competing categories are a conflict and
// never guessed. The signature changes whenever the evidence changes, so an
// outdated preview key cannot write an old suggestion.
func (b *patternBook) repeatHistorySuggestion(g *pattern) (category int64, count int, sig string, conflict bool) {
	if len(b.repeatHistory) == 0 || len(g.rows) == 0 {
		return 0, 0, "", false
	}
	key := choiceKey(&g.rows[0].before, g.bank.Detailed)
	entries := b.repeatHistory[key]
	if len(entries) == 0 {
		return 0, 0, "", false
	}
	earliest := &g.rows[0].before
	for i := range g.rows[1:] {
		t := &g.rows[i+1].before
		day, min := t.TransactionDate.Format("2006-01-02"), earliest.TransactionDate.Format("2006-01-02")
		if day < min || day == min && t.ID < earliest.ID {
			earliest = t
		}
	}
	own := make(map[int64]bool, len(g.rows))
	for i := range g.rows {
		own[g.rows[i].before.ID] = true
	}
	var qualifying []repeatHistoryEntry
	counts := map[int64]int{}
	for _, h := range entries {
		if own[h.id] || !repeatHistoryBefore(h, earliest) {
			continue
		}
		qualifying = append(qualifying, h)
		counts[h.category]++
	}
	if len(qualifying) == 0 {
		return 0, 0, "", false
	}
	slices.SortFunc(qualifying, func(a, b repeatHistoryEntry) int {
		switch {
		case a.id < b.id:
			return -1
		case a.id > b.id:
			return 1
		}
		return 0
	})
	fields := make([]any, 0, len(qualifying)*3)
	for _, h := range qualifying {
		fields = append(fields, h.id, h.date, h.category)
	}
	sig = digest(fields...)
	if len(counts) != 1 {
		return 0, len(qualifying), sig, true
	}
	for id, n := range counts {
		return id, n, sig, false
	}
	return 0, 0, "", false
}

func repeatHistoryReason(count int) string {
	if count == 1 {
		return "Based on 1 earlier reviewed purchase"
	}
	return fmt.Sprintf("Based on %d earlier reviewed purchases", count)
}

// A confident saved analysis or a bank purpose of medium confidence or more
// can confirm the current category. Any disagreement, or conflicting owner
// choices, leaves the decision to the owner.
func (b *patternBook) supports(g *pattern, from int64, threshold float64) bool {
	var model int64
	if g.verdict != nil && threshold > 0 && g.verdict.Confidence >= threshold {
		model = b.cache[g.cacheKey].CategoryID
	}
	bank := int64(0)
	if g.bank.Confidence == "MEDIUM" || trusted(g.bank.Confidence) {
		bank = g.mapped
	}
	if g.conflictingChoices || model != 0 && model != from || bank != 0 && bank != from {
		return false
	}
	return model == from || bank == from
}

func (b *patternBook) transfer(id int64) bool {
	return id != 0 && (b.cats[id].Slug == "transfer" || b.cats[value(b.cats[id].ParentID)].Slug == "transfer")
}

func (b *patternBook) income(id int64) bool {
	if id == 0 {
		return false
	}
	cat := b.cats[id]
	var parent *model.Category
	if cat.ParentID != nil {
		if p, ok := b.cats[*cat.ParentID]; ok {
			parent = &p
		}
	}
	return model.IsIncomeCategory(&cat, parent)
}

// exactChoiceBefore requires valid manual evidence for the same key strictly
// earlier than the group's earliest target, using transaction date and then
// id within the same day. Neither a target row nor later records prove history.
func (o Organizer) exactChoiceBefore(g *pattern) bool {
	if len(g.rows) == 0 {
		return false
	}
	entries := o.manualEvidence[choiceKey(&g.rows[0].before, g.bank.Detailed)]
	if len(entries) == 0 {
		return false
	}
	earliest := &g.rows[0].before
	for i := range g.rows[1:] {
		t := &g.rows[i+1].before
		day, min := t.TransactionDate.Format("2006-01-02"), earliest.TransactionDate.Format("2006-01-02")
		if day < min || day == min && t.ID < earliest.ID {
			earliest = t
		}
	}
	for _, h := range entries {
		if !repeatHistoryBefore(h, earliest) {
			continue
		}
		own := false
		for i := range g.rows {
			if g.rows[i].before.ID == h.id {
				own = true
				break
			}
		}
		if !own {
			return true
		}
	}
	return false
}

// reviewedUncategorized identifies a bank-synced ordinary posted expense that
// was acknowledged by an organizer review-only run but never received a
// category or manual choice. Rows reviewed any other way keep their existing
// exclusion from the organizer. Pending, split, hidden, restored, transfer,
// investment, security, refund and income rows keep their protection too.
func reviewedUncategorized(t *model.Transaction, src repository.BankCategory) bool {
	if t.Source != "plaid" || t.ReviewedAt == nil || t.CategoryID != nil || t.CategorizationMethod != nil || t.Pending || t.HiddenAt != nil ||
		t.RestoredAfterUserDeleteAt != nil || t.IsTransfer || t.TransferPairID != nil || !t.Amount.IsNegative() ||
		t.Kind != "" && t.Kind != model.KindFlow || src.SecurityMovement || src.Product == "investment" {
		return false
	}
	return !strings.EqualFold(src.Primary, "INCOME") && !bankTransfer(src.Primary, src.Detailed) &&
		!strings.EqualFold(src.Kind, "transfer") && !strings.EqualFold(src.Subtype, "transfer")
}

// ordinaryPostedExpense limits exact manual history precedence over the
// merchant's mixed-purpose flag to normal, unreviewed, posted expenses.
// Pending, split, hidden, restored, reviewed, transfer, investment, security,
// refund and income rows keep their existing protections.
func (b *patternBook) ordinaryPostedExpense(g *pattern) bool {
	if g == nil || len(g.rows) == 0 || g.rows[0].before.ReviewedAt != nil {
		return false
	}
	r := &g.rows[0].before
	return b.ordinaryPostedExpenseShape(r, g.bank, value(r.CategoryID), value(g.rows[0].after.CategoryID))
}

// ordinaryPostedExpenseShape holds the row and bank protections shared by
// ordinary posted expenses, independently of their review timestamp.
func (b *patternBook) ordinaryPostedExpenseShape(r *model.Transaction, src repository.BankCategory, beforeCat, afterCat int64) bool {
	if r == nil || src.Product == "investment" || src.SecurityMovement {
		return false
	}
	if r.Pending || r.HiddenAt != nil || r.RestoredAfterUserDeleteAt != nil || r.Kind != "" && r.Kind != model.KindFlow {
		return false
	}
	if !r.Amount.IsNegative() || r.IsTransfer || r.TransferPairID != nil {
		return false
	}
	if strings.EqualFold(src.Primary, "INCOME") || bankTransfer(src.Primary, src.Detailed) || strings.EqualFold(src.Kind, "transfer") || strings.EqualFold(src.Subtype, "transfer") {
		return false
	}
	return !b.transfer(beforeCat) && !b.transfer(afterCat)
}

// Plaid investment cash types. Money moving in or out of the account is a
// transfer. Income only counts when it arrives.
func investmentCategory(subtype string, debit bool) string {
	switch strings.ToLower(subtype) {
	case "deposit", "withdrawal", "contribution":
		return "transfer"
	case "dividend", "qualified dividend", "non-qualified dividend", "interest", "long-term capital gain", "short-term capital gain", "unqualified gain":
		if !debit {
			return "income"
		}
	case "account fee", "legal fee", "management fee", "margin expense", "transfer fee", "trust fee", "fund fee", "miscellaneous fee":
		return "fees-and-charges"
	}
	return ""
}

func (r *patternRow) changed() bool {
	// Confirming the current category makes it an owner choice even when
	// the bank default and the review timestamp stay the same.
	confirmed := value(r.after.CategorizationMethod) == "manual" && value(r.before.CategorizationMethod) != "manual"
	return confirmed || r.changedRule || value(r.before.CategoryID) != value(r.after.CategoryID) ||
		!slices.Equal(r.before.Tags, r.after.Tags) || r.before.ReviewedAt == nil && r.after.ReviewedAt != nil
}
func (r *patternRow) count(res *ApplyResult) {
	res.Updated++
	if value(r.before.CategoryID) != value(r.after.CategoryID) {
		res.Recategorized++
	}
	if !slices.Equal(r.before.Tags, r.after.Tags) {
		res.Tagged++
	}
	if r.before.ReviewedAt == nil && r.after.ReviewedAt != nil {
		res.MarkedReviewed++
	}
}

func (b *patternBook) canParent(id int64) bool {
	c, ok := b.cats[id]
	return ok && id != 0 && c.ParentID == nil && c.Slug != "transfer"
}

type PatternOption struct {
	CanParent bool   `json:"can_parent,omitempty"`
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Budget    string `json:"budget"`
	// ParentID lets the picker nest subcategories under their parent.
	ParentID *int64 `json:"parent_id,omitempty"`
}

func (s *CategorizationRuleService) Daily(ctx context.Context, uid int64, budget *int) (ApplyResult, error) {
	return s.organize(ctx, uid, false, PatternRequest{Analyze: true}, budget)
}

func (s *CategorizationRuleService) Organize(ctx context.Context, uid int64, preview bool, req PatternRequest) (ApplyResult, error) {
	if req.Analyze && !preview {
		logPatternChanged(uid, "analyze_without_preview", "selected", 0)
		return ApplyResult{}, ErrPatternChanged
	}
	if !req.Reanalyze {
		req.Since = nil
	} else if req.Since == nil {
		// Only the first preview starts a pass. Analyzing or applying
		// without its start would silently restart it.
		if req.Analyze || !preview {
			check := "apply_without_reanalysis_since"
			if req.Analyze {
				check = "analysis_without_reanalysis_since"
			}
			logPatternChanged(uid, check, "selected", 0)
			return ApplyResult{}, ErrPatternChanged
		}
		// Postgres timestamptz keeps microseconds; matching that precision
		// makes a verdict saved before this instant stale even within one
		// second.
		req.Since = new(time.Now().UTC().Truncate(time.Microsecond))
	} else if req.Since.IsZero() {
		logPatternChanged(uid, "reanalysis_since_zero", "selected", 0)
		return ApplyResult{}, ErrPatternChanged
	} else if req.Since.After(time.Now()) {
		logPatternChanged(uid, "reanalysis_since_future", "selected", 0)
		return ApplyResult{}, ErrPatternChanged
	}
	return s.organize(ctx, uid, preview, req, nil)
}

func (s *CategorizationRuleService) organize(ctx context.Context, uid int64, preview bool, req PatternRequest, budget *int) (ApplyResult, error) {
	if req.Analyze {
		if _, busy := activeAnalyses.LoadOrStore(uid, struct{}{}); busy {
			return ApplyResult{}, ErrAnalysisBusy
		}
		defer activeAnalyses.Delete(uid)
	}
	daily := budget != nil
	if daily {
		req.Since = nil
	}
	res := ApplyResult{DryRun: preview, ReanalyzeSince: req.Since}
	if draft := strings.TrimSpace(req.ClassificationPrompt); draft != "" && draft != categorization.DefaultGuidance {
		if req.Since == nil || daily || !req.Reanalyze || len(draft) > 8192 {
			logPatternChanged(uid, "classification_prompt_invalid", "prompt_bytes", len(draft), "selected", 0)
			return res, ErrPatternChanged
		}
		res.ClassificationPrompt = draft
	}
	if req.Since != nil && preview {
		res.DefaultPrompt = categorization.DefaultGuidance
	}
	b, err := s.patterns(ctx, uid, daily, req.Since, &res)
	if err != nil || daily && b.config == nil {
		return res, err
	}
	if b.since != nil && b.config != nil {
		res.Estimate = b.estimate(s.batchSize)
	}
	if req.Analyze {
		if budget == nil {
			if req.AnalysisKey == "" || req.AnalysisKey != res.AnalysisKey {
				logPatternChanged(uid, "analysis_key_mismatch", "pending_patterns", len(b.pending), "selected", 0)
				return res, ErrPatternChanged
			}
			budget = new(1)
		}
		var deferred map[string]bool
		for _, id := range req.Deferred {
			if deferred == nil {
				deferred = map[string]bool{}
			}
			deferred[id] = true
		}
		if err := s.analyze(ctx, uid, b, budget, deferred, &res); err != nil {
			return res, err
		}
		if !daily {
			res.AnalysisKey = b.analysisKey()
		}
	}
	selected := map[string]bool{}
	for _, k := range req.Selected {
		selected[k] = true
	}
	selectedTotal := len(selected)
	b.groups = slices.DeleteFunc(b.groups, func(g *pattern) bool {
		if daily && g.skipped {
			return true
		}
		cached := b.cache[g.cacheKey]
		if !g.eligible || b.config == nil || cached.Pattern == nil {
			return false
		}
		g.verdict = new(categorization.Verdict)
		if json.Unmarshal([]byte(*cached.Pattern), g.verdict) != nil {
			if daily {
				return true
			}
			// An unreadable saved analysis is no suggestion at all: discard
			// every decoded value and let the organizer's normal proposal
			// path offer a manual category. The stored row still counts as a
			// cache hit, so this does not schedule an automatic paid retry.
			g.verdict = nil
			delete(b.cache, g.cacheKey)
			return false
		}
		return daily && b.needsCategoryReview(g)
	})
	if !daily {
		b.discoverCategories(s.verdictThreshold)
	}
	// Capture the verdict for every participating row before the UI coalesces
	// similar decisions and hides rows that need no change.
	var evaluated map[int64]ScanRow
	if preview && req.Since != nil && res.PendingPatterns == 0 && err == nil {
		evaluated = b.evaluatedRows()
	}
	b.decisions(s.verdictThreshold, daily)
	if !daily {
		if err := s.addReviewOnlyGroups(ctx, uid, b); err != nil {
			return res, err
		}
		if b.since == nil {
			// Ordinary preview and apply recompute the same display groups;
			// per-pair analysis tasks and cached model inputs stay unchanged.
			b.groups = mergeOrdinaryInvestmentPairs(b.groups)
		}
	}
	if evaluated != nil {
		if err := s.finishScan(ctx, uid, b, evaluated, &res); err != nil {
			return res, err
		}
	}
	if s.organizeObserver != nil {
		s.organizeObserver(b.groups)
	}
	var apply []*pattern
	for _, g := range b.groups {
		if preview {
			res.Groups = append(res.Groups, g.PatternGroup)
			if !g.Review {
				for i := range g.rows {
					if g.rows[i].changed() {
						g.rows[i].count(&res)
					}
				}
			}
			continue
		}
		if selected[g.Key] {
			delete(selected, g.Key)
			id := req.Choices[g.Key]
			if g.ReviewOnly {
				// Review-only groups mark rows reviewed and never change their
				// category, so any category draft or choice is refused.
				if _, ok := req.Creates[g.Key]; ok {
					return res, selectionInvalid(g, "review-only groups cannot create a category")
				}
				if _, ok := req.Choices[g.Key]; ok {
					return res, selectionInvalid(g, "review-only groups cannot choose a category")
				}
				now := time.Now().UTC().Truncate(time.Microsecond)
				for i := range g.rows {
					r := &g.rows[i]
					r.after, r.changedRule = r.before, false
					r.after.ReviewedAt = new(now)
					r.after.UpdatedAt = now
				}
			} else if draft, ok := req.Creates[g.Key]; ok {
				name := strings.Join(strings.Fields(draft.Name), " ")
				if !g.Review {
					return res, selectionInvalid(g, "this group does not accept a new category")
				}
				if id != 0 {
					return res, selectionInvalid(g, "choose a category or a new category, not both")
				}
				if name == "" {
					return res, selectionInvalid(g, "new category name is required")
				}
				if len([]rune(name)) > MaxCategoryName {
					return res, selectionInvalid(g, "new category name is too long")
				}
				if draft.ParentID != nil && draft.ParentName != "" {
					return res, selectionInvalid(g, "new category parent is ambiguous")
				}
				g.Create = true
				g.To = name
				g.parentID = draft.ParentID
				g.newParent = ""
				g.ParentNew = false
				if parentName := strings.Join(strings.Fields(draft.ParentName), " "); parentName != "" {
					if len([]rune(parentName)) > MaxCategoryName {
						return res, selectionInvalid(g, "parent category name is too long")
					}
					if strings.EqualFold(parentName, name) {
						return res, selectionInvalid(g, "parent category must differ from the new category")
					}
					if pid, ok := b.findCategoryByName(parentName); ok {
						if !b.canParent(pid) {
							return res, selectionInvalid(g, "parent category cannot be used as a parent")
						}
						g.parentID = &pid
						g.Parent = b.cats[pid].Name
					} else {
						g.newParent = parentName
						g.ParentNew = true
						g.Parent = parentName
					}
				}
				if g.parentID != nil && !b.canParent(*g.parentID) {
					return res, selectionInvalid(g, "chosen parent category cannot be used as a parent")
				}
				if limit := b.investmentLimit(g, 0, true); limit != "" {
					return res, selectionInvalid(g, limit)
				}
			} else if id != 0 {
				if !g.Review {
					return res, selectionInvalid(g, "this group does not accept a category choice")
				}
				if !slices.ContainsFunc(b.picks, func(o categorization.CategoryOption) bool { return o.ID == id }) {
					return res, selectionInvalid(g, "chosen category is not available")
				}
				g.Create = false
				if g.CanKeep && id == g.FromID {
					// Confirm the review, not a new merchant preference.
					g.Review = false
					for i := range g.rows {
						r := &g.rows[i]
						r.after, r.changedRule = r.before, false
						r.after.ReviewedAt = new(time.Now().UTC())
					}
				} else {
					for i := range g.rows {
						setCategory(&g.rows[i].after, id, "manual")
					}
				}
			}
			if !g.ReviewOnly && g.Review && !g.Create && id != 0 {
				if limit := b.investmentLimit(g, id, false); limit != "" {
					return res, selectionInvalid(g, limit)
				}
			}
			if !g.ReviewOnly && g.Create {
				if limit := b.investmentLimit(g, 0, true); limit != "" {
					return res, selectionInvalid(g, limit)
				}
			}
			if !g.ReviewOnly && g.Review && !g.Create && (g.rows[0].after.CategoryID == nil || g.NoSuggestion && id == 0) {
				if g.rows[0].after.CategoryID == nil {
					return res, selectionInvalid(g, "choose a category for this group")
				}
				return res, selectionInvalid(g, "no category suggestion is available for this group")
			}
		} else if req.Selected != nil || g.Review {
			continue
		}
		apply = append(apply, g)
	}
	if preview {
		inbox, scopeErr := s.reviewInbox(ctx, uid)
		if scopeErr != nil {
			return res, scopeErr
		}
		res.Inbox = inbox
		for _, o := range b.picks {
			res.Options = append(res.Options, PatternOption{ID: o.ID, Name: o.Name, Budget: b.budget(o.ID), CanParent: b.canParent(o.ID), ParentID: b.cats[o.ID].ParentID})
		}
		if !daily && s.db != nil {
			if job, jobErr := repository.NewClassificationQueueRepository(s.db).ActiveAnalysisJob(ctx, uid); jobErr == nil && job != nil {
				res.AnalysisJob = analysisJobView(job)
			}
			if res.AnalysisJob == nil {
				res.CategorySuggestions = s.previewCategorySuggestions(ctx, uid, req)
			}
			s.attachAnalysisRound(ctx, uid, &res)
		}
		return res, err
	}
	if remaining := len(selected); remaining != 0 {
		logPatternChanged(uid, "selected_keys_missing", "missing", remaining, "total_selected", selectedTotal)
		return res, ErrPatternChanged
	}
	if len(apply) == 0 {
		if !daily {
			s.attachAnalysisRound(ctx, uid, &res)
		}
		return res, nil
	}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		repo := repository.NewRuleApplyRunRepository(tx)
		var changes []model.RuleApplyChange
		run := &model.RuleApplyRun{UserID: uid, Scope: repository.CategorizationScopeOrganize}
		created := map[string]int64{}
		createdRoots := map[string]int64{}
		attempted, saved := 0, 0
		catSvc := NewCategoryService(repository.NewCategoryRepository(tx)).WithUsers(repository.NewUserRepository(tx))
		for _, g := range apply {
			var id int64
			if g.Create {
				parentID := g.parentID
				if g.newParent != "" {
					rootKey := strings.ToLower(strings.Join(strings.Fields(g.newParent), " "))
					rootID := createdRoots[rootKey]
					if rootID == 0 {
						c, err := catSvc.Create(ctx, uid, CreateCategoryInput{Name: g.newParent})
						if err != nil {
							return err
						}
						rootID = c.ID
						createdRoots[rootKey] = rootID
						run.CreatedCategories = append(run.CreatedCategories, rootID)
					}
					parentID = &rootID
				}
				parentKey := int64(0)
				if parentID != nil {
					parentKey = *parentID
				}
				key := digest(strings.ToLower(g.To), parentKey)
				id = created[key]
				if id == 0 {
					c, err := catSvc.Create(ctx, uid, CreateCategoryInput{Name: g.To, ParentID: parentID})
					if err != nil {
						return err
					}
					id = c.ID
					created[key] = id
					run.CreatedCategories = append(run.CreatedCategories, id)
				}
			}
			for i := range g.rows {
				r := &g.rows[i]
				if g.ReviewOnly {
					if !r.changed() {
						continue
					}
					ok, err := repository.SaveReviewOnly(ctx, tx, &r.after, r.before.UpdatedAt)
					if err != nil {
						return err
					}
					attempted++
					if !ok {
						logPatternChanged(uid, "review_only_row_changed", "attempted", attempted, "saved", saved)
						return ErrPatternChanged
					}
					saved++
					r.count(&res)
					change := model.ChangeFromTransaction(&r.before)
					change.AppliedUpdatedAt = r.after.UpdatedAt
					changes = append(changes, change)
					continue
				}
				if g.Create {
					setCategory(&r.after, id, "manual")
				} else if g.Review {
					setCategory(&r.after, *r.after.CategoryID, "manual")
				}
				if !r.changed() {
					continue
				}
				ok, err := repository.SaveOrganization(ctx, tx, &r.after, r.before.ReviewedAt)
				if err != nil {
					return err
				}
				attempted++
				if !ok {
					if daily {
						continue
					}
					logPatternChanged(uid, "row_changed_since_preview", "attempted", attempted, "saved", saved)
					return ErrPatternChanged
				}
				saved++
				r.count(&res)
				if !daily {
					change := model.ChangeFromTransaction(&r.before)
					change.AppliedUpdatedAt = r.after.UpdatedAt
					changes = append(changes, change)
				}
			}
		}
		if len(changes) == 0 {
			return nil
		}
		if err := repo.Create(ctx, run); err != nil {
			return err
		}
		res.RunID = &run.ID
		return repo.AddChanges(ctx, run.ID, changes)
	})
	if err == nil && !daily {
		s.attachAnalysisRound(ctx, uid, &res)
	}
	return res, err
}
