package router

import (
	"context"
	"crypto/sha256"
	"log"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/build"
	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/crypto"
	"github.com/gregwym/offbook/backend/internal/handler"
	"github.com/gregwym/offbook/backend/internal/mcpserver"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ai"
	"github.com/gregwym/offbook/backend/internal/service/auth"
	"github.com/gregwym/offbook/backend/internal/service/household"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
	"github.com/gregwym/offbook/backend/internal/service/notify"
	plaidsvc "github.com/gregwym/offbook/backend/internal/service/plaid"
	"github.com/gregwym/offbook/backend/internal/service/prices"
	"github.com/gregwym/offbook/backend/internal/service/valuation"
)

func New(cfg config.Config, gormDB *gorm.DB) *gin.Engine {
	r := gin.New()
	r.Use(gin.LoggerWithConfig(gin.LoggerConfig{Skip: plaidSyncRequest}), requestRecovery(), corsMiddleware(cfg.FrontendURL))

	health := handler.NewHealthHandler(gormDB)

	// Auth: gates every domain route. SESSION_SECRET is required from M2.5+.
	authSvc := auth.NewService(
		repository.NewUserRepository(gormDB),
		repository.NewSessionRepository(gormDB),
		repository.NewInstanceConfigRepository(gormDB),
		cfg.SessionSecret,
	)
	authHandler := handler.NewAuthHandler(authSvc)

	userRepo := repository.NewUserRepository(gormDB)
	accountRepo := repository.NewAccountRepository(gormDB)
	plaidItemRepo := repository.NewPlaidItemRepository(gormDB)
	assetRepo := repository.NewAssetRepository(gormDB)
	positionRepo := repository.NewPositionRepository(gormDB)
	currentPositions := repository.NewCurrentPositionRepository(gormDB)
	priceRepo := repository.NewPriceRepository(gormDB)
	balanceObservationRepo := repository.NewBalanceObservationRepository(gormDB)
	valuationSvc := valuation.NewService(currentPositions, priceRepo, assetRepo, accountRepo)
	transactionRepo := repository.NewTransactionRepository(gormDB)

	// Reconciliation view + "needs attention" flag (#370): read-only over
	// transaction/observation repos, same PII-free shape as every service
	// outside pii_service.
	reconciliationSvc := service.NewReconciliationService(transactionRepo, balanceObservationRepo, accountRepo, cfg.ReconciliationFlagPercentThreshold)
	reconciliationHandler := handler.NewReconciliationHandler(reconciliationSvc)

	accountSvc := service.NewAccountService(gormDB, accountRepo, assetRepo, currentPositions).
		WithPlaidItemRepo(plaidItemRepo).
		WithValuation(valuationSvc).
		WithBalanceObservationRepo(balanceObservationRepo).
		WithReconciliation(reconciliationSvc)
	accountHandler := handler.NewAccountHandler(accountSvc)

	// PII flow: pii_repo is wired ONLY into pii_service, which is wired ONLY
	// into pii_handler. account_service / account_handler never see it.
	piiRepo := repository.NewPIIRepository(gormDB)
	piiSvc := service.NewPIIService(piiRepo, accountSvc)
	piiHandler := handler.NewPIIHandler(piiSvc)

	categoryRepo := repository.NewCategoryRepository(gormDB)
	ruleRepo := repository.NewCategorizationRuleRepository(gormDB)
	transactionSvc := service.NewTransactionService(transactionRepo, accountRepo, categoryRepo).
		WithRuleRepo(ruleRepo).
		WithJobRepo(repository.NewIngestionJobRepository(gormDB)).
		WithStatementPositions(gormDB, repository.NewAssetRepository(gormDB))
	transactionHandler := handler.NewTransactionHandler(transactionSvc)

	// Transfer matching (#371): deterministic cross-account pair proposals +
	// confirm/unlink. Read-only over transactionRepo like reconciliationSvc
	// above — no pii_repo, no new tables.
	transferMatchingSvc := service.NewTransferMatchingService(transactionRepo)
	transferHandler := handler.NewTransferHandler(transferMatchingSvc)

	tradeSvc := service.NewTradeService(gormDB, accountRepo, assetRepo, transactionRepo, positionRepo, priceRepo, userRepo)
	tradeHandler := handler.NewTradeHandler(tradeSvc)
	assetHandler := handler.NewAssetHandler(assetRepo)

	categorySvc := service.NewCategoryService(categoryRepo).WithDB(gormDB)
	categoryHandler := handler.NewCategoryHandler(categorySvc)

	ruleSvc := service.NewCategorizationRuleService(ruleRepo, categoryRepo).WithBulkApply(transactionRepo, gormDB).WithAccounts(accountRepo).WithVerdictThreshold(cfg.AICategorizeConfidenceThreshold)
	ruleHandler := handler.NewCategorizationRuleHandler(ruleSvc)

	// AI verdict cache (#366, ADR-0022 §6): read-only, populated by the
	// scheduled categorization job (main.go), surfaced here for the
	// frontend's "promote to rule" affordance.
	verdictSvc := service.NewAICategorizationVerdictService(repository.NewAICategorizationVerdictRepository(gormDB))
	verdictHandler := handler.NewAICategorizationVerdictHandler(verdictSvc)

	dashboardRepo := repository.NewDashboardRepository(gormDB)
	dashboardSvc := service.NewDashboardService(dashboardRepo, transactionRepo, userRepo, valuationSvc).WithAssetRepo(assetRepo)

	// Price refresh (ADR-0014): user-initiated, providers write into the
	// prices time series the valuation layer already reads. CoinGecko
	// covers crypto (Phase 1), Frankfurter/ECB covers fiat FX (Phase 2),
	// Stooq covers US equities/ETFs/funds keylessly (#372); AlphaVantage is
	// an opt-in reliability fallback for the same asset kinds when
	// ALPHA_VANTAGE_API_KEY is configured.
	priceProviders := []prices.Provider{prices.NewCoinGecko(), prices.NewFrankfurter(), prices.NewStooq()}
	if cfg.AlphaVantageConfigured() {
		priceProviders = append(priceProviders, prices.NewAlphaVantage(cfg.AlphaVantageAPIKey))
	}
	pricesSvc := prices.NewService(userRepo, positionRepo, assetRepo, priceRepo, priceProviders...).WithCoinbaseHistory(service.MaxDashboardTrendMonths)
	priceHandler := handler.NewPriceHandler(pricesSvc)

	budgetRepo := repository.NewBudgetRepository(gormDB)
	budgetSvc := service.NewBudgetService(budgetRepo, categoryRepo)
	budgetHandler := handler.NewBudgetHandler(budgetSvc)

	dashboardHandler := handler.NewDashboardHandler(dashboardSvc, budgetSvc)

	savingsGoalRepo := repository.NewSavingsGoalRepository(gormDB)
	savingsGoalSvc := service.NewSavingsGoalService(savingsGoalRepo, accountRepo)
	savingsGoalHandler := handler.NewSavingsGoalHandler(savingsGoalSvc)

	// Investments wiring removed per ADR-0013 — the snapshot table is gone.
	// Position-based allocation is served by /dashboard/allocation (personal,
	// #341) and /h/insights/allocation (household, #237).

	householdRepo := repository.NewHouseholdRepository(gormDB)
	memberRepo := repository.NewHouseholdMemberRepository(gormDB)
	householdSvc := household.NewService(
		householdRepo,
		memberRepo,
		repository.NewHouseholdInviteRepository(gormDB),
		repository.NewAccountShareRepository(gormDB),
		accountRepo,
		repository.NewInstanceConfigRepository(gormDB),
		userRepo,
		cfg.SessionSecret,
	).
		WithDB(gormDB).
		WithSharedBudgets(budgetSvc).
		WithSharedGoals(savingsGoalSvc)
	householdHandler := handler.NewHouseholdHandler(householdSvc)

	// Now that the household service exists, wire it into auth so the
	// /auth/signup-with-invite flow can consume tokens during signup
	// (see #145). authSvc is already constructed at the top of the func —
	// this just upgrades it with the invite acceptor.
	authSvc.WithInviteAcceptor(householdSvc)

	plaidSourceSvc := plaidsvc.NewSourceService(gormDB)

	householdInsightsRepo := repository.NewHouseholdAggregatorRepository(gormDB)
	aggregator := household.NewAggregator(
		householdInsightsRepo,
		householdRepo,
		valuationSvc,
	)
	aggregatorHandler := handler.NewHouseholdAggregatorHandler(aggregator, memberRepo)

	scopeSvc := service.NewScopeService(userRepo, memberRepo)
	scopeHandler := handler.NewScopeHandler(scopeSvc)

	// Plaid is optional — instances without PLAID_CLIENT_ID get an unconfigured
	// service that returns ErrNotConfigured for every call. Handler still
	// registers either way so the frontend gets a clear PLAID_NOT_CONFIGURED
	// error rather than a 404.
	plaidSyncErrRepo := repository.NewPlaidSyncErrorRepository(gormDB)
	// Item sync-error alerting (#360). A separate Throttled instance from the
	// one main.go builds for the job runner — each throttles on its own
	// subject strings ("Plaid item sync error: <id>" vs "offbook job failed:
	// <name>"), so independent throttle state is correct, not redundant.
	notifier := notify.Build(cfg, log.Printf)
	plaidSvc := newPlaidService(cfg, gormDB, plaidItemRepo, accountRepo, transactionRepo, plaidSyncErrRepo, assetRepo, positionRepo, piiSvc).WithRuleRepo(ruleRepo).WithNotifier(notifier)
	plaidHandler := handler.NewPlaidHandler(plaidSvc, cfg.PlaidEnv)

	// User settings: per-user AI provider config (Claude key, Ollama URL,
	// preferred provider). The Claude key is encrypted with a SecretBox
	// derived from SESSION_SECRET — no new operator secret.
	userSettingsSvc := newUserSettingsService(cfg, gormDB)
	ruleSvc.WithPatterns(userSettingsSvc, ai.NewPatternCategorizer, cfg.AICategorizeBatchSize)
	userSettingsHandler := handler.NewUserSettingsHandler(userSettingsSvc).WithModels(modelLister{userSettingsSvc})

	// AI statement import (ADR-0019) reuses the same per-user provider/key the
	// chat advisor resolves — extraction is just a different capability.
	transactionHandler.WithExtractorResolver(&extractorResolver{settings: userSettingsSvc, envKey: cfg.ClaudeAPIKey})

	// AI advisor: per-user provider resolution. The resolver reads user
	// settings; missing settings fall back to env-configured Claude. The
	// service still registers when nothing is configured (threads/list/
	// history work for past conversations) and SendMessage returns
	// ErrNoProvider until the user adds a key.
	aiBuilder := ai.NewContextBuilder(dashboardSvc, budgetSvc, savingsGoalSvc, categorySvc)
	aiSvc := ai.NewService(
		repository.NewAIThreadRepository(gormDB),
		repository.NewAIMessageRepository(gormDB),
		aiBuilder,
		&aiProviderResolver{settings: userSettingsSvc, envFallback: newAIProvider(cfg)},
	).WithHouseholdAccess(newAIHouseholdAccess(memberRepo, aggregator))
	aiHandler := handler.NewAIHandler(aiSvc, memberRepo)

	readKeys := auth.NewMCPKeyService(repository.NewMCPKeyRepository(gormDB), cfg.SessionSecret)
	reports := mcpReports{dashboard: dashboardSvc, budgets: budgetSvc, accounts: accountSvc, household: aggregator,
		positions: dashboardRepo, users: userRepo, assets: assetRepo, valuation: valuationSvc}
	mcp, err := mcpserver.NewHandler(mcpGrants{readKeys}, reports, mcpserver.Options{
		Version: build.Version, Logf: log.Printf,
		DebugTools: func(t *mcpserver.DebugTools) {
			registerDebugAccounts(t, accountSvc)
			registerDebugTransactions(t, transactionSvc)
			corrections := plaidsvc.NewCorrectionReceipts(gormDB)
			registerDebugReconciliation(t, reconciliationSvc, corrections)
			registerDebugPrices(t, accountSvc, positionRepo, priceRepo, transactionSvc)
			registerDebugPlans(t, budgetSvc, savingsGoalSvc)
			registerDebugCategories(t, categorySvc, ruleSvc, verdictSvc)
			registerDebugDashboard(t, dashboardSvc)
			registerDebugBalanceAt(t, accountSvc, householdInsightsRepo, transactionSvc, valuationSvc)
			registerDebugHousehold(t, memberRepo, householdSvc, aggregator)
			registerDebugAdvisor(t, memberRepo, aiSvc)
			registerDebugPreferences(t, userRepo, userSettingsSvc, scopeSvc, assetRepo, householdSvc)
			registerDebugImports(t, gormDB, transactionSvc)
			registerDebugHistory(t, gormDB, transferMatchingSvc)
			registerTransferActions(t, transferMatchingSvc)
			registerDebugSync(t, gormDB, plaidSvc)
			registerDebugPlaidArchive(t, plaidSourceSvc)
			registerCorrectionTools(t, corrections)
			registerRecords(t, corrections)
			registerDebugPlaidSource(t, plaidSvc)
		},
	})
	if err != nil {
		panic(err)
	}
	v1 := r.Group("/api/v1")
	{
		// Open routes — no session required.
		mcp.Register(v1)
		health.Register(v1)
		authHandler.RegisterPublic(v1)

		// Authenticated routes — session middleware gates everything below.
		secured := v1.Group("")
		secured.Use(auth.RequireSession(authSvc))
		authHandler.RegisterAuthenticated(secured)
		handler.NewMCPKeyHandler(readKeys).Register(secured)
		accountHandler.Register(secured)
		piiHandler.RegisterAccountRoutes(secured)
		reconciliationHandler.Register(secured)
		transactionHandler.Register(secured)
		transferHandler.Register(secured)
		tradeHandler.Register(secured)
		assetHandler.Register(secured)
		categoryHandler.Register(secured)
		ruleHandler.Register(secured)
		verdictHandler.Register(secured)
		dashboardHandler.Register(secured)
		priceHandler.Register(secured)
		budgetHandler.Register(secured)
		savingsGoalHandler.Register(secured)
		householdHandler.Register(secured)
		aggregatorHandler.Register(secured)
		scopeHandler.Register(secured)
		plaidHandler.Register(secured)
		handler.NewPlaidSourceHandler(plaidSourceSvc).Register(secured)
		aiHandler.Register(secured)
		userSettingsHandler.Register(secured)
	}

	return r
}

