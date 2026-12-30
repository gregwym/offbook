package repository_test

import (
	"context"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

// TestIngestionJobRepo_GetForUser_Tenancy verifies a job is only returned to
// its owner — the multi-tenant guard required for the AI staging store, since
// CommitJob trusts GetForUser to scope by user before applying staged rows.
func TestIngestionJobRepo_GetForUser_Tenancy(t *testing.T) {
	g := openTestDB(t)
	repo := repository.NewIngestionJobRepository(g)
	ctx := context.Background()

	userA := seedTestUser(t, g)
	userB := seedTestUser(t, g)

	job := &model.IngestionJob{
		UserID: userA,
		Source: "pdf",
		Status: "extracted",
	}
	if err := repo.Create(ctx, job); err != nil {
		t.Fatalf("create: %v", err)
	}
	t.Cleanup(func() { g.Unscoped().Delete(&model.IngestionJob{}, job.ID) })

	// Owner can read it.
	got, err := repo.GetForUser(ctx, userA, job.ID)
	if err != nil {
		t.Fatalf("owner GetForUser: %v", err)
	}
	if got.ID != job.ID {
		t.Errorf("got id %d, want %d", got.ID, job.ID)
	}

	// A different user must not.
	if _, err := repo.GetForUser(ctx, userB, job.ID); err != repository.ErrNotFound {
		t.Errorf("cross-user GetForUser err = %v, want ErrNotFound", err)
	}
}

// The failed list and the progress of a job stay with its owner.
func TestIngestionJobRepo_FailuresAndProgress_Tenancy(t *testing.T) {
	g := openTestDB(t)
	repo := repository.NewIngestionJobRepository(g)
	ctx := context.Background()
	userA, userB := seedTestUser(t, g), seedTestUser(t, g)
	account := &model.Account{
		UserID: userA, Name: "import failures", InstitutionSlug: "fixture", AccountType: "checking",
		Currency: "USD", PrimaryQuoteAssetID: testutil.LookupUSDAssetID(t, g), IsActive: true,
	}
	if err := g.Create(account).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { g.Unscoped().Delete(&model.Account{}, account.ID) })
	hash := "same-file"
	add := func(status, code string) *model.IngestionJob {
		job := &model.IngestionJob{UserID: userA, AccountID: &account.ID, Source: "pdf", Status: status, ContentHash: &hash}
		if code != "" {
			job.ErrorCode = &code
		}
		if err := repo.Create(ctx, job); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { g.Unscoped().Delete(&model.IngestionJob{}, job.ID) })
		return job
	}
	_, _, _, last := add("failed", "timeout"), add("failed", "discarded"), add("failed", "superseded"), add("failed", "incomplete")
	jobs, err := repo.ListFailedByAccount(ctx, userA, account.ID, time.Now().Add(-time.Hour), 20)
	if err != nil || len(jobs) != 1 || jobs[0].ID != last.ID {
		t.Fatalf("failed = %+v, err = %v, want only the latest failure", jobs, err)
	}
	dismissedAt := time.Now()
	job := add("failed", "incomplete")
	if err := g.Model(job).Update("discarded_at", dismissedAt).Error; err != nil {
		t.Fatal(err)
	}
	if jobs, err := repo.ListFailedByAccount(ctx, userA, account.ID, time.Now().Add(-time.Hour), 20); err != nil || len(jobs) != 0 {
		t.Fatalf("after dismissing = %+v, err = %v, want none listed", jobs, err)
	}
	if other, err := repo.ListFailedByAccount(ctx, userB, account.ID, time.Now().Add(-time.Hour), 20); err != nil || len(other) != 0 {
		t.Errorf("another user sees %+v, err = %v", other, err)
	}

	running := add("processing", "")
	for _, step := range []struct {
		user, id int64
		meta     string
		kept     bool
	}{{userB, running.ID, `{"page_count": 1}`, false}, {userA, last.ID, `{"page_count": 2}`, false}, {userA, running.ID, `{"page_count": 3}`, true}} {
		if err := repo.SetProgress(ctx, step.user, step.id, []byte(step.meta), time.Now()); err != nil {
			t.Fatal(err)
		}
		job, err := repo.GetForUser(ctx, userA, step.id)
		if err != nil || (string(job.StatementMeta) == step.meta) != step.kept {
			t.Errorf("progress %s = %s, err = %v", step.meta, job.StatementMeta, err)
		}
	}
}

func TestIngestionJobRepo_Update(t *testing.T) {
	g := openTestDB(t)
	repo := repository.NewIngestionJobRepository(g)
	ctx := context.Background()
	userID := seedTestUser(t, g)

	job := &model.IngestionJob{UserID: userID, Source: "pdf", Status: "extracted"}
	if err := repo.Create(ctx, job); err != nil {
		t.Fatalf("create: %v", err)
	}
	t.Cleanup(func() { g.Unscoped().Delete(&model.IngestionJob{}, job.ID) })

	job.Status = "completed"
	imported := 3
	job.RowsImported = &imported
	if err := repo.Update(ctx, job); err != nil {
		t.Fatalf("update: %v", err)
	}

	got, err := repo.GetForUser(ctx, userID, job.ID)
	if err != nil {
		t.Fatalf("reget: %v", err)
	}
	if got.Status != "completed" || got.RowsImported == nil || *got.RowsImported != 3 {
		t.Errorf("after update: status=%q rows_imported=%v", got.Status, got.RowsImported)
	}
}
