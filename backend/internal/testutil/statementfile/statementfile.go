// Package statementfile imports a file whose content a test already knows, the
// way the app does: staged as a job, previewed and then committed.
package statementfile

import (
	"bytes"
	"context"
	"crypto/rand"
	"time"

	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

type known struct{ *ingestion.Extraction }

func (known) Name() string        { return "known" }
func (known) Handles(string) bool { return true }
func (k known) Extract(context.Context, ingestion.Document) (*ingestion.Extraction, error) {
	return k.Extraction, nil
}

// Rows imports what a file that was never seen before says.
func Rows(ctx context.Context, svc *service.TransactionService, review service.ImportReview, userID, accountID int64, ext *ingestion.Extraction, commit bool) (*service.ImportResult, error) {
	doc := ingestion.Document{Filename: "statement.csv", MIME: "text/csv", Data: []byte(rand.Text())}
	return Import(ctx, svc, review, userID, accountID, doc, ext, commit, nil)
}

// Import previews doc, which says ext, and commits that preview if commit is set.
// A review with a Version commits that one. A preview does not stay.
func Import(ctx context.Context, svc *service.TransactionService, review service.ImportReview, userID, accountID int64, doc ingestion.Document, ext *ingestion.Extraction, commit bool, choices map[string]int64) (*service.ImportResult, error) {
	if _, err := ingestion.StatementKind(doc); err != nil {
		doc.Data = append([]byte("%PDF-1.4\n"), bytes.Clone(doc.Data)...)
	}
	// A real CSV is staged as the file itself, like in the app.
	if again, err := (ingestion.CSVExtractor{}).Extract(ctx, ingestion.Document{Data: doc.Data, CSVMapping: ext.Mapping}); err == nil && ext.Source == "csv" && len(again.Rows) == len(ext.Rows) {
		ext = &ingestion.Extraction{Source: "csv", CSV: &ingestion.CSVSource{Data: doc.Data, ChosenAt: time.Now(), Mapping: ext.Mapping}}
	}
	job, _, err := svc.StartStatementExtraction(ctx, userID, accountID, 0, doc, new(time.Now()), "", true)
	if err != nil {
		return nil, err
	}
	if _, err := svc.CompleteExtraction(ctx, userID, job.ID, doc, known{ext}); err != nil {
		_ = svc.FailImportJob(ctx, userID, job.ID, "failed", err.Error(), "")
		return nil, err
	}
	look := review
	look.Preview = true
	res, err := svc.Reviewing(look).CommitJob(ctx, userID, job.ID, choices)
	if err == nil && commit {
		if review.Version == "" {
			review.Version = res.Version
		}
		if res, err = svc.Reviewing(review).CommitJob(ctx, userID, job.ID, choices); err == nil {
			return res, nil
		}
	}
	if _, discardErr := svc.DiscardImportJob(ctx, userID, job.ID); err == nil {
		err = discardErr
	}
	return res, err
}