// newPlaidService returns a configured *plaidsvc.Service when the instance
// has PLAID_CLIENT_ID + PLAID_TOKEN_KEY, otherwise an unconfigured service
// whose Plaid-calling methods return ErrNotConfigured. The unconfigured one
// still gets the item and sync-error repos so the DB-only reads (list linked
// institutions, their sync errors, disconnect) keep working: an instance
// whose Plaid credentials were removed still shows which banks need a
// reconnect instead of a 503 (#641). Panics on a configured-but-broken
// secret key — config.Load() already validated key length, so this should
// be unreachable in practice.
func newPlaidService(
	cfg config.Config,
	gormDB *gorm.DB,
	itemRepo repository.PlaidItemRepository,
	acctRepo repository.AccountRepository,
	txRepo repository.TransactionRepository,
	syncErrRepo repository.PlaidSyncErrorRepository,
	assetRepo repository.AssetRepository,
	positionRepo repository.PositionRepository,
	piiSvc *service.PIIService,
) *plaidsvc.Service {
	if !cfg.PlaidConfigured() {
		return plaidsvc.NewService(nil, nil, itemRepo, nil, nil, syncErrRepo, nil, nil, nil, nil, nil)
	}
	client, err := plaidsvc.NewSDKClient(plaidsvc.Config{
		ClientID:    cfg.PlaidClientID,
		Secret:      cfg.PlaidSecret,
		Env:         cfg.PlaidEnv,
		RedirectURI: cfg.PlaidRedirectURI(),
	})
	if err != nil {
		panic("plaid: " + err.Error())
	}
	box, err := crypto.NewSecretBox(cfg.PlaidTokenKey)
	if err != nil {
		panic("plaid: secretbox: " + err.Error())
	}
	// Load PFC → category map once at startup. A DB failure here is fatal
	// because the rest of the app expects plaid_category_map to exist; if
	// the migration hasn't run, the operator needs to know immediately.
	mapper, err := plaidsvc.NewCategoryMapper(context.Background(), repository.NewPlaidCategoryMapRepository(gormDB))
	if err != nil {
		panic("plaid: load category map: " + err.Error())
	}
	return plaidsvc.NewService(
		client,
		box,
		itemRepo,
		acctRepo,
		txRepo,
		syncErrRepo,
		assetRepo,
		positionRepo,
		piiSvc,
		mapper,
		gormDB,
	)
}

