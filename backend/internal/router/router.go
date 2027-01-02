package router

import (
	"crypto/sha256"
	"log"
	"net/http"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/build"
	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/crypto"
	"github.com/gregwym/offbook/backend/internal/handler"
	"github.com/gregwym/offbook/backend/internal/mcpserver"
	"github.com/gregwym/offbook/backend/internal/mcptools"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ai"
	"github.com/gregwym/offbook/backend/internal/service/auth"
	"github.com/gregwym/offbook/backend/internal/service/household"
	"github.com/gregwym/offbook/backend/internal/service/organize"
	plaidsvc "github.com/gregwym/offbook/backend/internal/service/plaid"
	"github.com/gregwym/offbook/backend/internal/service/prices"
	"github.com/gregwym/offbook/backend/internal/service/records"
	"github.com/gregwym/offbook/backend/internal/service/valuation"
)

type Options struct {
	// AISampleTransport replaces the HTTP transport for the fixed
	// classification preview. Nil keeps the real network transport; tests use
	// it to capture the real serialized request without network access.
	AISampleTransport http.RoundTripper
	// Prices is shared with the background job. Nil builds its own.
	Prices *prices.Service
}

func New(cfg config.Config, gormDB *gorm.DB) *gin.Engine {
	return NewWithOptions(cfg, gormDB, Options{})
}

