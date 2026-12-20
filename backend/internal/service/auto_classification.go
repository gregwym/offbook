package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

// AutoClassificationResult summarizes one commit-driven worker pass.
type AutoClassificationResult struct {
	Accounts int   `json:"accounts"`
	Calls    int   `json:"calls"`
	Applied  int   `json:"applied"`
	Reviewed int   `json:"reviewed"`
	Deferred int   `json:"deferred"`
	Failed   int   `json:"failed"`
	Pending  int64 `json:"pending"`
}

// AutoClassificationWorker processes committed changes from the persistent
// queue. It never scans an account ledger to discover work; the queue is the
// only source of tasks.
type AutoClassificationWorker struct {
	db             *gorm.DB
	globalSettings *GlobalAISettingsService
	settings       *UserSettingsService
	factory        CategorizerFactory
	batchSize      int
	maxCalls       int
	threshold      float64
	clock          func() time.Time
	retryDelay     time.Duration
	lease          time.Duration
	analysisRules  *CategorizationRuleService
}

func NewAutoClassificationWorker(db *gorm.DB, factory CategorizerFactory, batchSize, maxCalls int, threshold float64) *AutoClassificationWorker {
	return &AutoClassificationWorker{
		db: db, factory: factory, batchSize: batchSize, maxCalls: maxCalls,
		threshold: threshold, clock: func() time.Time { return time.Now().UTC() },
		retryDelay: time.Minute, lease: 2 * time.Minute,
	}
}

func (w *AutoClassificationWorker) WithGlobalSettings(s *GlobalAISettingsService) *AutoClassificationWorker {
	w.globalSettings = s
	w.settings = nil
	return w
}

func (w *AutoClassificationWorker) WithSettings(s *UserSettingsService) *AutoClassificationWorker {
	w.settings = s
	w.globalSettings = nil
	return w
}

func (w *AutoClassificationWorker) WithClock(fn func() time.Time) *AutoClassificationWorker {
	if fn != nil {
		w.clock = fn
	}
	return w
}

func (w *AutoClassificationWorker) WithRetryDelay(d time.Duration) *AutoClassificationWorker {
	w.retryDelay = d
	return w
}

func (w *AutoClassificationWorker) WithLease(d time.Duration) *AutoClassificationWorker {
	if d > 0 {
		w.lease = d
	}
	return w
}

// WithAnalysisRules attaches the Organize service used to run persisted
// manual analysis jobs. The same worker loop, queue recovery and UTC-day
// budget counter serve automatic and manual classification work.
func (w *AutoClassificationWorker) WithAnalysisRules(s *CategorizationRuleService) *AutoClassificationWorker {
	w.analysisRules = s
	return w
}

func (w *AutoClassificationWorker) now() time.Time { return w.clock().UTC() }

// RecoverAll resets processing rows at process startup. It is also exposed for
// deterministic restart tests; the worker itself never assumes memory state.
func (w *AutoClassificationWorker) Recover(ctx context.Context) (int64, error) {
	now := w.now()
	queue := repository.NewClassificationQueueRepository(w.db)
	n, err := queue.RecoverAll(ctx, now)
	if err != nil {
		return n, err
	}
	if manual, merr := queue.RecoverAnalysisJobs(ctx, now); merr == nil {
		n += manual
	}
	_, _ = queue.CleanupOrphans(ctx)
	if err := w.adoptLegacyWork(ctx, queue, now); err != nil {
		return n, err
	}
	return n, nil
}

// adoptLegacyWork hands off only the small slice of work the retired daily
// pass took responsibility for but had not processed when the upgrade
// happened. It records completion even when adoption is unsafe or empty, so a
// later restart, model switch or re-enable never rescans old ledger rows.
func (w *AutoClassificationWorker) adoptLegacyWork(ctx context.Context, queue repository.ClassificationQueueRepository, now time.Time) error {
	if w.settings == nil && w.globalSettings == nil {
		return nil
	}
	candidates, err := queue.LegacyHandoffCandidates(ctx)
	if err != nil {
		return err
	}
	for _, uid := range candidates {
		p, err := w.resolveTarget(ctx, uid)
		if err != nil {
			return err
		}
		var since *time.Time
		if p != nil {
			since = p.Since
		}
		if _, err := queue.AdoptLegacyUser(ctx, uid, since, now); err != nil {
			return err
		}
	}
	return nil
}

// classificationWake is a best-effort in-process wake-up for the worker in
// main. The database queue remains the source of truth; a lost wake-up is
// recovered by the worker's periodic ticker.
var classificationWake = make(chan struct{}, 1)

func NotifyClassificationWork() {
	select {
	case classificationWake <- struct{}{}:
	default:
	}
}

func ClassificationWake() <-chan struct{} { return classificationWake }

type autoTask struct {
	candidate       categorization.Candidate
	items           []model.ClassificationWorkItem
	rows            []model.Transaction
	accountID       int64
	cacheKey        string
	reportLimited   bool
	investment      bool
	incomeSupported bool
}