// newAIProvider returns the env-configured Claude provider when
// CLAUDE_API_KEY is set, otherwise nil. The AI service treats a nil
// provider as "send disabled" and returns ErrNoProvider.
//
// This is the fallback path: per-user settings take precedence (see
// aiProviderResolver below). The env default keeps the single-tenant
// local-deploy story working without anyone visiting Settings.
func newAIProvider(cfg config.Config) ai.Provider {
	if !cfg.ClaudeConfigured() {
		return nil
	}
	p, err := ai.NewClaudeProvider(ai.ClaudeConfig{APIKey: cfg.ClaudeAPIKey})
	if err != nil {
		// Misconfigured key (empty after validation). Fall through to
		// "no provider" rather than panicking at boot — the operator can
		// fix and reload without restarting if they need to.
		return nil
	}
	return p
}

// newUserSettingsService derives a SecretBox key from SESSION_SECRET via
// SHA-256 (SESSION_SECRET is hex-encoded in operator config but the
// existing auth code treats it as raw bytes — hashing normalizes either
// shape to 32 bytes for AES-256). One SecretBox per process; the cipher
// is concurrent-safe.
func newUserSettingsService(cfg config.Config, gormDB *gorm.DB) *service.UserSettingsService {
	sum := sha256.Sum256([]byte(cfg.SessionSecret))
	box, err := crypto.NewSecretBox(sum[:])
	if err != nil {
		// SESSION_SECRET is required from M2.5+; the only way NewSecretBox
		// fails here is a panic-worthy bug (it accepts 32 bytes and we
		// just gave it exactly that).
		panic("user_settings: secretbox: " + err.Error())
	}
	return service.NewUserSettingsService(repository.NewUserSettingsRepository(gormDB), box)
}

