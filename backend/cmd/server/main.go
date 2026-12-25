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
	"github.com/gregwym/offbook/backend/internal/service/jobs"
	"github.com/gregwym/offbook/backend/internal/service/notify"
	"github.com/gregwym/offbook/backend/internal/service/organize"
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
	if err := service.SettleStatements(context.Background(), gormDB); err != nil {
		log.Fatalf("settle statement balances: %v", err)
	}

	// One price service for the Refresh button and the job, so neither asks again
	// for what the other got today.
	priceSvc := prices.NewLiveService(gormDB, cfg.AlphaVantageAPIKey)
	r := router.NewWithOptions(cfg, gormDB, router.Options{Prices: priceSvc})

	// Background job runner (#359, ADR-0020). One in-app scheduler owns every
	// periodic maintenance task; each job logs its outcome and alerts the
	// Notifier on failure. Stops with the server context below. The M13
	// notifier (#360) is wired here: ntfy/webhook when configured, log-only
	// otherwise (see internal/service/notify.Build).
	schedulerCtx, stopScheduler := context.WithCancel(context.Background())
	defer stopScheduler()
	notifier := notify.Build(cfg, log.Printf)
	runner := jobs.NewRunner(log.Printf, notifier)

	// price-refresh (#338 Phase 3): background prices for users who opted
	// in via Settings (ADR-0014 §3 — background egress needs stored consent).
	settingsRepo := repository.NewUserSettingsRepository(gormDB)
	priceScheduler := prices.NewScheduler(priceSvc, settingsRepo.ListAutoRefreshUserIDs)
	runner.Register(jobs.Job{
		Name:         "price-refresh",
		Interval:     10 * time.Minute, // refreshes once a day; else only fills days the ledger newly needs
		InitialDelay: time.Minute,      // let boot settle before upstream calls
		Run: func(ctx context.Context) (string, error) {
			// RunOnce logs per-user detail and never aborts the pass on one
			// user's provider failure; the pass itself has no fatal error.
			priceScheduler.RunOnce(ctx)
			return "refresh pass complete", nil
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

	// Classification waits for work instead of a schedule: an owner's run or
	// new transactions (ADR 0043).
	aiCategorizeSum := sha256.Sum256([]byte(cfg.SessionSecret))
	aiCategorizeBox, err := crypto.NewSecretBox(aiCategorizeSum[:])
	if err != nil {
		log.Fatalf("ai categorize: secretbox: %v", err)
	}
	classifyTarget := service.NewGlobalAISettingsService(gormDB, aiCategorizeBox).ResolveCategorization
	organizer := organize.New(gormDB, classifyTarget, ai.NewPatternCategorizer, organize.Config{
		Batch: cfg.AICategorizeBatchSize, Threshold: cfg.AICategorizeConfidenceThreshold, DailyCalls: cfg.AICategorizeDailyBudget,
	})
	go organizer.Work(schedulerCtx)

	// improvements (ADR 0052): looks once a week for categories, tags and rules
	// worth changing. The database knows when the last look was, so this daily
	// pass mostly finds nobody due and a restart brings nothing forward.
	runner.Register(jobs.Job{
		Name:         "improvements",
		Interval:     24 * time.Hour,
		InitialDelay: 5 * time.Minute, // after the first bank sync
		Run: func(ctx context.Context) (string, error) {
			n, err := organizer.Review(ctx)
			return fmt.Sprintf("looked at %d ledger(s)", n), err
		},
	})

	// plaid-transaction-sync (#363, docs/ADR/0021): hourly polling
	// pass over every active plaid_item, since a Tailscale-private host
	// can't receive Plaid webhooks (ADR-0016). It has its own plaid.Service,
	// so the job doesn't share mutable state with the HTTP-facing one. No-op
	// when Plaid isn't configured on this instance.
	if cfg.PlaidConfigured() {
		plaidSyncSvc, err := plaidsvc.FromConfig(cfg, gormDB)
		if err != nil {
			log.Fatal(err)
		}
		plaidScheduler := plaidsvc.NewSyncScheduler(plaidSyncSvc, repository.NewPlaidItemRepository(gormDB), repository.NewAccountRepository(gormDB))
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
