package service_test

import (
	"context"
	"sync"
	"testing"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// TestCommitJob_ConcurrentUsersIsolated commits two users' staged statements
// at the same time against the same real test database. Each user has their
// own account, staged job and synthetic rows; both commits must complete with
// the full row count and each account/user must keep only its own rows.
func TestCommitJob_ConcurrentUsersIsolated(t *testing.T) {
	svcA, userA, accountA, g := newAtomicImportSvc(t)
	svcB, userB, accountB, _ := newAtomicImportSvc(t)
	t.Cleanup(func() {
		g.Unscoped().Where("account_id IN ?", []int64{accountA, accountB}).Delete(&model.Position{})
	})
	ctx := context.Background()

	type wantRow struct {
		date   string
		amount string
		desc   string
	}
	rowsA := []wantRow{
		{"2026-05-15", "-4.50", "User A Coffee"},
		{"2026-05-16", "-12.25", "User A Groceries"},
		{"2026-05-17", "100.00", "User A Refund"},
	}
	rowsB := []wantRow{
		{"2026-05-15", "-7.75", "User B Books"},
		{"2026-05-16", "-31.40", "User B Fuel"},
		{"2026-05-17", "250.00", "User B Paycheck"},
	}
	makeExtraction := func(rows []wantRow) *ingestion.Extraction {
		parsed := make([]ingestion.ParsedRow, 0, len(rows))
		for i, row := range rows {
			parsed = append(parsed, ingestion.NewRow(i+1, row.date, row.amount, row.desc, 0.95))
		}
		return &ingestion.Extraction{Source: "pdf", Rows: parsed}
	}

	viewA, _ := stagedStatement(t, svcA, userA, accountA, makeExtraction(rowsA))
	viewB, _ := stagedStatement(t, svcB, userB, accountB, makeExtraction(rowsB))
	if viewA.ID == viewB.ID {
		t.Fatalf("two staged users received the same job id %d", viewA.ID)
	}
	if viewA.Preview == nil || viewB.Preview == nil || viewA.Preview.Version == "" || viewB.Preview.Version == "" {
		t.Fatalf("staged previews missing versions: A=%+v B=%+v", viewA.Preview, viewB.Preview)
	}

	type commitOutcome struct {
		res *service.ImportResult
		err error
	}
	outA := make(chan commitOutcome, 1)
	outB := make(chan commitOutcome, 1)
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		res, err := svcA.Reviewing(service.ImportReview{Version: viewA.Preview.Version, Reviewed: true}).CommitJob(ctx, userA, viewA.ID)
		outA <- commitOutcome{res, err}
	}()
	go func() {
		defer wg.Done()
		<-start
		res, err := svcB.Reviewing(service.ImportReview{Version: viewB.Preview.Version, Reviewed: true}).CommitJob(ctx, userB, viewB.ID)
		outB <- commitOutcome{res, err}
	}()
	close(start)
	wg.Wait()
	gotA, gotB := <-outA, <-outB
	if gotA.err != nil {
		t.Fatalf("commit user A: %v", gotA.err)
	}
	if gotB.err != nil {
		t.Fatalf("commit user B: %v", gotB.err)
	}
	if gotA.res == nil || gotA.res.InsertedCount != len(rowsA) {
		t.Errorf("user A inserted = %+v, want %d", gotA.res, len(rowsA))
	}
	if gotB.res == nil || gotB.res.InsertedCount != len(rowsB) {
		t.Errorf("user B inserted = %+v, want %d", gotB.res, len(rowsB))
	}

	jobRepo := repository.NewIngestionJobRepository(g)
	for _, w := range []struct {
		label   string
		userID  int64
		account int64
		jobID   int64
		want    int
	}{
		{"A", userA, accountA, viewA.ID, len(rowsA)},
		{"B", userB, accountB, viewB.ID, len(rowsB)},
	} {
		job, err := jobRepo.GetForUser(ctx, w.userID, w.jobID)
		if err != nil {
			t.Fatalf("fetch %s job: %v", w.label, err)
		}
		if job.Status != "completed" {
			t.Errorf("user %s job status = %q, want completed", w.label, job.Status)
		}
		if job.UserID != w.userID {
			t.Errorf("user %s job user_id = %d, want %d", w.label, job.UserID, w.userID)
		}
		if job.AccountID == nil || *job.AccountID != w.account {
			t.Errorf("user %s job account_id = %v, want %d", w.label, job.AccountID, w.account)
		}
		if job.RowsImported == nil || *job.RowsImported != w.want {
			t.Errorf("user %s job rows_imported = %v, want %d", w.label, derefInt(job.RowsImported), w.want)
		}
	}

	for _, w := range []struct {
		label     string
		userID    int64
		account   int64
		jobID     int64
		rows      []wantRow
		other     []wantRow
		otherAcct int64
		otherUser int64
	}{
		{"A", userA, accountA, viewA.ID, rowsA, rowsB, accountB, userB},
		{"B", userB, accountB, viewB.ID, rowsB, rowsA, accountA, userA},
	} {
		var stored []model.Transaction
		if err := g.Where("user_id = ?", w.userID).Find(&stored).Error; err != nil {
			t.Fatalf("list user %s transactions: %v", w.label, err)
		}
		if len(stored) != len(w.rows) {
			t.Fatalf("user %s transaction count = %d, want %d", w.label, len(stored), len(w.rows))
		}
		byDesc := map[string]model.Transaction{}
		for _, row := range stored {
			desc := "<nil>"
			if row.Description != nil {
				desc = *row.Description
			}
			if row.UserID != w.userID {
				t.Errorf("user %s row %d user_id = %d, want %d", w.label, row.ID, row.UserID, w.userID)
			}
			if row.AccountID != w.account {
				t.Errorf("user %s row %q account_id = %d, want own account %d", w.label, desc, row.AccountID, w.account)
			}
			if row.AccountID == w.otherAcct {
				t.Errorf("user %s row %q landed in other user's account %d", w.label, desc, row.AccountID)
			}
			if row.ImportJobID == nil || *row.ImportJobID != w.jobID {
				t.Errorf("user %s row %q import_job_id = %v, want %d", w.label, desc, row.ImportJobID, w.jobID)
			}
			if row.Description == nil {
				t.Fatalf("user %s row %d has nil description", w.label, row.ID)
			}
			byDesc[*row.Description] = row
		}
		if len(byDesc) != len(w.rows) {
			t.Errorf("user %s distinct descriptions = %d, want %d", w.label, len(byDesc), len(w.rows))
		}
		for _, want := range w.rows {
			got, ok := byDesc[want.desc]
			if !ok {
				t.Errorf("user %s missing imported row %q", w.label, want.desc)
				continue
			}
			wantAmount, err := decimal.NewFromString(want.amount)
			if err != nil {
				t.Fatalf("parse expected amount %q: %v", want.amount, err)
			}
			if !got.Amount.Equal(wantAmount) {
				t.Errorf("user %s row %q amount = %s, want %s", w.label, want.desc, got.Amount, wantAmount)
			}
			if got.TransactionDate.Format("2006-01-02") != want.date {
				t.Errorf("user %s row %q date = %s, want %s", w.label, want.desc, got.TransactionDate.Format("2006-01-02"), want.date)
			}
			if got.Source != "pdf" {
				t.Errorf("user %s row %q source = %q, want pdf", w.label, want.desc, got.Source)
			}
		}
		for _, other := range w.other {
			if _, leaked := byDesc[other.desc]; leaked {
				t.Errorf("user %s contains other user's row %q", w.label, other.desc)
			}
		}

		var cross int64
		if err := g.Model(&model.Transaction{}).
			Where("user_id = ? AND account_id <> ?", w.userID, w.account).
			Count(&cross).Error; err != nil {
			t.Fatalf("cross-account check %s: %v", w.label, err)
		}
		if cross != 0 {
			t.Errorf("user %s has %d rows outside own account", w.label, cross)
		}
		var foreign int64
		if err := g.Model(&model.Transaction{}).
			Where("account_id = ? AND user_id <> ?", w.account, w.userID).
			Count(&foreign).Error; err != nil {
			t.Fatalf("foreign-owner check %s: %v", w.label, err)
		}
		if foreign != 0 {
			t.Errorf("user %s account has %d rows owned by another user", w.label, foreign)
		}
	}

	var total int64
	if err := g.Model(&model.Transaction{}).
		Where("user_id IN ?", []int64{userA, userB}).
		Count(&total).Error; err != nil {
		t.Fatalf("total transaction count: %v", err)
	}
	if total != int64(len(rowsA)+len(rowsB)) {
		t.Errorf("combined transaction count = %d, want %d (no lost or duplicated rows)", total, len(rowsA)+len(rowsB))
	}
}
