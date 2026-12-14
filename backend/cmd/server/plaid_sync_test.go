package main

import (
	"context"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/jobs"
	"github.com/gregwym/offbook/backend/internal/service/plaid"
)

type timedItems struct {
	repository.PlaidItemRepository
	launch time.Time
	calls  []time.Duration
}

func (i *timedItems) ListAllActive(context.Context) ([]model.PlaidItem, error) {
	i.calls = append(i.calls, time.Since(i.launch))
	time.Sleep(20 * time.Second)
	return nil, nil
}

func TestPlaidSyncJob_Hourly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		items := &timedItems{launch: time.Now()}
		runner := jobs.NewRunner(t.Logf, nil)
		runner.Register(plaidSyncJob(plaid.NewSyncScheduler(nil, items, nil)))
		runner.Start(ctx)

		time.Sleep(125 * time.Minute)
		cancel()
		time.Sleep(2 * time.Hour)
		synctest.Wait()

		want := []time.Duration{3 * time.Minute, 63 * time.Minute, 123 * time.Minute}
		if !slices.Equal(items.calls, want) {
			t.Fatalf("polls at %v, want %v", items.calls, want)
		}
	})
}