func NewWithOptions(cfg config.Config, gormDB *gorm.DB, opts Options) *gin.Engine {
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
	userRepo := repository.NewUserRepository(gormDB)
	authHandler := handler.NewAuthHandler(authSvc).WithUsers(userRepo)
	accountRepo := repository.NewAccountRepository(gormDB)
	plaidItemRepo := repository.NewPlaidItemRepository(gormDB)
	assetRepo := repository.NewAssetRepository(gormDB)
	currentPositions := repository.NewCurrentPositionRepository(gormDB)
	priceRepo := repository.NewPriceRepository(gormDB)
	balanceObservationRepo := repository.NewBalanceObservationRepository(gormDB)
	valuationSvc := valuation.NewService(currentPositions, priceRepo, assetRepo, accountRepo)
	transactionRepo := repository.NewTransactionRepository(gormDB)

	// Reconciliation view + "needs attention" flag (#370): read-only over
	// transaction/observation repos.
	reconciliationSvc := service.NewReconciliationService(transactionRepo, balanceObservationRepo, accountRepo, cfg.ReconciliationFlagPercentThreshold).WithDB(gormDB)
	reconciliationHandler := handler.NewReconciliationHandler(reconciliationSvc)

	accountSvc := service.NewAccountService(gormDB, accountRepo, assetRepo, currentPositions).
		WithPlaidItemRepo(plaidItemRepo).
		WithValuation(valuationSvc).
		WithBalanceObservationRepo(balanceObservationRepo).
		WithReconciliation(reconciliationSvc)
	accountHandler := handler.NewAccountHandler(accountSvc)
	loanSvc := service.NewLoanService(gormDB, accountRepo)

	categoryRepo := repository.NewCategoryRepository(gormDB)
	ruleRepo := repository.NewCategorizationRuleRepository(gormDB)
	transactionSvc := service.NewTransactionService(transactionRepo, accountRepo, categoryRepo).
		WithJobRepo(repository.NewIngestionJobRepository(gormDB)).
		WithStatementPositions(gormDB, repository.NewAssetRepository(gormDB))
	transactionHandler := handler.NewTransactionHandler(transactionSvc)

	tradeSvc := service.NewTradeService(gormDB, accountRepo, assetRepo)
	tradeHandler := handler.NewTradeHandler(tradeSvc)
	assetHandler := handler.NewAssetHandler(assetRepo)

	categorySvc := service.NewCategoryService(gormDB)
	categoryHandler := handler.NewCategoryHandler(categorySvc)

	ruleSvc := service.NewCategorizationRuleService(ruleRepo, categoryRepo).WithBulkApply(transactionRepo, gormDB).WithAccounts(accountRepo)
	ruleHandler := handler.NewCategorizationRuleHandler(ruleSvc)

	dashboardRepo := repository.NewDashboardRepository(gormDB)
	dashboardSvc := service.NewDashboardService(dashboardRepo, valuationSvc)

	// Price refresh (ADR-0014): user-initiated, providers write into the
	// prices time series the valuation layer already reads.
	pricesSvc := opts.Prices
	if pricesSvc == nil {
		pricesSvc = prices.NewLiveService(gormDB, cfg.AlphaVantageAPIKey)
	}
	priceHandler := handler.NewPriceHandler(pricesSvc)

	budgetRepo := repository.NewBudgetRepository(gormDB)
	budgetSvc := service.NewBudgetService(budgetRepo, categoryRepo)
	savingsGoalRepo := repository.NewSavingsGoalRepository(gormDB)
	savingsGoalSvc := service.NewSavingsGoalService(savingsGoalRepo, accountRepo)

	householdSvc := household.NewService(gormDB, cfg.SessionSecret)
	householdHandler := handler.NewHouseholdHandler(householdSvc)
	authSvc.WithInviteAcceptor(householdSvc)
	scopeHandler := handler.NewScopeHandler(service.NewScopeService(userRepo, repository.NewHouseholdRepository(gormDB)))

	// Reports and plans serve a person or a household. Books picks which.
	books := handler.NewBooks(householdSvc.Book)
	transactionHandler.WithBooks(books)
	budgetHandler := handler.NewBudgetHandler(budgetSvc, books)
	savingsGoalHandler := handler.NewSavingsGoalHandler(savingsGoalSvc, books)
	dashboardHandler := handler.NewDashboardHandler(dashboardSvc, books)
	reportsHandler := handler.NewReportsHandler(dashboardSvc, books)

	plaidSourceSvc := plaidsvc.NewSourceService(gormDB)

	// Plaid is optional — instances without PLAID_CLIENT_ID get an unconfigured
	// service that returns ErrNotConfigured for every call. Handler still
	// registers either way so the frontend gets a clear PLAID_NOT_CONFIGURED
	// error rather than a 404.
	plaidSvc, err := plaidsvc.FromConfig(cfg, gormDB)
	if err != nil {
		panic(err)
	}
	plaidHandler := handler.NewPlaidHandler(plaidSvc, cfg.PlaidEnv)

	userSettingsSvc := service.NewUserSettingsService(repository.NewUserSettingsRepository(gormDB))
	// AI keys are encrypted with a key derived from SESSION_SECRET, so the
	// operator manages no extra secret.
	settingsSum := sha256.Sum256([]byte(cfg.SessionSecret))
	settingsBox, err := crypto.NewSecretBox(settingsSum[:])
	if err != nil {
		panic("global ai settings: secretbox: " + err.Error())
	}
	globalAISvc := service.NewGlobalAISettingsService(gormDB, settingsBox).
		WithClassificationSample(ai.NewPatternCategorizerWithTransport, opts.AISampleTransport).
		WithModelCatalogReader(ai.ModelCatalogReader{})
	organizeSvc := organize.New(gormDB, globalAISvc.ResolveCategorization, ai.NewPatternCategorizer, organize.Config{
		Batch: cfg.AICategorizeBatchSize, Threshold: cfg.AICategorizeConfidenceThreshold, DailyCalls: cfg.AICategorizeDailyBudget,
	})
	savedReportSvc := service.NewSavedReportService(repository.NewSavedReportRepository(gormDB))
	userSettingsHandler := handler.NewUserSettingsHandler(userSettingsSvc).WithSavedReports(savedReportSvc)
	savedReportHandler := handler.NewSavedReportHandler(savedReportSvc)
	globalAIHandler := handler.NewGlobalAISettingsHandler(globalAISvc)

	transactionHandler.WithGlobalAI(globalAISvc)

	mcpKeys := auth.NewMCPKeyService(repository.NewMCPKeyRepository(gormDB), cfg.SessionSecret)
	mcp := mcpserver.NewHandler(mcpserver.Options{
		Version: build.Version, Instructions: mcptools.Instructions, Keys: mcpKeys, Logf: log.Printf,
		Tools: mcptools.New(mcptools.Sources{
			DB: gormDB, Accounts: accountSvc, Transactions: transactionSvc, Reconcile: reconciliationSvc,
			Categories: categorySvc, Rules: ruleSvc, Organize: organizeSvc, Budgets: budgetSvc, Goals: savingsGoalSvc,
			Dashboard: dashboardSvc, Settings: userSettingsSvc, Household: householdSvc, Conversations: repository.NewConversationRepository(gormDB),
			Plaid: plaidSvc, Originals: plaidSourceSvc, Prices: pricesSvc, Valuation: valuationSvc,
			Users: userRepo, Assets: assetRepo, Positions: currentPositions, PriceHistory: priceRepo, Reports: dashboardRepo,
			Loans: loanSvc,
		}),
	})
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
		handler.NewMCPKeyHandler(mcpKeys).Register(secured)
		accountHandler.Register(secured)
		handler.NewLoanHandler(loanSvc).Register(secured)
		reconciliationHandler.Register(secured)
		transactionHandler.Register(secured)
		tradeHandler.Register(secured)
		assetHandler.Register(secured)
		categoryHandler.Register(secured)
		ruleHandler.Register(secured)
		handler.NewOrganizeHandler(organizeSvc).Register(secured)
		dashboardHandler.Register(secured)
		reportsHandler.Register(secured)
		priceHandler.Register(secured)
		budgetHandler.Register(secured)
		savingsGoalHandler.Register(secured)
		householdHandler.Register(secured)
		scopeHandler.Register(secured)
		plaidHandler.Register(secured)
		handler.NewChangeHandler(records.New(gormDB, householdSvc.Book)).Register(secured)
		handler.NewSourceRecordHandler(plaidSourceSvc).Register(secured)
		userSettingsHandler.Register(secured)
		savedReportHandler.Register(secured)
		handler.NewServerSettingsHandler(service.NewServerSettingsService(repository.NewInstanceConfigRepository(gormDB), userRepo)).Register(secured)
		globalAIHandler.Register(secured)
	}

	return r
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
