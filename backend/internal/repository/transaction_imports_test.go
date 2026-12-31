package repository_test

import (
	"context"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

func seedImportCountFixture(t *testing.T) (*gorm.DB, int64, int64, int64) {
	t.Helper()
	g := openTestDB(t)
	uid := seedTestUser(t, g)
	usd := lookupUSDAssetID(t, g)
	acct := &model.Account{UserID: uid, Name: "import-counts", InstitutionSlug: "fixture", AccountType: "checking", PrimaryQuoteAssetID: usd, IsActive: true}
	if err := g.Create(acct).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		g.Unscoped().Where("account_id = ?", acct.ID).Delete(&model.SourceRecord{})
		g.Unscoped().Where("account_id = ?", acct.ID).Delete(&model.Transaction{})
		g.Unscoped().Where("account_id = ?", acct.ID).Delete(&model.IngestionJob{})
		g.Unscoped().Delete(&model.Account{}, acct.ID)
	})
	return g, uid, acct.ID, usd
}

func makeImportJob(t *testing.T, g *gorm.DB, uid, acct int64) int64 {
	t.Helper()
	job := &model.IngestionJob{UserID: uid, Source: "pdf", Status: "completed", AccountID: &acct}
	if err := g.Create(job).Error; err != nil {
		t.Fatal(err)
	}
	return job.ID
}

func makeImportTx(t *testing.T, g *gorm.DB, uid, acct, usd, job int64) int64 {
	t.Helper()
	tx := &model.Transaction{
		UserID: uid, AccountID: acct, AssetID: usd, Kind: model.KindFlow,
		Amount: decimal.NewFromInt(-1), TransactionDate: time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC),
		Source: "pdf", ImportJobID: &job,
	}
	if err := g.Create(tx).Error; err != nil {
		t.Fatal(err)
	}
	return tx.ID
}

func makeSourceRecord(t *testing.T, g *gorm.DB, key string, uid, acct, job int64, txID *int64, totalOf []int64, current bool) {
	t.Helper()
	s := &model.SourceRecord{
		UserID: uid, AccountID: &acct, Source: "csv", SourceKey: key, Digest: "digest",
		Current: current, JobID: &job, TransactionID: txID, TotalOf: totalOf, Outcome: model.SourceLinked,
	}
	if err := g.Create(s).Error; err != nil {
		t.Fatalf("create source record %s: %v", key, err)
	}
}

func oldLiveByImportJobs(t *testing.T, g *gorm.DB, userID int64, jobIDs []int64) map[int64]int64 {
	t.Helper()
	var rows []struct {
		ImportJobID int64
		N           int64
	}
	if len(jobIDs) == 0 {
		return map[int64]int64{}
	}
	if err := g.Raw(`SELECT import_job_id, COUNT(*) AS n FROM "transactions" WHERE user_id = ? AND import_job_id IN ? AND "transactions"."deleted_at" IS NULL AND NOT EXISTS (SELECT FROM source_records s WHERE s.transaction_id=transactions.id AND s.current AND s.job_id IS DISTINCT FROM transactions.import_job_id) AND NOT EXISTS (SELECT FROM source_records s WHERE s.user_id = ? AND s.current AND s.total_of @> to_jsonb(transactions.id) AND s.job_id IS DISTINCT FROM transactions.import_job_id) GROUP BY import_job_id`, userID, jobIDs, userID).Scan(&rows).Error; err != nil {
		t.Fatal(err)
	}
	out := map[int64]int64{}
	for _, r := range rows {
		out[r.ImportJobID] = r.N
	}
	return out
}

