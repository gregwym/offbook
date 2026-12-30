package service_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service"
)

func failedImportIDs(t *testing.T, svc *service.TransactionService, uid, aid int64) []int64 {
	t.Helper()
	list, err := svc.ListFailedImports(context.Background(), uid, aid)
	if err != nil {
		t.Fatalf("list failed imports: %v", err)
	}
	ids := make([]int64, 0, len(list))
	for _, v := range list {
		ids = append(ids, v.ID)
	}
	return ids
}

func failImport(t *testing.T, svc *service.TransactionService, uid, aid int64, doc eqDoc) int64 {
	t.Helper()
	ctx, now := context.Background(), time.Now()
	view, created, err := svc.StartStatementExtraction(ctx, uid, aid, 0, doc.Document, &now, "v1", false)
	if err != nil || !created {
		t.Fatalf("start attempt: created=%v err=%v", created, err)
	}
	if err := svc.FailImportJob(ctx, uid, view.ID, "incomplete", "The statement ended before the total.", ""); err != nil {
		t.Fatalf("fail attempt: %v", err)
	}
	return view.ID
}

// A failure is listed only while it still needs the owner. The same file read
// again, a dismissed failure and a failure older than seven days drop out of
// the list while their rows stay in the database.
func TestListFailedImports_OnlyFailuresStillNeedingTheOwner(t *testing.T) {
	svc, uid, aid, g, _ := newEquityImportSvc(t)
	ctx := context.Background()
	docA := eqSvcDoc(t, eqSvcStatement(false), "same")
	docB := eqSvcDoc(t, eqSvcStatement(true), "other")

	// Acceptance 2: the same file fails twice without another try: only the latest.
	first := failImport(t, svc, uid, aid, docA)
	second := failImport(t, svc, uid, aid, docA)
	if got := failedImportIDs(t, svc, uid, aid); !slices.Equal(got, []int64{second}) {
		t.Fatalf("after two failures = %v, want only the latest %d", got, second)
	}
	var kept model.IngestionJob
	if err := g.First(&kept, first).Error; err != nil {
		t.Fatalf("earlier failure row should stay in the database: %v", err)
	}

	// Acceptance 1: the same file read again and imported leaves no failure.
	view := eqSvcJob(t, svc, uid, aid, docA, false)
	eqSvcCommit(t, svc, uid, view)
	if got := failedImportIDs(t, svc, uid, aid); len(got) != 0 {
		t.Fatalf("after the file was imported = %v, want no failures", got)
	}
	history, err := svc.ListImportHistory(ctx, uid, aid)
	if err != nil || len(history) != 1 {
		t.Fatalf("import history = %+v, err = %v, want the one imported file", history, err)
	}

	// Acceptance 3: dismissing one failure hides it and leaves its row and other failures.
	dismissed := failImport(t, svc, uid, aid, docB)
	otherID := failImport(t, svc, uid, aid, eqSvcDoc(t, eqSvcStatement(false), "third"))
	if got := failedImportIDs(t, svc, uid, aid); !slices.Equal(got, []int64{otherID, dismissed}) {
		t.Fatalf("failures before dismissal = %v, want %d and %d", got, otherID, dismissed)
	}
	if _, err := svc.DiscardImportJob(ctx, uid, dismissed); err != nil {
		t.Fatalf("dismiss: %v", err)
	}
	if got := failedImportIDs(t, svc, uid, aid); !slices.Equal(got, []int64{otherID}) {
		t.Fatalf("failures after dismissal = %v, want only %d", got, otherID)
	}
	var putAway model.IngestionJob
	if err := g.First(&putAway, dismissed).Error; err != nil || putAway.DiscardedAt == nil || putAway.ErrorCode == nil || *putAway.ErrorCode != "incomplete" {
		t.Fatalf("dismissed failure row = %+v, err = %v, want kept with its reason and discarded_at", putAway, err)
	}

	// Acceptance 5: a failure older than seven days is no longer listed.
	fresh := failImport(t, svc, uid, aid, eqSvcDoc(t, eqSvcStatement(false), "fresh"))
	if err := g.Exec("UPDATE ingestion_jobs SET updated_at = ? WHERE id = ?", time.Now().UTC().AddDate(0, 0, -8), fresh).Error; err != nil {
		t.Fatal(err)
	}
	if got := failedImportIDs(t, svc, uid, aid); !slices.Equal(got, []int64{otherID}) {
		t.Fatalf("failures with an expired one = %v, want only the fresh %d", got, otherID)
	}
}

// Overlay 1 and 3: failures already dismissed, retried or expired before the
// upgrade disappear without being cleared by the owner; a retry that failed
// again lists the new failure, and undoing a successful retry does not bring
// the old failure back.
func TestListFailedImports_OldDataAndUndoneRetry(t *testing.T) {
	svc, uid, aid, g, _ := newEquityImportSvc(t)
	ctx := context.Background()

	seed := func(name, hash string, status string, code string, updated time.Time, discarded *time.Time) *model.IngestionJob {
		t.Helper()
		job := &model.IngestionJob{
			UserID: uid, AccountID: &aid, Source: "pdf", FileName: &name, Status: status,
			ContentHash: &hash, DiscardedAt: discarded, UpdatedAt: updated, CreatedAt: updated,
		}
		if code != "" {
			job.ErrorCode = &code
		}
		if err := g.Create(job).Error; err != nil {
			t.Fatalf("seed job: %v", err)
		}
		return job
	}
	now := time.Now().UTC()
	old := now.AddDate(0, 0, -8)
	dismissedAt := now.Add(-time.Hour)
	seed("dismissed.pdf", "hash-dismissed", "failed", "incomplete", now, &dismissedAt)
	seed("expired.pdf", "hash-expired", "failed", "incomplete", old, nil)
	oldRetried := seed("retried.pdf", "hash-retried", "failed", "incomplete", now, nil)
	seed("retried.pdf", "hash-retried", "completed", "", now, nil)
	oldUndone := seed("undone.pdf", "hash-undone", "failed", "incomplete", now, nil)
	undone := seed("undone.pdf", "hash-undone", "completed", "", now, nil)
	if err := g.Model(undone).Update("undone_at", now).Error; err != nil {
		t.Fatal(err)
	}
	if got := failedImportIDs(t, svc, uid, aid); len(got) != 0 {
		t.Fatalf("old data and undone retries = %v, want nothing listed", got)
	}
	if err := g.First(oldRetried, oldRetried.ID).Error; err != nil {
		t.Fatalf("retried failure row stays in the database: %v", err)
	}
	if err := g.First(oldUndone, oldUndone.ID).Error; err != nil {
		t.Fatalf("undone retry failure row stays in the database: %v", err)
	}

	// Retrying the old failure and failing again lists only the new failure.
	ctxNow := time.Now()
	next, created, err := svc.StartStatementExtraction(ctx, uid, aid, 0, eqSvcDoc(t, eqSvcStatement(true), "again").Document, &ctxNow, "v1", false)
	if err != nil || !created {
		t.Fatalf("retry: created=%v err=%v", created, err)
	}
	if err := svc.FailImportJob(ctx, uid, next.ID, "incomplete", "The statement ended before the total.", ""); err != nil {
		t.Fatal(err)
	}
	if got := failedImportIDs(t, svc, uid, aid); !slices.Equal(got, []int64{next.ID}) {
		t.Fatalf("after a retry failed again = %v, want only the new failure %d", got, next.ID)
	}
}