func (w *AutoClassificationWorker) resolveTarget(ctx context.Context, uid int64) (*ResolvedProvider, error) {
	if w.globalSettings != nil {
		p, err := w.globalSettings.ResolveCategorizationForUser(ctx, uid)
		if err != nil || p == nil || p.Since == nil {
			return nil, err
		}
		return p, nil
	}
	if w.settings != nil {
		row, err := repository.NewUserSettingsRepository(w.db).Get(ctx, uid)
		if errors.Is(err, repository.ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if row == nil || !row.AutoCategorize || row.CategorizeSince == nil || row.PreferredModel == nil || len(row.APITokenEnc) == 0 {
			return nil, nil
		}
		switch row.PreferredProvider {
		case "claude", "openai", "ollama":
		default:
			return nil, nil
		}
		p, err := w.settings.Resolve(ctx, uid)
		if err != nil || p == nil || p.Since == nil {
			return nil, err
		}
		return p, nil
	}
	return nil, nil
}

func providerSignature(p *ResolvedProvider) string {
	if p == nil {
		return "none"
	}
	return digest("provider", p.Provider, p.Model, p.Endpoint, p.Effort, p.ConnectionID, p.Revision, p.Since, p.Key)
}

func autoGuidance() (string, string) {
	guidance := categorization.DefaultGuidance
	digestValue := digest(categorization.SystemPrompt(""))[:16]
	return guidance, digestValue
}

func autoCacheKey(accountID int64, p *ResolvedProvider, options []categorization.CategoryOption, candidate categorization.Candidate) string {
	c := candidate
	c.Ref = 0
	c.AccountID = 0
	_, guidanceDigest := autoGuidance()
	return "auto:v1:" + digest(accountID, providerSignature(p), guidanceDigest, options, c)
}

// RunOnce claims due accounts one at a time, never mixing accounts in a
// model batch, and stops when no due work or budget remains. Work stays in the
// database until processed, so a restart or lost notification resumes it.
func (w *AutoClassificationWorker) RunOnce(ctx context.Context) (AutoClassificationResult, error) {
	res := AutoClassificationResult{}
	if w.db == nil || w.factory == nil || w.batchSize <= 0 {
		return res, ErrCategorizationSettings
	}
	queue := repository.NewClassificationQueueRepository(w.db)
	now := w.now()
	if _, err := queue.CleanupOrphans(ctx); err != nil {
		return res, err
	}
	if _, err := queue.ResetExpired(ctx, now); err != nil {
		return res, err
	}
	if w.analysisRules != nil {
		if err := w.runAnalysisJobs(ctx, queue); err != nil {
			return res, err
		}
		if ctx.Err() != nil {
			return res, nil
		}
	}
	runs := &autoRunTracker{}
	var excluded []repository.ClassificationAccountKey
	for iterations := 0; iterations < 2000; iterations++ {
		if w.maxCalls <= 0 {
			break
		}
		budgetDay := w.now().Format("2006-01-02")
		remainingBudget, err := queue.RemainingCalls(ctx, budgetDay, w.maxCalls)
		if err != nil {
			return res, err
		}
		if remainingBudget <= 0 {
			break
		}
		if ctx.Err() != nil {
			break
		}
		claim, err := queue.NextDueAccount(ctx, w.now(), excluded)
		if errors.Is(err, repository.ErrNoClassificationWork) {
			break
		}
		if err != nil {
			return res, err
		}
		res.Accounts++
		outcome, err := w.processAccount(ctx, queue, claim, runs)
		res.Calls += outcome.Calls
		res.Applied += outcome.Applied
		res.Reviewed += outcome.Reviewed
		res.Deferred += outcome.Deferred
		res.Failed += outcome.Failed
		if err != nil {
			// Keep unfinished work pending for a later retry; a DB error itself
			// is still returned to the caller.
			if strings.HasPrefix(err.Error(), "db:") {
				return res, err
			}
		}
		if outcome.stop {
			break
		}
		if outcome.progress == 0 {
			if outcome.Calls == 0 && outcome.Failed == 0 {
				// A disabled or not-yet-ready account leaves its work pending;
				// skip it for the rest of this pass so enabled accounts behind it
				// still get their turn. A later pass retries it once enabled.
				excluded = append(excluded, repository.ClassificationAccountKey{UserID: claim.UserID, AccountID: claim.AccountID})
				continue
			}
			break
		}
	}
	now = w.now()
	res.Pending, _ = queue.PendingCount(ctx, now)
	return res, nil
}

type autoAccountOutcome struct {
	AutoClassificationResult
	stop     bool
	progress int
}

// autoRunTracker shares one undoable RuleApplyRun per user across all
// account batches applied in a single worker pass.
type autoRunTracker struct {
	mu     sync.Mutex
	byUser map[int64]int64
}

func (r *autoRunTracker) get(uid int64) int64 {
	if r == nil {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.byUser[uid]
}

func (r *autoRunTracker) set(uid, id int64) {
	if r == nil || id == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.byUser == nil {
		r.byUser = map[int64]int64{}
	}
	r.byUser[uid] = id
}

func (w *AutoClassificationWorker) processAccount(ctx context.Context, queue repository.ClassificationQueueRepository, claim *repository.ClassificationAccountClaim, runs *autoRunTracker) (autoAccountOutcome, error) {
	out := autoAccountOutcome{}
	now := w.now()
	items, err := queue.ClaimAccount(ctx, claim.UserID, claim.AccountID, now, w.lease, 2000)
	if errors.Is(err, repository.ErrNoClassificationWork) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	if len(items) == 0 {
		return out, nil
	}
	deferAll := func(availableAt time.Time, code string) {
		_ = queue.Defer(context.WithoutCancel(ctx), items, availableAt, code, w.now())
		out.Deferred += len(items)
	}
	p, err := w.resolveTarget(ctx, claim.UserID)
	if err != nil {
		deferAll(now.Add(w.retryDelay), "settings_unavailable")
		return out, fmt.Errorf("db: %w", err)
	}
	if p == nil {
		deferAll(now, "classifier_disabled")
		return out, nil
	}
	cats, slugs, options, err := w.loadCategories(ctx, claim.UserID)
	if err != nil {
		deferAll(now.Add(w.retryDelay), "categories_unavailable")
		return out, fmt.Errorf("db: %w", err)
	}
	categorySignature := digest(options)
	rules, err := w.loadRules(ctx, claim.UserID)
	if err != nil {
		deferAll(now.Add(w.retryDelay), "rules_unavailable")
		return out, fmt.Errorf("db: %w", err)
	}
	ids := make([]int64, 0, len(items))
	for i := range items {
		ids = append(ids, items[i].TransactionID)
	}
	rows, err := queue.LoadTransactions(ctx, claim.UserID, claim.AccountID, ids)
	if err != nil {
		deferAll(now.Add(w.retryDelay), "transactions_unavailable")
		return out, fmt.Errorf("db: %w", err)
	}
	byID := make(map[int64]model.Transaction, len(rows))
	for i := range rows {
		byID[rows[i].ID] = rows[i]
	}
	splitIDs, err := repository.SplitTransactionIDs(ctx, w.db, claim.UserID)
	if err != nil {
		deferAll(now.Add(w.retryDelay), "splits_unavailable")
		return out, fmt.Errorf("db: %w", err)
	}
	var liveRows []model.Transaction
	for i := range items {
		if row, ok := byID[items[i].TransactionID]; ok {
			liveRows = append(liveRows, row)
		}
	}
	bankCache := newBankCategoryCache(ctx, w.db, claim.UserID)
	bank, err := bankCache.load(func() []int64 {
		var ids []int64
		for i := range liveRows {
			if liveRows[i].Source == "plaid" {
				ids = append(ids, liveRows[i].ID)
			}
		}
		return ids
	}())
	if err != nil {
		deferAll(now.Add(w.retryDelay), "bank_unavailable")
		return out, fmt.Errorf("db: %w", err)
	}
	account := loadClassificationAccount(ctx, w.db, claim.UserID, claim.AccountID)
	history := loadAccountHistory(ctx, w.db, claim.UserID, claim.AccountID, time.Time{}, bankCache)
	book := &patternBook{
		includePredictions: true,
		ctx:                ctx, db: w.db, uid: claim.UserID,
		accountCache: map[int64]classificationAccount{claim.AccountID: account},
		historyCache: map[int64]accountHistorySnapshot{claim.AccountID: history},
		cats:         cats, slugs: slugs,
	}
	assets, err := w.loadAssetSymbols(ctx, liveRows)
	if err != nil {
		deferAll(now.Add(w.retryDelay), "assets_unavailable")
		return out, fmt.Errorf("db: %w", err)
	}

	// Resolve rows that already have a local answer before grouping the rest.
	var tasks []*autoTask
	taskByKey := map[string]*autoTask{}
	completed := make([]model.ClassificationWorkItem, 0)
	itemByTx := make(map[int64]model.ClassificationWorkItem, len(items))
	for i := range items {
		itemByTx[items[i].TransactionID] = items[i]
	}
	processed := map[int64]bool{}
	for i := range liveRows {
		row := liveRows[i]
		if processed[row.ID] {
			continue
		}
		item, queued := itemByTx[row.ID]
		if !queued {
			continue
		}
		if w.localAutoDecision(row, rules, cats, splitIDs, bank[row.ID]) {
			completed = append(completed, item)
			processed[row.ID] = true
			continue
		}
		src := bank[row.ID]
		if row.Kind == model.KindTradeLeg && row.TransferPairID != nil {
			partner, perr := w.pairedLeg(ctx, claim.UserID, claim.AccountID, *row.TransferPairID)
			if perr != nil {
				deferAll(now.Add(w.retryDelay), "pair_unavailable")
				return out, fmt.Errorf("db: %w", perr)
			}
			if partner != nil {
				if w.localAutoDecision(*partner, rules, cats, splitIDs, bank[partner.ID]) {
					completed = append(completed, item)
					processed[row.ID] = true
					continue
				}
				pairRows := []model.Transaction{row, *partner}
				if partner.ID < row.ID {
					pairRows = []model.Transaction{*partner, row}
				}
				pairItems := []model.ClassificationWorkItem{item}
				if other, ok := itemByTx[partner.ID]; ok && other.ID != item.ID {
					pairItems = append(pairItems, other)
				}
				key := digest(claim.AccountID, "investment-pair", min(row.ID, partner.ID))
				if existing := taskByKey[key]; existing != nil {
					existing.rows = append(existing.rows, pairRows...)
					existing.items = append(existing.items, pairItems...)
				} else {
					task := &autoTask{items: pairItems, rows: pairRows, accountID: claim.AccountID}
					taskByKey[key] = task
					tasks = append(tasks, task)
				}
				processed[row.ID] = true
				processed[partner.ID] = true
				continue
			}
		}
		key := autoPurposeKey(row, src, cats)
		if task := taskByKey[key]; task != nil {
			exists := false
			for j := range task.items {
				if task.items[j].ID == item.ID {
					exists = true
					break
				}
			}
			if !exists {
				task.items = append(task.items, item)
				task.rows = append(task.rows, row)
			}
		} else {
			task := &autoTask{items: []model.ClassificationWorkItem{item}, rows: []model.Transaction{row}, accountID: claim.AccountID}
			taskByKey[key] = task
			tasks = append(tasks, task)
		}
		processed[row.ID] = true
	}
	// Complete locally resolved items now; the rest stay claimed while sent.
	if len(completed) > 0 {
		if n, err := queue.Complete(ctx, completed); err != nil {
			return out, fmt.Errorf("db: %w", err)
		} else {
			out.Reviewed += n
			out.progress += n
		}
	}
	// Build candidates using the shared Organize serializer/populator.
	var activeTasks []*autoTask
	for _, task := range tasks {
		if len(task.items) == 0 {
			continue
		}
		seen := map[int64]bool{}
		task.rows = slices.DeleteFunc(task.rows, func(r model.Transaction) bool {
			if seen[r.ID] {
				return true
			}
			seen[r.ID] = true
			return false
		})
		if len(task.rows) == 0 {
			completed = append(completed, task.items...)
			continue
		}
		first := task.rows[0]
		src := bank[first.ID]
		isPair := first.Kind == model.KindTradeLeg && len(task.rows) > 1
		if isPair {
			for _, r := range task.rows {
				if s := bank[r.ID]; s.Product == "investment" && !s.SecurityMovement {
					src = s
					break
				}
			}
		}
		g := &pattern{PatternGroup: PatternGroup{Merchant: value(first.MerchantName), AccountID: claim.AccountID, Source: first.Source}}
		g.bank = src
		g.isInvestment = src.Product == "investment"
		g.investmentPair = isPair
		if g.isInvestment && (src.SecurityMovement || (strings.EqualFold(src.Kind, "transfer") && strings.EqualFold(src.Subtype, "transfer") && first.Kind == model.KindFlow && !first.IsTransfer && first.TransferPairID == nil)) {
			task.reportLimited = true
		}
		direction := categorization.AmountSignCredit
		if first.Amount.IsNegative() {
			direction = categorization.AmountSignDebit
		}
		g.candidate = categorization.Candidate{MerchantName: first.MerchantName, AmountSign: direction, Current: cats[value(first.CategoryID)].Slug, Bank: src.Detailed}
		for i := range task.rows {
			g.rows = append(g.rows, patternRow{before: task.rows[i], src: bank[task.rows[i].ID]})
			g.Count++
		}
		g.Symbol = assets[first.AssetID]
		book.populateCandidate(g)
		// Automatic classification can use recent amount/time clues; keep
		// them distinct and bounded rather than sending the whole ledger.
		seenDates, seenAmounts := map[string]bool{}, map[string]bool{}
		for i := range task.rows {
			r := &task.rows[i]
			if day := r.TransactionDate.UTC().Format("2006-01-02"); day != "" && !seenDates[day] && len(g.candidate.Dates) < 3 {
				seenDates[day] = true
				g.candidate.Dates = append(g.candidate.Dates, day)
			}
			if amount := r.Amount.String(); amount != "" && !seenAmounts[amount] && len(g.candidate.Amounts) < 3 {
				seenAmounts[amount] = true
				g.candidate.Amounts = append(g.candidate.Amounts, amount)
			}
		}
		if isPair {
			g.candidate.Count = 1
		} else {
			g.candidate.Count = len(task.rows)
		}
		task.candidate = g.candidate
		task.investment = g.isInvestment
		task.incomeSupported = len(task.rows) > 0
		for j := range task.rows {
			if !supportedInvestmentIncome(&task.rows[j], bank[task.rows[j].ID]) {
				task.incomeSupported = false
				break
			}
		}
		activeTasks = append(activeTasks, task)
	}
	if len(completed) > 0 {
		if n, err := queue.Complete(ctx, completed); err != nil {
			return out, fmt.Errorf("db: %w", err)
		} else {
			out.Reviewed += n
		}
	}
	// Cache lookup and batching loop. Re-resolve the target before each batch
	// so a mid-run model/disable change is respected.
	remaining := activeTasks
	var modelCtx *autoModelContext
	for len(remaining) > 0 {
		pNow, rerr := w.resolveTarget(ctx, claim.UserID)
		if rerr != nil {
			w.deferTasks(ctx, queue, remaining, w.now().Add(w.retryDelay), "settings_unavailable")
			out.Deferred += taskItemCount(remaining)
			return out, fmt.Errorf("db: %w", rerr)
		}
		if pNow == nil {
			w.deferTasks(ctx, queue, remaining, w.now(), "classifier_disabled")
			out.Deferred += taskItemCount(remaining)
			out.stop = true
			return out, nil
		}
		_, _, liveOptions, lerr := w.loadCategories(ctx, claim.UserID)
		if lerr != nil {
			w.deferTasks(ctx, queue, remaining, w.now().Add(w.retryDelay), "categories_unavailable")
			out.Deferred += taskItemCount(remaining)
			return out, fmt.Errorf("db: %w", lerr)
		}
		if digest(liveOptions) != categorySignature {
			w.deferTasks(ctx, queue, remaining, w.now(), "categories_changed")
			out.Deferred += taskItemCount(remaining)
			out.stop = true
			return out, nil
		}
		for i := range remaining {
			remaining[i].cacheKey = autoCacheKey(claim.AccountID, pNow, options, remaining[i].candidate)
		}
		cached, err := repository.PatternVerdicts(ctx, w.db, claim.UserID)
		if err != nil {
			w.deferTasks(ctx, queue, remaining, w.now().Add(w.retryDelay), "cache_unavailable")
			return out, fmt.Errorf("db: %w", err)
		}
		// Handle cache hits before spending any new call.
		var misses []*autoTask
		for _, task := range remaining {
			if c, ok := cached[task.cacheKey]; ok && c.Pattern != nil && *c.Pattern != "" {
				if err := w.finishCachedTask(ctx, queue, cats, slugs, claim.UserID, task, &c, &out, runs); err != nil {
					return out, err
				}
				out.progress++
				continue
			}
			misses = append(misses, task)
		}
		remaining = misses
		if len(remaining) == 0 {
			break
		}
		batch := firstAutoBatch(remaining, options, w.batchSize, categorization.MaxCompactPromptChars)
		if len(batch) == 0 {
			break
		}
		// Check the target again immediately before sending; if it changed,
		// recompute keys and loop without sending under the old choice.
		pCheck, perr := w.resolveTarget(ctx, claim.UserID)
		if perr != nil {
			w.deferTasks(ctx, queue, remaining, w.now().Add(w.retryDelay), "settings_unavailable")
			return out, fmt.Errorf("db: %w", perr)
		}
		if pCheck == nil || providerSignature(pCheck) != providerSignature(pNow) {
			if pCheck == nil {
				w.deferTasks(ctx, queue, remaining, w.now(), "classifier_disabled")
				out.Deferred += taskItemCount(remaining)
				out.stop = true
				return out, nil
			}
			continue
		}
		if modelCtx == nil || modelCtx.signature != providerSignature(pCheck) {
			runtime := *pCheck
			runtime.ClassificationPrompt = ""
			runtime.ScanAnalysis = true
			cat, ferr := w.factory(&runtime)
			if ferr != nil {
				w.deferTasks(ctx, queue, remaining, w.now().Add(w.retryDelay), "provider_unavailable")
				out.Deferred += taskItemCount(remaining)
				return out, nil
			}
			modelCtx = &autoModelContext{signature: providerSignature(pCheck), provider: pCheck, cat: cat}
		}
		remainingBudget, berr := queue.RemainingCalls(ctx, w.now().Format("2006-01-02"), w.maxCalls)
		if berr != nil {
			return out, fmt.Errorf("db: %w", berr)
		}
		if remainingBudget <= 0 {
			// Put the remaining claimed items back without losing them; the
			// next budget window will wake them.
			w.deferTasks(ctx, queue, remaining, w.now(), "budget_exhausted")
			out.Deferred += taskItemCount(remaining)
			out.stop = true
			return out, nil
		}
		if ctx.Err() != nil {
			w.deferTasks(context.WithoutCancel(ctx), queue, remaining, w.now(), "cancelled")
			out.Deferred += taskItemCount(remaining)
			out.stop = true
			return out, nil
		}
		ok, rerr := queue.ReserveCall(ctx, w.now().Format("2006-01-02"), w.maxCalls, w.now())
		if rerr != nil {
			return out, fmt.Errorf("db: %w", rerr)
		}
		if !ok {
			w.deferTasks(ctx, queue, remaining, w.now(), "budget_exhausted")
			out.Deferred += taskItemCount(remaining)
			out.stop = true
			return out, nil
		}
		out.Calls++
		candidates := make([]categorization.Candidate, len(batch))
		for i, task := range batch {
			candidates[i] = task.candidate
			candidates[i].Ref = i
		}
		verdicts, cerr := modelCtx.cat.Categorize(ctx, candidates, options)
		if ctx.Err() != nil {
			w.deferTasks(context.WithoutCancel(ctx), queue, remaining, w.now().Add(w.retryDelay), "cancelled")
			out.Deferred += taskItemCount(remaining)
			out.stop = true
			return out, nil
		}
		// If the model target changed while the call was in flight, do not
		// save or apply this result; retry the unfinished work under the new
		// target/config later.
		pAfter, aerr := w.resolveTarget(ctx, claim.UserID)
		if aerr != nil {
			w.deferTasks(ctx, queue, remaining, w.now().Add(w.retryDelay), "settings_unavailable")
			return out, fmt.Errorf("db: %w", aerr)
		}
		if pAfter == nil || providerSignature(pAfter) != modelCtx.signature {
			w.deferTasks(ctx, queue, remaining, w.now(), "target_changed")
			out.Deferred += taskItemCount(remaining)
			out.stop = true
			return out, nil
		}
		_, _, afterOptions, oerr := w.loadCategories(ctx, claim.UserID)
		if oerr != nil {
			w.deferTasks(ctx, queue, remaining, w.now().Add(w.retryDelay), "categories_unavailable")
			out.Deferred += taskItemCount(remaining)
			return out, fmt.Errorf("db: %w", oerr)
		}
		if digest(afterOptions) != categorySignature {
			// A rename, create or delete changed the category table while the
			// request was in flight. Do not cache or apply an answer about the
			// old taxonomy; retry under the latest one.
			w.deferTasks(ctx, queue, remaining, w.now(), "categories_changed")
			out.Deferred += taskItemCount(remaining)
			out.stop = true
			return out, nil
		}
		if cerr != nil {
			code := autoFailureCode(cerr)
			if ctx.Err() != nil {
				code = "cancelled"
			}
			w.deferTasks(ctx, queue, remaining, w.now().Add(w.retryDelay), code)
			out.Deferred += taskItemCount(remaining)
			out.Failed++
			return out, nil
		}
		byRef := make(map[int]categorization.Verdict, len(verdicts))
		for _, v := range verdicts {
			byRef[v.Ref] = v
		}
		guidance, guidanceDigest := autoGuidance()
		nowDone := w.now()
		repo := repository.NewAICategorizationVerdictRepository(w.db)
		for i, task := range batch {
			v, ok := byRef[i]
			if !ok {
				v = categorization.Verdict{Ref: 0}
			} else {
				v.Ref = 0
			}
			v.AnalyzedCount = task.candidate.Count
			v.GuidanceDigest = guidanceDigest
			v.Guidance = guidance
			data, merr := json.Marshal(v)
			if merr != nil {
				return out, merr
			}
			saved := model.AICategorizationVerdict{
				UserID: claim.UserID, MerchantKey: task.cacheKey, Pattern: new(string(data)),
				CategoryID: 0, Confidence: v.Confidence, Provider: modelCtx.cat.Name(),
			}
			if v.CategorySlug != "" {
				if catID := slugs[v.CategorySlug]; catID != 0 {
					saved.CategoryID = catID
				}
			}
			if err := repo.Upsert(ctx, &saved); err != nil {
				w.deferTasks(ctx, queue, remaining, w.now().Add(w.retryDelay), "cache_save_failed")
				return out, fmt.Errorf("db: %w", err)
			}
			// Save guidance on the work item for traceable inspections; a
			// completed/failed race simply leaves the older snapshot.
			_ = queue.RecordGuidance(ctx, task.items, guidance, guidanceDigest, nowDone)
			if err := w.finishVerdictTask(ctx, queue, cats, slugs, claim.UserID, task, v, &out, runs); err != nil {
				return out, err
			}
			out.progress++
		}
		processed := map[*autoTask]bool{}
		for _, task := range batch {
			processed[task] = true
		}
		remaining = slices.DeleteFunc(remaining, func(task *autoTask) bool { return processed[task] })
		if len(remaining) > 0 {
			// One paid batch per account turn keeps tight budgets fair across
			// accounts: the next call goes to the least recently served account.
			w.deferTasks(ctx, queue, remaining, w.now(), "account_rotation")
			out.Deferred += taskItemCount(remaining)
		}
		return out, nil
	}
	return out, nil
}

type autoModelContext struct {
	signature string
	provider  *ResolvedProvider
	cat       categorization.Categorizer
}

func taskItemCount(tasks []*autoTask) int {
	n := 0
	for _, t := range tasks {
		n += len(t.items)
	}
	return n
}

func (w *AutoClassificationWorker) deferTasks(ctx context.Context, queue repository.ClassificationQueueRepository, tasks []*autoTask, availableAt time.Time, code string) {
	if len(tasks) == 0 {
		return
	}
	var items []model.ClassificationWorkItem
	for _, task := range tasks {
		items = append(items, task.items...)
	}
	_ = queue.Defer(context.WithoutCancel(ctx), items, availableAt, code, w.now())
}

func (w *AutoClassificationWorker) loadCategories(ctx context.Context, uid int64) (map[int64]model.Category, map[string]int64, []categorization.CategoryOption, error) {
	cats, err := repository.NewCategoryRepository(w.db).List(ctx, uid)
	if err != nil {
		return nil, nil, nil, err
	}
	byID := map[int64]model.Category{0: {Name: "Uncategorized"}}
	slugs := map[string]int64{}
	for _, c := range cats {
		if c.IsReconciliationCategory() {
			continue
		}
		byID[c.ID] = c
		slugs[c.Slug] = c.ID
	}
	options := make([]categorization.CategoryOption, 0, len(cats))
	for _, c := range cats {
		if c.IsReconciliationCategory() {
			continue
		}
		parent := ""
		if c.ParentID != nil {
			parent = byID[value(c.ParentID)].Slug
		}
		options = append(options, categorization.CategoryOption{Slug: c.Slug, Name: c.Name, Parent: parent})
	}
	return byID, slugs, options, nil
}

func (w *AutoClassificationWorker) loadRules(ctx context.Context, uid int64) ([]categorization.CompiledRule, error) {
	stored, err := repository.NewCategorizationRuleRepository(w.db).List(ctx, uid)
	if err != nil {
		return nil, err
	}
	return categorization.Compile(stored), nil
}

func (w *AutoClassificationWorker) loadAssetSymbols(ctx context.Context, rows []model.Transaction) (map[int64]string, error) {
	out := map[int64]string{}
	repo := repository.NewAssetRepository(w.db)
	for i := range rows {
		id := rows[i].AssetID
		if id == 0 || out[id] != "" {
			continue
		}
		a, err := repo.GetByID(ctx, id)
		if err != nil {
			return nil, err
		}
		out[id] = a.Symbol
	}
	return out, nil
}

func (w *AutoClassificationWorker) pairedLeg(ctx context.Context, uid, accountID, pairID int64) (*model.Transaction, error) {
	var row model.Transaction
	err := w.db.WithContext(ctx).
		Where("user_id = ? AND account_id = ? AND id = ? AND kind = ? AND deleted_at IS NULL", uid, accountID, pairID, model.KindTradeLeg).
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func (w *AutoClassificationWorker) localAutoDecision(row model.Transaction, rules []categorization.CompiledRule, cats map[int64]model.Category, splitIDs map[int64]bool, src repository.BankCategory) bool {
	if splitIDs[row.ID] || row.HiddenAt != nil || row.RestoredAfterUserDeleteAt != nil {
		return true
	}
	if row.Kind == model.KindOpeningBalance || row.Kind == model.KindAdjustment {
		return true
	}
	method := strings.ToLower(value(row.CategorizationMethod))
	if method == "manual" || method == "rule" || method == "history" {
		return true
	}
	if row.CategoryID != nil && row.CategorizationMethod == nil {
		return true
	}
	if method == "ai" && row.CategoryID != nil && row.ReviewedAt != nil {
		return true
	}
	if _, matched := categorization.Match(rules, &row); matched {
		return true
	}
	if row.Kind == model.KindFlow && (row.IsTransfer || row.TransferPairID != nil) {
		return true
	}
	if src.Product != "investment" && (bankTransfer(src.Primary, src.Detailed) || strings.EqualFold(src.Kind, "transfer") || strings.EqualFold(src.Subtype, "transfer")) {
		return true
	}
	if id := value(row.CategoryID); id != 0 {
		c, ok := cats[id]
		if !ok || c.IsReconciliationCategory() || strings.EqualFold(c.Slug, "transfer") || strings.EqualFold(cats[value(c.ParentID)].Slug, "transfer") {
			return true
		}
	}
	if strings.TrimSpace(value(row.MerchantName)) == "" && transactionClassificationName(&row) == "" {
		return true
	}
	return false
}

func autoPurposeKey(row model.Transaction, src repository.BankCategory, cats map[int64]model.Category) string {
	name := categorization.NormalizeMerchantKey(row.MerchantName, row.DescriptionClean)
	if name == "" {
		name = strings.ToUpper(transactionClassificationName(&row))
	}
	debit := row.Amount.IsNegative()
	base := []any{row.AccountID, row.AssetID, debit, name, classificationPurposeName(&row), src.Primary, src.Detailed, src.Product, src.Kind, src.Subtype, row.Kind, row.Source}
	if row.Kind == model.KindTradeLeg && row.TransferPairID != nil {
		base = []any{row.AccountID, row.Kind, "investment-pair", src.Primary, src.Detailed, src.Kind, src.Subtype}
	}
	return digest(base...)
}

func firstAutoBatch(tasks []*autoTask, options []categorization.CategoryOption, maxRows, maxChars int) []*autoTask {
	if len(tasks) == 0 {
		return nil
	}
	if maxRows <= 0 {
		maxRows = 1
	}
	if maxChars <= 0 {
		maxChars = categorization.MaxCompactPromptChars
	}
	account := tasks[0].accountID
	var selected []*autoTask
	candidates := make([]categorization.Candidate, 0, min(maxRows, len(tasks)))
	for _, task := range tasks {
		if task.accountID != account || len(selected) >= maxRows {
			continue
		}
		candidate := task.candidate
		candidate.Ref = len(candidates)
		trialCandidates := append(append([]categorization.Candidate(nil), candidates...), candidate)
		if len(selected) > 0 && len(categorization.BuildCompactPrompt(trialCandidates, options)) > maxChars {
			break
		}
		selected = append(selected, task)
		candidates = trialCandidates
	}
	return selected
}

func (w *AutoClassificationWorker) finishCachedTask(ctx context.Context, queue repository.ClassificationQueueRepository, cats map[int64]model.Category, slugs map[string]int64, uid int64, task *autoTask, cached *model.AICategorizationVerdict, out *autoAccountOutcome, runs *autoRunTracker) error {
	var v categorization.Verdict
	if cached.Pattern != nil && strings.TrimSpace(*cached.Pattern) != "" {
		_ = json.Unmarshal([]byte(*cached.Pattern), &v)
	}
	if v.CategorySlug == "" || v.NewName != "" || v.Parent != "" || w.threshold <= 0 || v.Confidence < w.threshold || slugs[v.CategorySlug] == 0 {
		items := task.items
		_, err := queue.Complete(ctx, items)
		if err != nil {
			return fmt.Errorf("db: %w", err)
		}
		return nil
	}
	v.Ref = 0
	return w.finishVerdictTask(ctx, queue, cats, slugs, uid, task, v, out, runs)
}

func (w *AutoClassificationWorker) finishVerdictTask(ctx context.Context, queue repository.ClassificationQueueRepository, cats map[int64]model.Category, slugs map[string]int64, uid int64, task *autoTask, v categorization.Verdict, out *autoAccountOutcome, runs *autoRunTracker) error {
	apply := v.CategorySlug != "" && v.NewName == "" && v.Parent == "" && w.threshold > 0 && v.Confidence >= w.threshold
	var target int64
	if apply {
		target = slugs[v.CategorySlug]
	}
	if target == 0 || strings.EqualFold(cats[target].Slug, "transfer") || strings.EqualFold(cats[value(cats[target].ParentID)].Slug, "transfer") || cats[target].IsReconciliationCategory() {
		// Abstention, low-confidence answer, transfer suggestion or new
		// category proposal stays visible for confirmation; never auto-create
		// or auto-apply it.
		if _, err := queue.Complete(ctx, task.items); err != nil {
			return fmt.Errorf("db: %w", err)
		}
		return nil
	}
	targetCat := cats[target]
	parentCat := cats[value(targetCat.ParentID)]
	income := model.IsIncomeCategory(&targetCat, &parentCat)
	limited := task.reportLimited
	if task.investment && income {
		if task.reportLimited && task.incomeSupported {
			limited = false
		} else if !task.incomeSupported {
			limited = true
		}
	}
	for _, row := range task.rows {
		if row.Kind == model.KindFlow && row.Amount.IsPositive() && !income {
			limited = true
		}
	}
	if limited {
		// Keep the model proposal cache for traceability but leave the
		// ambiguous or report-distorting row in the inbox for explicit review.
		if _, err := queue.Complete(ctx, task.items); err != nil {
			return fmt.Errorf("db: %w", err)
		}
		return nil
	}
	now := w.now()
	changed, stale, err := w.applyTask(ctx, uid, task, target, cats[target], now, runs)
	if err != nil {
		return fmt.Errorf("db: %w", err)
	}
	if stale {
		_ = queue.Defer(context.WithoutCancel(ctx), task.items, now, "stale_changed", now)
		out.Deferred += len(task.items)
		return nil
	}
	if changed > 0 {
		out.Applied += changed
		out.Reviewed += changed
	}
	if _, err := queue.Complete(ctx, task.items); err != nil {
		return fmt.Errorf("db: %w", err)
	}
	return nil
}

// applyTask locks every target row, verifies the snapshot the model saw is
// still current, and writes both legs/rows plus the undoable run in one DB
// transaction. A changed row returns stale=true without writing anything.
func (w *AutoClassificationWorker) applyTask(ctx context.Context, uid int64, task *autoTask, target int64, expectedCategory model.Category, now time.Time, runs *autoRunTracker) (changed int, stale bool, err error) {
	var usedRunID int64
	err = w.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		ids := make([]int64, 0, len(task.rows))
		snapshots := make(map[int64]time.Time, len(task.rows))
		for i := range task.rows {
			ids = append(ids, task.rows[i].ID)
			snapshots[task.rows[i].ID] = task.rows[i].UpdatedAt
		}
		var locked []model.Transaction
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("user_id = ? AND account_id = ? AND deleted_at IS NULL AND id IN ?", uid, task.accountID, ids).
			Order("id ASC").Find(&locked).Error; err != nil {
			return err
		}
		if len(locked) != len(ids) {
			stale = true
			return nil
		}
		for i := range locked {
			want, ok := snapshots[locked[i].ID]
			if !ok || !locked[i].UpdatedAt.Equal(want) {
				stale = true
				return nil
			}
			if locked[i].HiddenAt != nil || locked[i].RestoredAfterUserDeleteAt != nil {
				stale = true
				return nil
			}
		}
		var cat model.Category
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND deleted_at IS NULL", target).First(&cat).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				stale = true
				return nil
			}
			return err
		}
		if cat.Name != expectedCategory.Name || cat.Slug != expectedCategory.Slug || value(cat.ParentID) != value(expectedCategory.ParentID) || !cat.UpdatedAt.Equal(expectedCategory.UpdatedAt) {
			stale = true
			return nil
		}
		runRepo := repository.NewRuleApplyRunRepository(tx)
		txRepo := repository.NewTransactionRepository(tx)
		var changes []model.RuleApplyChange
		runID := runs.get(uid)
		for i := range locked {
			row := locked[i]
			method := "ai"
			reviewed := row.ReviewedAt
			if reviewed == nil {
				t := now
				reviewed = &t
			}
			already := row.CategoryID != nil && *row.CategoryID == target && value(row.CategorizationMethod) == method && row.ReviewedAt != nil
			if already {
				continue
			}
			change := model.ChangeFromTransaction(&row)
			row.CategoryID = new(target)
			row.CategorizationMethod = &method
			row.CategorizationRuleID = nil
			row.ReviewedAt = reviewed
			if err := txRepo.Update(ctx, &row); err != nil {
				return err
			}
			change.AppliedUpdatedAt = row.UpdatedAt
			changes = append(changes, change)
		}
		if len(changes) == 0 {
			return nil
		}
		if runID == 0 {
			run := &model.RuleApplyRun{UserID: uid, Scope: "auto"}
			if err := runRepo.Create(ctx, run); err != nil {
				return err
			}
			runID = run.ID
		}
		if err := runRepo.AddChanges(ctx, runID, changes); err != nil {
			return err
		}
		usedRunID = runID
		changed = len(changes)
		return nil
	})
	if err == nil && changed > 0 {
		runs.set(uid, usedRunID)
	}
	return changed, stale, err
}

func autoFailureCode(err error) string {
	switch {
	case errors.Is(err, AnalysisTimeout):
		return "timeout"
	case errors.Is(err, AnalysisLimited):
		return "rate_limited"
	case errors.Is(err, AnalysisQuota):
		return "quota"
	case errors.Is(err, AnalysisDenied):
		return "denied"
	case errors.Is(err, AnalysisInvalid):
		return "invalid_response"
	case errors.Is(err, AnalysisTruncated):
		return "truncated"
	case errors.Is(err, ErrCategorizationSettings):
		return "settings_unavailable"
	default:
		return "provider_unavailable"
	}
}