// CountLiveByImportJobs returns exactly the counts the old correlated jsonb
// query returned, including own support, other jobs, day totals, undone rows
// and another user's records.
func TestCountLiveByImportJobs_MatchesOldCounts(t *testing.T) {
	g, uid, acct, usd := seedImportCountFixture(t)
	repo := repository.NewTransactionRepository(g)
	ctx := context.Background()
	jobA, jobB, jobC := makeImportJob(t, g, uid, acct), makeImportJob(t, g, uid, acct), makeImportJob(t, g, uid, acct)

	ownID := makeImportTx(t, g, uid, acct, usd, jobA)
	makeSourceRecord(t, g, "own-support", uid, acct, jobA, &ownID, nil, true)

	otherID := makeImportTx(t, g, uid, acct, usd, jobA)
	makeSourceRecord(t, g, "other-support", uid, acct, jobB, &otherID, nil, true)

	dayTotalID := makeImportTx(t, g, uid, acct, usd, jobA)
	makeSourceRecord(t, g, "other-day-total", uid, acct, jobB, nil, []int64{dayTotalID, makeImportTx(t, g, uid, acct, usd, jobB)}, true)

	ownTotalID := makeImportTx(t, g, uid, acct, usd, jobA)
	makeSourceRecord(t, g, "own-day-total", uid, acct, jobA, nil, []int64{ownTotalID}, true)

	nullJobID := makeImportTx(t, g, uid, acct, usd, jobA)
	nullJob := (*int64)(nil)
	noJob := &model.SourceRecord{
		UserID: uid, AccountID: &acct, Source: "csv", SourceKey: "null-job-total", Digest: "d",
		Current: true, JobID: nullJob, TotalOf: []int64{nullJobID}, Outcome: model.SourceLinked,
	}
	if err := g.Create(noJob).Error; err != nil {
		t.Fatal(err)
	}

	oldID := makeImportTx(t, g, uid, acct, usd, jobA)
	makeSourceRecord(t, g, "old-total", uid, acct, jobB, nil, []int64{oldID}, false)

	deletedID := makeImportTx(t, g, uid, acct, usd, jobA)
	makeSourceRecord(t, g, "deleted-total", uid, acct, jobB, nil, []int64{deletedID}, true)
	if err := g.Delete(&model.Transaction{}, deletedID).Error; err != nil {
		t.Fatal(err)
	}

	otherUserID := makeImportTx(t, g, uid, acct, usd, jobA)
	otherUser := seedTestUser(t, g)
	foreign := &model.SourceRecord{
		UserID: otherUser, AccountID: &acct, Source: "csv", SourceKey: "foreign-total", Digest: "d",
		Current: true, JobID: &jobB, TotalOf: []int64{otherUserID}, Outcome: model.SourceLinked,
	}
	if err := g.Create(foreign).Error; err != nil {
		t.Fatal(err)
	}

	// A transaction of another job never appears in this job's map.
	makeImportTx(t, g, uid, acct, usd, jobC)

	got, err := repo.CountLiveByImportJobs(ctx, uid, []int64{jobA, jobB})
	if err != nil {
		t.Fatal(err)
	}
	// Live in jobA: own-support, own-day-total, old-total, other-user's record
	// ignored. jobB has the second entry of its own day-total; jobC is not asked.
	if got[jobA] != 4 || got[jobB] != 1 || got[jobC] != 0 {
		t.Fatalf("counts = %v, want jobA 4, jobB 1, jobC absent", got)
	}
	old := oldLiveByImportJobs(t, g, uid, []int64{jobA, jobB})
	if !reflect.DeepEqual(got, old) {
		t.Fatalf("new counts = %v, old counts = %v", got, old)
	}
	if empty, err := repo.CountLiveByImportJobs(ctx, uid, nil); err != nil || len(empty) != 0 {
		t.Fatalf("empty job list = %v, %v", empty, err)
	}
}

// A larger mixed population gives the same per-job counts as the old query.
func TestCountLiveByImportJobs_BulkMatchesOldCounts(t *testing.T) {
	g, uid, acct, usd := seedImportCountFixture(t)
	repo := repository.NewTransactionRepository(g)
	ctx := context.Background()
	jobs := make([]int64, 0, 5)
	for i := 0; i < 5; i++ {
		jobs = append(jobs, makeImportJob(t, g, uid, acct))
	}
	txIDs := make([]int64, 0, 240)
	for i := 0; i < 240; i++ {
		txIDs = append(txIDs, makeImportTx(t, g, uid, acct, usd, jobs[i%len(jobs)]))
	}
	for i := 0; i < 180; i++ {
		job := jobs[(i+1)%len(jobs)]
		id := txIDs[i]
		makeSourceRecord(t, g, fmt.Sprintf("tx-%d", i), uid, acct, job, &id, nil, i%7 != 0)
	}
	for i := 0; i < 90; i++ {
		job := jobs[(i+2)%len(jobs)]
		total := []int64{txIDs[i*2%len(txIDs)], txIDs[(i*2+1)%len(txIDs)], txIDs[(i*3+5)%len(txIDs)]}
		makeSourceRecord(t, g, fmt.Sprintf("total-%d", i), uid, acct, job, nil, total, i%5 != 0)
	}
	got, err := repo.CountLiveByImportJobs(ctx, uid, jobs)
	if err != nil {
		t.Fatal(err)
	}
	old := oldLiveByImportJobs(t, g, uid, jobs)
	if !reflect.DeepEqual(got, old) {
		t.Fatalf("new counts = %v\nold counts = %v", got, old)
	}
}
