package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gregwym/offbook/backend/internal/backup"
	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/crypto"
	"github.com/gregwym/offbook/backend/internal/db"
	"github.com/gregwym/offbook/backend/internal/logging"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/router"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ai"
	"github.com/gregwym/offbook/backend/internal/service/diskspace"
	"github.com/gregwym/offbook/backend/internal/service/household"
	"github.com/gregwym/offbook/backend/internal/service/jobs"
	"github.com/gregwym/offbook/backend/internal/service/notify"
	plaidsvc "github.com/gregwym/offbook/backend/internal/service/plaid"
	"github.com/gregwym/offbook/backend/internal/service/prices"
)

func main() {
	logging.Init()

	cfg := config.MustLoad()

	// "server backup" takes one dump and exits.
	if len(os.Args) == 2 && os.Args[1] == "backup" {
		path, err := backup.Run(context.Background(), cfg.DatabaseURL, cfg.BackupDir)
		if err != nil {
			log.Fatalf("backup: %v", err)
		}
		fmt.Println(path)
		return
	}

	if cfg.SessionSecret == "" {
		log.Fatal("SESSION_SECRET is empty — required from M2.5+. Generate with: openssl rand -hex 32")
	}

	gormDB, err := db.Open(cfg.DatabaseURL)
	if err != nil {
		log.Fatalf("db open: %v", err)
	}
	defer func() {
		if cerr := db.Close(gormDB); cerr != nil {
			log.Printf("db close: %v", cerr)
		}
	}()

	if cfg.MigrationsPath != "" {
		var beforeUpgrade func() error
		if cfg.BackupDir != "" {
			beforeUpgrade = func() error {
				path, err := backup.Run(context.Background(), cfg.DatabaseURL, cfg.BackupDir)
				if err == nil {
					log.Printf("backed up the database to %s before migrating", path)
				}
				return err
			}
		}
		if err := db.RunMigrations(cfg.DatabaseURL, cfg.MigrationsPath, beforeUpgrade); err != nil {
			log.Fatalf("migrations: %v", err)
		}
	}
	if _, err := service.RecoverInterruptedImports(context.Background(), repository.NewIngestionJobRepository(gormDB), time.Now().UTC()); err != nil {
		log.Fatalf("recover interrupted imports: %v", err)
	}

	r := router.New(cfg, gormDB)

	// Background job runner (#359, ADR-0020). One in-app scheduler owns every
	// periodic maintenance task; each job logs its outcome and alerts the
	// Notifier on failure. Stops with the server context below. The M13
	// notifier (#360) is wired here: ntfy/webhook when configured, log-only
	// otherwise (see internal/service/notify.Build).
	schedulerCtx, stopScheduler := context.WithCancel(context.Background())
	defer stopScheduler()
	notifier := notify.Build(cfg, log.Printf)
	runner := jobs.NewRunner(log.Printf, notifier)

	// price-refresh (#338 Phase 3): daily background pass over users who opted
	// in via Settings (ADR-0014 §3 — background egress needs stored consent).
	settingsRepo := repository.NewUserSettingsRepository(gormDB)
	// Stooq covers US equities/ETFs/funds keylessly (#372); AlphaVantage is
	// an opt-in reliability fallback for the same asset kinds when
	// ALPHA_VANTAGE_API_KEY is configured.
	priceProviders := []prices.Provider{prices.NewCoinGecko(), prices.NewFrankfurter(), prices.NewStooq()}
	if cfg.AlphaVantageConfigured() {
		priceProviders = append(priceProviders, prices.NewAlphaVantage(cfg.AlphaVantageAPIKey))
	}
	priceScheduler := prices.NewScheduler(
		prices.NewService(
			repository.NewUserRepository(gormDB),
			repository.NewPositionRepository(gormDB),
			repository.NewAssetRepository(gormDB),
			repository.NewPriceRepository(gormDB),
			priceProviders...,
		).WithCoinbaseHistory(service.MaxDashboardTrendMonths),
		settingsRepo.ListAutoRefreshUserIDs,
	)
	runner.Register(jobs.Job{
		Name:         "price-refresh",
		Interval:     24 * time.Hour,
		InitialDelay: time.Minute, // let boot settle before upstream calls
		Run: func(ctx context.Context) (string, error) {
			// RunOnce logs per-user detail and never aborts the pass on one
			// user's provider failure; the pass itself has no fatal error.
			priceScheduler.RunOnce(ctx)
			return "refresh pass complete", nil
		},
	})

	// household-purge (#359): grace-period purge is a privacy promise
	// (ADR-0007) — it must run without the owner remembering the CLI.
	runner.Register(jobs.Job{
		Name:         "household-purge",
		Interval:     24 * time.Hour,
		InitialDelay: time.Minute,
		Run: func(ctx context.Context) (string, error) {
			res, err := household.RunPurge(ctx, gormDB, time.Now())
			if err != nil {
				return "", err
			}
			if res.MembersPurged == 0 && res.SharesDeleted == 0 {
				return "nothing to purge", nil
			}
			return fmt.Sprintf("purged %d members, removed %d account_shares",
				res.MembersPurged, res.SharesDeleted), nil
		},
	})

	// ingestion-jobs-purge (#337): reclaim abandoned AI-import staging payloads
	// (status='extracted' past retention) so their JSONB doesn't accumulate.
	runner.Register(jobs.Job{
		Name:         "ingestion-jobs-purge",
		Interval:     24 * time.Hour,
		InitialDelay: time.Minute,
		Run: func(ctx context.Context) (string, error) {
			res, err := service.PurgeStaleAIStaging(ctx, gormDB, time.Now(), service.DefaultAIStagingRetention)
			if err != nil {
				return "", err
			}
			if res.JobsPurged == 0 {
				return "nothing to purge", nil
			}
			return fmt.Sprintf("purged %d stale AI-staging job(s)", res.JobsPurged), nil
		},
	})

	// Commit-driven automatic classification (#977): the old 24-hour daily
	// classifier job is retired. Ledger/sync/import/manual write paths persist
	// work items in the same transaction and wake this background worker;
	// Plaid's hourly polling above remains unchanged.
	aiCategorizeSum := sha256.Sum256([]byte(cfg.SessionSecret))
	aiCategorizeBox, err := crypto.NewSecretBox(aiCategorizeSum[:])
	if err != nil {
		log.Fatalf("ai categorize: secretbox: %v", err)
	}
	classifyTarget := service.NewGlobalAISettingsService(gormDB, aiCategorizeBox).ResolveCategorization
	analysisRules := service.NewCategorizationRuleService(
		repository.NewCategorizationRuleRepository(gormDB),
		repository.NewCategoryRepository(gormDB),
	).WithBulkApply(repository.NewTransactionRepository(gormDB), gormDB).
		WithVerdictThreshold(cfg.AICategorizeConfidenceThreshold).
		WithPatterns(classifyTarget, ai.NewPatternCategorizer, cfg.AICategorizeBatchSize)
	autoWorker := service.NewAutoClassificationWorker(
		gormDB, ai.NewPatternCategorizer, cfg.AICategorizeBatchSize,
		cfg.AICategorizeDailyBudget, cfg.AICategorizeConfidenceThreshold,
	).WithTarget(classifyTarget).WithAnalysisRules(analysisRules)
	if recovered, rerr := autoWorker.Recover(context.Background()); rerr != nil {
		log.Printf("[job] ai-auto-classification: recover: %v", rerr)
	} else if recovered > 0 {
		log.Printf("[job] ai-auto-classification: recovered %d unfinished item(s)", recovered)
	}
	go runAutoClassification(schedulerCtx, autoWorker, log.Printf)

	// plaid-transaction-sync (#363, docs/ADR/0021): hourly polling
	// pass over every active plaid_item, since a Tailscale-private host
	// can't receive Plaid webhooks (ADR-0016). Builds its own plaid.Service
	// instance — the same construction router.go's newPlaidService and
	// cmd/plaid-resync already duplicate — so the job runner doesn't share
	// mutable state with the HTTP-facing service. No-op when Plaid isn't
	// configured on this instance.
	if cfg.PlaidConfigured() {
		plaidClient, err := plaidsvc.NewSDKClient(plaidsvc.Config{
			ClientID:    cfg.PlaidClientID,
			Secret:      cfg.PlaidSecret,
			Env:         cfg.PlaidEnv,
			RedirectURI: cfg.PlaidRedirectURI(),
		})
		if err != nil {
			log.Fatalf("plaid: sdk client: %v", err)
		}
		plaidBox, err := crypto.NewSecretBox(cfg.PlaidTokenKey)
		if err != nil {
			log.Fatalf("plaid: secretbox: %v", err)
		}
		plaidMapper, err := plaidsvc.NewCategoryMapper(context.Background(), repository.NewPlaidCategoryMapRepository(gormDB))
		if err != nil {
			log.Fatalf("plaid: load category map: %v", err)
		}
		plaidAccountRepo := repository.NewAccountRepository(gormDB)
		plaidAssetRepo := repository.NewAssetRepository(gormDB)
		plaidPositionRepo := repository.NewPositionRepository(gormDB)
		plaidPiiSvc := service.NewPIIService(
			repository.NewPIIRepository(gormDB),
			service.NewAccountService(gormDB, plaidAccountRepo, plaidAssetRepo, plaidPositionRepo),
		)
		plaidItemRepo := repository.NewPlaidItemRepository(gormDB)
		plaidSyncSvc := plaidsvc.NewService(
			plaidClient, plaidBox, plaidItemRepo, plaidAccountRepo,
			repository.NewTransactionRepository(gormDB),
			repository.NewPlaidSyncErrorRepository(gormDB),
			plaidAssetRepo, plaidPositionRepo, plaidPiiSvc, plaidMapper, gormDB,
		).WithRuleRepo(repository.NewCategorizationRuleRepository(gormDB)).
			WithNotifier(notify.Build(cfg, log.Printf))

		plaidScheduler := plaidsvc.NewSyncScheduler(plaidSyncSvc, plaidItemRepo, plaidAccountRepo)
		job := plaidSyncJob(plaidScheduler)
		runner.Register(job)
		log.Printf("[job] %s: registered interval=%s initial_delay=%s", job.Name, job.Interval, job.InitialDelay)
	}

	// description-clean-backfill (#588): rows imported before the insert hook
	// cleaned bank strings get a description_clean, so Top merchants and
	// Recurring group them too. Idempotent; a no-op once every row is done.
	runner.Register(jobs.Job{
		Name:         "description-clean-backfill",
		Interval:     24 * time.Hour,
		InitialDelay: 30 * time.Second,
		Run: func(ctx context.Context) (string, error) {
			n, err := repository.BackfillDescriptionClean(ctx, gormDB)
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("cleaned %d descriptions", n), nil
		},
	})

	if cfg.BackupDir != "" {
		runner.Register(jobs.Job{
			Name:         "database-backup",
			Interval:     24 * time.Hour,
			InitialDelay: 10 * time.Minute,
			Run: func(ctx context.Context) (string, error) {
				return backup.Run(ctx, cfg.DatabaseURL, cfg.BackupDir)
			},
		})
	}

	// disk-space-check (#360): a full data volume degrades silently otherwise
	// (Postgres refuses writes, backups fail) — alert well before that.
	runner.Register(jobs.Job{
		Name:         "disk-space-check",
		Interval:     6 * time.Hour,
		InitialDelay: 2 * time.Minute,
		Run: func(ctx context.Context) (string, error) {
			free, err := diskspace.FreePercent(cfg.DiskCheckPath)
			if err != nil {
				return "", fmt.Errorf("check disk space: %w", err)
			}
			if free < cfg.LowDiskThresholdPercent {
				return "", fmt.Errorf("low disk space: %.1f%% free on %s (threshold %.1f%%)", free, cfg.DiskCheckPath, cfg.LowDiskThresholdPercent)
			}
			return fmt.Sprintf("%.1f%% free on %s", free, cfg.DiskCheckPath), nil
		},
	})

	runner.Start(schedulerCtx)

	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           r,
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		log.Printf("offbook backend listening on %s", srv.Addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("server exited: %v", err)
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit
	log.Println("shutting down...")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		log.Printf("server shutdown: %v", err)
	}
}

