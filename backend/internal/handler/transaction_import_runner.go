package handler

import (
	"context"
	"errors"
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

// runStatementExtraction prepares local PDF facts/images, rechecks the
// persisted configuration version and target immediately before sending, and
// reads the statement once. Every request goes to that one target.
func (h *TransactionHandler) runStatementExtraction(target *service.ResolvedProvider, userID, accountID, jobID int64, doc ingestion.Document) {
	ctx, cancel := context.WithTimeout(context.Background(), extractionTime)
	defer cancel()

	if err := doc.Prepare(ai.ExtractionUsesPageImages(target)); err != nil {
		code, msg := localFileFailure(err)
		h.failJob(userID, jobID, code, msg, "not_sent")
		return
	}

	if h.beforeDispatchRecheck != nil {
		h.beforeDispatchRecheck()
	}

	// Recheck the version the user confirmed and the persisted target in one
	// configuration snapshot immediately before claiming the send. A changed
	// or unconfigured target fails as not sent, so neither the old nor the new
	// destination receives a request and the user must confirm again.
	persistedVersion, persistedConnection, active, jerr := h.svc.ImportJobTarget(ctx, userID, jobID)
	if jerr != nil {
		if errors.Is(jerr, service.ErrImportJobNotFound) || errors.Is(jerr, service.ErrImportJobNotPending) {
			return
		}
		h.failJob(userID, jobID, "unavailable", "Could not verify this extraction job. Nothing was sent.", "not_sent")
		return
	}
	if !active {
		// Another caller already claimed dispatch, or the job is no longer
		// awaiting its first send: exit without side effects.
		return
	}
	reconfirm := func() {
		h.failJob(userID, jobID, "target_changed", "The AI settings changed before sending. Nothing was sent; review the new destination and click Send & preview again.", "not_sent")
	}
	if h.globalAI == nil || persistedVersion == "" || persistedConnection == 0 {
		reconfirm()
		return
	}
	// An unchanged version means the same connection, address, model and key.
	current, rerr := h.globalAI.ResolveVersion(ctx, model.AIUseCaseStatementExtraction, persistedVersion)
	if errors.Is(rerr, service.ErrAISettingsChanged) || (rerr == nil && current == nil) {
		reconfirm()
		return
	}
	if rerr != nil {
		h.failJob(userID, jobID, "unavailable", "Could not verify the statement extraction settings. Nothing was sent; review the destination and click Send & preview again.", "not_sent")
		return
	}
	doc.Method = ai.ExtractionMethod(current, doc.MIME)
	doc.TargetHost = current.Host
	doc.Model = current.Model
	doc.Effort = current.Effort
	doc.TargetVersion = persistedVersion
	doc.Filename = sanitizeUploadName(doc.Filename)
	doc.Progress = func(done, total int) {
		// Progress is only shown. The reading goes on when it cannot be stored.
		if err := h.svc.RecordImportProgress(ctx, userID, jobID, done, total); err != nil {
			log.Printf("import: store progress of job %d: %v", jobID, err)
		}
	}

	extractor, err := ai.NewDocumentExtractor(current)
	if err != nil || extractor == nil {
		h.failJob(userID, jobID, "unauthorized", "The selected connection is not usable. Ask an administrator to update it in Settings. Nothing was sent.", "not_sent")
		return
	}
	if _, err := h.svc.BeginExtractionDispatch(ctx, userID, jobID, current.Provider); err != nil {
		if errors.Is(err, service.ErrImportJobNotPending) || errors.Is(err, service.ErrImportJobNotFound) {
			return
		}
		h.failJob(userID, jobID, "unavailable", "Could not start the extraction. Nothing was sent.", "not_sent")
		return
	}
	if _, err := h.svc.CompleteExtraction(ctx, userID, jobID, doc, extractor); err != nil {
		code, msg, dispatch := extractionFailure(err)
		h.failJob(userID, jobID, code, msg, dispatch)
		return
	}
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
		return "unsupported", "This file type is not supported. Choose a PDF or a PNG, JPEG, GIF or WebP photo. Nothing was sent."
	default:
		return "unavailable", "Could not prepare the statement on this server. Nothing was sent."
	}
}

func extractionFailure(err error) (code, message, dispatch string) {
	switch {
	case errors.Is(err, service.ErrImportAccountHidden):
		return "account_hidden", "The account was hidden before this file was read completely, so the rest was not sent. Nothing was saved. Choose the file again.", "may_have_sent"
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