// aiProviderResolver maps a userID to the right Provider for SendMessage.
// Looks up per-user settings first; falls back to the env-configured
// provider when nothing user-specific is set.
type aiProviderResolver struct {
	settings    *service.UserSettingsService
	envFallback ai.Provider
}

func (r *aiProviderResolver) For(ctx context.Context, userID int64) (ai.Provider, error) {
	resolved, err := r.settings.Resolve(ctx, userID)
	if err != nil {
		return nil, err
	}
	// Endpoint + token are the unified per-protocol settings (#354 follow-up):
	// an empty endpoint falls back to each provider's default, an empty token
	// either uses the env fallback (claude) or omits the bearer header (openai,
	// for proxies that authenticate otherwise).
	switch resolved.Provider {
	case "ollama":
		// Ollama needs no token; an empty endpoint uses the provider default.
		return ai.NewOllamaProvider(ai.OllamaConfig{BaseURL: resolved.Endpoint}), nil
	case "openai":
		return ai.NewOpenAIProvider(ai.OpenAIConfig{
			APIKey:  resolved.Token,
			BaseURL: resolved.Endpoint,
		}), nil
	case "claude":
		fallthrough
	default:
		if resolved.Token == "" {
			// No user token → env-configured provider (default endpoint).
			return r.envFallback, nil
		}
		p, err := ai.NewClaudeProvider(ai.ClaudeConfig{
			APIKey:   resolved.Token,
			Endpoint: resolved.Endpoint,
		})
		if err != nil {
			return r.envFallback, nil
		}
		return p, nil
	}
}