func plaidSyncJob(plaidScheduler *plaidsvc.SyncScheduler) jobs.Job {
	return jobs.Job{
		Name:         "plaid-transaction-sync",
		Interval:     time.Hour,
		FixedRate:    true,
		InitialDelay: 3 * time.Minute,
		Run: func(ctx context.Context) (outcome string, err error) {
			defer func() {
				if recover() != nil {
					err = errors.New("plaid sync scheduler: panic")
				}
			}()
			res := plaidScheduler.RunOnce(ctx)
			return fmt.Sprintf("synced %d, skipped %d, failed %d (accounts failed %d, holdings failed %d)",
				res.Synced, res.Skipped, res.Failed, res.AccountsFailed, res.HoldingsFailed), nil
		},
	}
}

func runAutoClassification(ctx context.Context, worker *service.AutoClassificationWorker, logf func(string, ...any)) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		res, err := worker.RunOnce(ctx)
		if err != nil {
			logf("[job] ai-auto-classification: %v", err)
		} else if res.Accounts > 0 || res.Calls > 0 || res.Applied > 0 || res.Deferred > 0 {
			logf("[job] ai-auto-classification: accounts=%d calls=%d applied=%d reviewed=%d deferred=%d pending=%d",
				res.Accounts, res.Calls, res.Applied, res.Reviewed, res.Deferred, res.Pending)
		}
		select {
		case <-ctx.Done():
			return
		case <-service.ClassificationWake():
		case <-ticker.C:
		}
	}
}
