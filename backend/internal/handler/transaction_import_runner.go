package handler

import (
	"context"
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"strings"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ai"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

func (h *TransactionHandler) failJob(userID, jobID int64, code, message, dispatch string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = h.svc.FailImportJob(ctx, userID, jobID, code, message, dispatch)
}

// extractionTime is how long reading one statement can take. A long one is
// read in several requests, and each of them has its own shorter limit.
const extractionTime = 30 * time.Minute

// runImport reads one file in the background and stages its preview. Every
// request goes to the one target; it is nil for a CSV that is read without AI.
func (h *TransactionHandler) runImport(target *service.ResolvedProvider, userID, accountID, jobID int64, doc ingestion.Document) {
	ctx, cancel := context.WithTimeout(context.Background(), extractionTime)
	defer cancel()

	doc.LocalLog = func(step, kind string) {
		log.Printf("import: job %d local pdf step=%s error=%s", jobID, step, kind)
	}
	if err := doc.Prepare(target != nil && ai.ExtractionUsesPageImages(target)); err != nil {
		code, msg := localFileFailure(err)
		h.failJob(userID, jobID, code, msg, "not_sent")
		return
	}
	if h.beforeDispatchRecheck != nil {
		h.beforeDispatchRecheck()
	}
	doc.Filename = sanitizeUploadName(doc.Filename)
	doc.Progress = func(done, total int) {
		// Progress is only shown. The reading goes on when it cannot be stored.
		if err := h.svc.RecordImportProgress(ctx, userID, jobID, done, total); err != nil {
			log.Printf("import: store progress of job %d: %v", jobID, err)
		}
	}
	if target != nil {
		doc.TargetHost, doc.Model, doc.Effort = target.Host, target.Model, target.Effort
		claimed := false // the first request goes alone
		doc.BeforeSend = func(ctx context.Context) error {
			if claimed {
				return nil
			}
			if err := h.claimDispatch(ctx, userID, jobID, target.Provider); err != nil {
				return err
			}
			claimed = true
			return nil
		}
	}

	var extractor ingestion.Extractor = csvImport{h.svc, target, userID, accountID}
	if kind, _ := ingestion.StatementKind(doc); kind != "csv" {
		var err error
		if extractor, err = ai.NewDocumentExtractor(target); err != nil {
			h.failJob(userID, jobID, "unauthorized", "The selected connection is not usable. Ask an administrator to update it in Settings. Nothing was sent.", "not_sent")
			return
		}
	}
	if _, err := h.svc.CompleteExtraction(ctx, userID, jobID, doc, extractor); err != nil {
		if errors.Is(err, service.ErrImportJobNotPending) || errors.Is(err, service.ErrImportJobNotFound) {
			return // another caller has the job, or it waits for nothing any more
		}
		code, msg, dispatch := extractionFailure(err)
		h.failJob(userID, jobID, code, msg, dispatch)
	}
}

// errNotVerified: it could not be checked whether the first request may go out.
var errNotVerified = errors.New("the import could not be verified before sending")

// claimDispatch rechecks the version the user confirmed and the persisted target
// in one configuration snapshot immediately before the first request, and then
// claims the send. A changed or unconfigured target fails as not sent, so neither
// the old nor the new destination receives a request and the user must confirm
// again.
func (h *TransactionHandler) claimDispatch(ctx context.Context, userID, jobID int64, provider string) error {
	version, connection, active, err := h.svc.ImportJobTarget(ctx, userID, jobID)
	if err != nil && !errors.Is(err, service.ErrImportJobNotFound) {
		return fmt.Errorf("%w: %w", errNotVerified, err)
	}
	if err != nil {
		return err
	}
	if !active {
		// Another caller already claimed dispatch, or the job is no longer
		// awaiting its first send: exit without side effects.
		return service.ErrImportJobNotPending
	}
	if h.globalAI == nil || version == "" || connection == 0 {
		return service.ErrImportTargetChanged
	}
	// An unchanged version means the same connection, address, model and key.
	current, err := h.globalAI.ResolveVersion(ctx, model.AIUseCaseStatementExtraction, version)
	if errors.Is(err, service.ErrAISettingsChanged) || err == nil && current == nil {
		return service.ErrImportTargetChanged
	}
	if err == nil {
		_, err = h.svc.BeginExtractionDispatch(ctx, userID, jobID, provider)
		if errors.Is(err, service.ErrImportJobNotPending) || errors.Is(err, service.ErrImportJobNotFound) {
			return err
		}
	}
	if err != nil {
		return fmt.Errorf("%w: %w", errNotVerified, err)
	}
	return nil
}

func sanitizeUploadName(name string) string {
	name = filepath.Base(strings.TrimSpace(name))
	if name == "." || name == string(filepath.Separator) {
		return "statement"
	}
	if len(name) > 180 {
		name = name[len(name)-180:]
	}
	return name
}

func localFileFailure(err error) (string, string) {
	switch {
	case errors.Is(err, ingestion.ErrEncryptedPDF):
		return "encrypted", "This PDF is password protected. Remove the password and choose the file again. Nothing was sent."
	case errors.Is(err, ingestion.ErrPDFToolsUnavailable):
		return "unavailable", "This server image cannot read the PDF locally yet. Nothing was sent."
	case errors.Is(err, ingestion.ErrInvalidPDF):
		return "invalid_file", "This PDF could not be read. Check that it opens in a PDF viewer and choose it again. Nothing was sent."
	case errors.Is(err, ingestion.ErrUnsupportedMediaType):
		return "unsupported", "This file type is not supported. Choose a CSV, a PDF or a PNG, JPEG, GIF or WebP photo. Nothing was sent."
	default:
		return "unavailable", "Could not prepare the statement on this server. Nothing was sent."
	}
}

// extractionFailure names why a reading ended. An empty dispatch keeps what the
// job says about whether something was sent.
func extractionFailure(err error) (code, message, dispatch string) {
	switch {
	case errors.Is(err, service.ErrImportAccountHidden), errors.Is(err, service.ErrAccountNotFound):
		return "account_hidden", "The account was hidden before this file was read completely, so the rest was not sent. Nothing was saved. Choose the file again.", ""
	case errors.Is(err, service.ErrImportTargetChanged):
		return "target_changed", "The AI settings changed before sending. Nothing was sent; review the new destination and try again.", "not_sent"
	case errors.Is(err, errNotVerified):
		return "unavailable", "Could not verify the statement extraction settings. Nothing was sent; review the destination and try again.", "not_sent"
	case errors.Is(err, ingestion.ErrEmptyFile), errors.Is(err, ingestion.ErrNoDataRows):
		return "empty", "This file has no transactions in it. Check you exported the right statement, then choose it again.", ""
	case errors.Is(err, ingestion.ErrSeveralAccounts):
		return "several_accounts", "This file has more than one list of holdings, usually one per account. Export one account at a time, then choose that file.", ""
	case errors.Is(err, ingestion.ErrUnreadableCSV):
		return "invalid_file", "This file couldn’t be read as a CSV. Export the statement from your bank as CSV, then choose it again.", ""
	case errors.Is(err, ai.ErrUnauthorized):
		return "unauthorized", "The selected connection rejected its saved key. Ask an administrator to update the connection in Settings. Nothing was saved.", "received"
	case errors.Is(err, ai.ErrQuota):
		return "quota", "The selected AI account has reached its quota or billing limit. Nothing was saved and no request was retried.", "received"
	case errors.Is(err, ai.ErrRateLimited):
		return "limited", "The provider asked us to slow down. Nothing was saved. Try again in a few minutes.", "received"
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, ai.ErrTimeout):
		return "timeout", "No entries saved. The provider may have charged for this request.", "may_have_sent"
	case errors.Is(err, context.Canceled):
		return "interrupted", "The extraction was interrupted. No entries saved; the provider may have charged for this request.", "may_have_sent"
	case errors.Is(err, ingestion.ErrIncompleteExtraction):
		return "incomplete", "The AI's answer ended before the statement was complete, although long statements are read in parts. Nothing was saved. Try a statement for a shorter period, or a CSV export if there is one.", "received"
	case errors.Is(err, ingestion.ErrEmptyExtraction):
		return "empty", "No transactions could be read from this file. Nothing was saved. Try a clearer file or CSV export.", "received"
	case errors.Is(err, ingestion.ErrUnsupportedMediaType), errors.Is(err, ai.ErrUnsupported):
		return "unsupported", "The selected model does not support this file format. Ask an administrator to choose a compatible connection or model. Nothing was saved and no other service was tried.", "received"
	case errors.Is(err, ai.ErrRejected):
		return "rejected", "The selected model rejected this request. Check the file or model choice; nothing was saved and nothing was resent.", "received"
	case errors.Is(err, ai.ErrUnavailable):
		return "unavailable", "No entries saved. The provider may have charged for this request. Check the connection before trying again.", "may_have_sent"
	default:
		// Parsing/shape failures happen after an HTTP response was received.
		if strings.Contains(err.Error(), "non-JSON") || strings.Contains(err.Error(), "decode") {
			return "incomplete", "The provider returned an unreadable response. No partial preview can be saved and nothing was retried.", "received"
		}
		return "unavailable", "No entries saved. The provider may have charged for this request. Check the connection before trying again.", "may_have_sent"
	}
}