// modelLister asks the saved provider for its models with the saved
// endpoint and token (#954). Ollama and a Claude setup without a token have
// no list; the Settings page keeps the free-text field.
type modelLister struct{ settings *service.UserSettingsService }

func (m modelLister) Models(ctx context.Context, userID int64) ([]string, error) {
	resolved, err := m.settings.Resolve(ctx, userID)
	if err != nil {
		return nil, err
	}
	switch resolved.Provider {
	case "openai":
		return ai.NewOpenAIProvider(ai.OpenAIConfig{APIKey: resolved.Token, BaseURL: resolved.Endpoint}).Models(ctx)
	case "claude":
		p, err := ai.NewClaudeProvider(ai.ClaudeConfig{APIKey: resolved.Token, Endpoint: resolved.Endpoint})
		if err != nil {
			return nil, service.ErrModelList
		}
		return p.Models(ctx)
	}
	return nil, service.ErrModelList
}

// extractorResolver maps a userID to the document extractor backed by their
// configured AI provider (ADR-0019 §6), mirroring aiProviderResolver. Claude
// is implemented; Ollama-vision extraction is a fast-follow, so an Ollama user
// gets (nil, nil) → the handler reports AI_IMPORT_UNAVAILABLE. Returns
// (nil, nil) whenever no usable key is configured (user or env).
type extractorResolver struct {
	settings *service.UserSettingsService
	envKey   string // CLAUDE_API_KEY fallback for single-tenant deploys
}

