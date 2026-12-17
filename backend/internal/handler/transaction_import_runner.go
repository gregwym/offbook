package handler

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ai"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

func mimeForUpload(header, filename string) string {
	mt := strings.ToLower(strings.TrimSpace(header))
	if i := strings.IndexByte(mt, ';'); i >= 0 {
		mt = strings.TrimSpace(mt[:i])
	}
	if mt != "" && mt != "application/octet-stream" {
		return mt
	}
	switch strings.ToLower(filepath.Ext(filename)) {
	case ".pdf":
		return "application/pdf"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	default:
		return mt
	}
}

func (h *TransactionHandler) failJob(userID, jobID int64, code, message, dispatch string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = h.svc.FailImportJob(ctx, userID, jobID, code, message, dispatch)
}

// runStatementExtraction prepares local PDF facts/images, performs at most one
// provider request for the frozen target, and stages the preview on the same
// job. Temporary original bytes live only in a private directory for this
// goroutine and are removed on every exit path.
func (h *TransactionHandler) runStatementExtraction(target *service.ResolvedProvider, userID, accountID, jobID int64, doc ingestion.Document) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	dir, err := os.MkdirTemp("", "offbook-statement-")
	if err != nil {
		h.failJob(userID, jobID, "unavailable", "Could not prepare a temporary workspace for this statement. Nothing was sent.", "not_sent")
		return
	}
	defer func() { _ = os.RemoveAll(dir) }()

	mt := strings.ToLower(strings.TrimSpace(doc.MIME))
	if i := strings.IndexByte(mt, ';'); i >= 0 {
		mt = strings.TrimSpace(mt[:i])
	}
	switch mt {
	case "application/pdf":
		path := filepath.Join(dir, "statement.pdf")
		if err := os.WriteFile(path, doc.Data, 0o600); err != nil {
			h.failJob(userID, jobID, "unavailable", "Could not prepare the statement locally. Nothing was sent.", "not_sent")
			return
		}
		info, err := ingestion.AnalyzePDF(path)
		if err != nil {
			code, msg := localFileFailure(err)
			h.failJob(userID, jobID, code, msg, "not_sent")
			return
		}
		doc.PDF = info
		if ai.ExtractionUsesPageImages(target) {
			imgs, err := ingestion.RenderPDFPages(path, dir)
			if err != nil {
				code, msg := localFileFailure(err)
				h.failJob(userID, jobID, code, msg, "not_sent")
				return
			}
			doc.PageImages = imgs
		}
	case "image/png", "image/jpeg", "image/gif", "image/webp":
	default:
		h.failJob(userID, jobID, "unsupported", "This file type is not supported. Choose a PDF or a PNG, JPEG, GIF or WebP photo.", "not_sent")
		return
	}
	doc.Method = ai.ExtractionMethod(target, mt)
	doc.TargetHost = target.Host
	doc.Model = target.Model
	doc.Effort = target.Effort
	doc.TargetVersion = ""
	doc.Filename = sanitizeUploadName(doc.Filename)

	extractor, err := ai.NewDocumentExtractor(target)
	if err != nil || extractor == nil {
		h.failJob(userID, jobID, "unauthorized", "The selected connection is not usable. Ask an administrator to update it in Settings. Nothing was sent.", "not_sent")
		return
	}
	if _, err := h.svc.BeginExtractionDispatch(ctx, userID, jobID, target.Provider); err != nil {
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
	default:
		return "invalid_file", "This file could not be validated. Choose it again. Nothing was sent."
	}
}

func extractionFailure(err error) (code, message, dispatch string) {
	switch {
	case errors.Is(err, ai.ErrUnauthorized):
		return "unauthorized", "The selected connection rejected its saved key. Ask an administrator to update the connection in Settings. Nothing was saved.", "received"
	case errors.Is(err, ai.ErrQuota):
		return "quota", "The selected AI account has reached its quota or billing limit. Nothing was saved and no request was retried.", "received"
	case errors.Is(err, ai.ErrRateLimited):
		return "limited", "The provider asked us to slow down. Nothing was saved and the request was not retried.", "received"
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, ai.ErrTimeout):
		return "timeout", "No entries saved. The provider may have charged for this request. Do not click Send again unless you intend to make a new request.", "may_have_sent"
	case errors.Is(err, context.Canceled):
		return "interrupted", "The extraction was interrupted. No entries saved; the provider may have charged for this request.", "may_have_sent"
	case errors.Is(err, ingestion.ErrIncompleteExtraction):
		return "incomplete", "The provider response was cut off before the statement was complete. No partial preview can be saved. Choose the file again only if you intend a new request.", "received"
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