func (r *extractorResolver) For(ctx context.Context, userID int64) (ingestion.Extractor, error) {
	resolved, err := r.settings.Resolve(ctx, userID)
	if err != nil {
		return nil, err
	}
	switch resolved.Provider {
	case "ollama":
		// Local vision extraction is an ADR-0019 fast-follow.
		return nil, nil
	case "openai":
		// OpenAI-compatible document extraction is a #354 fast-follow, same
		// posture as ollama: handler reports AI_IMPORT_UNAVAILABLE.
		return nil, nil
	case "claude":
		fallthrough
	default:
		key := resolved.Token
		if key == "" {
			key = r.envKey
		}
		if key == "" {
			return nil, nil
		}
		ex, err := ai.NewClaudeExtractor(ai.ClaudeConfig{APIKey: key, Endpoint: resolved.Endpoint})
		if err != nil {
			return nil, nil
		}
		return ex, nil
	}
}

func corsMiddleware(origin string) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Access-Control-Allow-Origin", origin)
		c.Header("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
		c.Header("Access-Control-Allow-Headers", "Content-Type, Authorization")
		c.Header("Access-Control-Allow-Credentials", "true")

		if c.Request.Method == "OPTIONS" {
			c.AbortWithStatus(204)
			return
		}
		c.Next()
	}
}
