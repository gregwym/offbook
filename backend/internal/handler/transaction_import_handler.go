package handler

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ai"
	"github.com/gregwym/offbook/backend/internal/service/auth"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// registerImports wires the imports of one user. An import is a job: a file for
// one account, read, previewed, then committed or discarded, and undoable.
func (h *TransactionHandler) registerImports(g *gin.RouterGroup) {
	g.GET("/imports", h.ImportHistory)
	g.POST("/imports", h.Import)
	g.GET("/imports/:id", h.ImportJob)
	g.POST("/imports/:id/read", h.ImportRead)
	// Reading can ask AI. Committing never does (ADR 0019).
	g.POST("/imports/:id/commit", h.ImportCommit)
	g.POST("/imports/:id/discard", h.ImportDiscard)
	g.POST("/imports/:id/undo", h.ImportUndo)
}

// importAccount reads the account an import is for from the query. It comes
// before the body, so an upload for no account is refused without reading it.
func importAccount(c *gin.Context) (int64, bool) {
	id, err := strconv.ParseInt(c.Query("account_id"), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "account_id is required", "code": "INVALID_REQUEST"})
		return 0, false
	}
	return id, true
}

// ImportHistory lists an account's committed imports, newest first, and next to
// them the attempts that still run or wait and those that failed.
func (h *TransactionHandler) ImportHistory(c *gin.Context) {
	id, ok := importAccount(c)
	if !ok {
		return
	}
	uid := auth.MustUserID(c.Request.Context())
	entries, err := h.svc.ListImportHistory(c.Request.Context(), uid, id)
	if err != nil {
		h.writeImportError(c, err)
		return
	}
	active, err := h.svc.ListActiveImportJobs(c.Request.Context(), uid, id)
	if err != nil {
		h.writeImportError(c, err)
		return
	}
	failed, err := h.svc.ListFailedImports(c.Request.Context(), uid, id)
	if err != nil {
		h.writeImportError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": entries, "total": len(entries), "active": active, "failed": failed})
}

// ImportJob returns only the session user's own extraction job and, once
// extracted, a deterministic preview recomputed from staged data without any
// model call.
func (h *TransactionHandler) ImportJob(c *gin.Context) {
	jobID, ok := parseID(c)
	if !ok {
		return
	}
	v, err := h.svc.GetImportJob(c.Request.Context(), auth.MustUserID(c.Request.Context()), jobID)
	if err != nil {
		h.writeImportError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": v})
}

func (h *TransactionHandler) ImportDiscard(c *gin.Context) {
	jobID, ok := parseID(c)
	if !ok {
		return
	}
	v, err := h.svc.DiscardImportJob(c.Request.Context(), auth.MustUserID(c.Request.Context()), jobID)
	if err != nil {
		h.writeImportError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": v})
}

// ImportUndo removes the rows a committed import created.
func (h *TransactionHandler) ImportUndo(c *gin.Context) {
	jobID, ok := parseID(c)
	if !ok {
		return
	}
	var review service.ImportReview
	if c.Request.ContentLength != 0 && c.ShouldBindJSON(&review) != nil {
		c.JSON(400, gin.H{"error": "Invalid review", "code": "INVALID_REQUEST"})
		return
	}
	entry, err := h.svc.Reviewing(review).UndoImport(c.Request.Context(), auth.MustUserID(c.Request.Context()), jobID)
	if err != nil {
		h.writeImportError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": entry})
}

const aiNotConnected = "No AI is connected to read statements. Connect one in Settings first, or import a CSV file."

// Import takes a statement of any kind, a CSV, a PDF or a photo, and has it read in
// the background as a job. Multipart fields:
//
//	file            — the statement (required)
//	consent         — "true" allows sending what the notice next to the button
//	                  names to the selected AI. Only a CSV is read without it.
//	config_version  — the AI settings that the owner saw with that notice
//	allow_duplicate — "true" to read a file that is in this account already
//
// It writes no transactions. The client polls the job, reviews its preview and
// then posts to the commit endpoint.
func (h *TransactionHandler) Import(c *gin.Context) {
	id, ok := importAccount(c)
	if !ok {
		return
	}
	doc, ok := uploadedStatement(c)
	if !ok {
		return
	}
	// A type that cannot be read is refused when the job starts.
	kind, _ := ingestion.StatementKind(doc)
	userID := auth.MustUserID(c.Request.Context())
	version := strings.TrimSpace(c.PostForm("config_version"))
	target, ok := h.importTarget(c, userID, kind, c.PostForm("consent") == "true", version)
	if !ok {
		return
	}
	connection, consentedAt := consentTo(target)
	job, created, err := h.svc.StartStatementExtraction(c.Request.Context(), userID, id, connection, doc, consentedAt, version, c.PostForm("allow_duplicate") == "true")
	if err != nil {
		h.writeImportError(c, err)
		return
	}
	// Only the request that created the job may launch execution. A
	// resumed, duplicate or conflicting request just returns the same job.
	if created && job.Status == "processing" {
		go h.runImport(target, userID, id, job.ID, doc)
	}
	c.JSON(http.StatusAccepted, gin.H{"data": job})
}

// ImportRead reads a CSV that waits for its owner once more: with the columns that
// the owner chose, with AI, or both.
func (h *TransactionHandler) ImportRead(c *gin.Context) {
	jobID, ok := parseID(c)
	if !ok {
		return
	}
	var in struct {
		Columns       *ingestion.ColumnMapping `json:"columns"`
		Consent       bool                     `json:"consent"`
		ConfigVersion string                   `json:"config_version"`
	}
	if c.ShouldBindJSON(&in) != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid columns", "code": "INVALID_REQUEST"})
		return
	}
	userID := auth.MustUserID(c.Request.Context())
	target, ok := h.importTarget(c, userID, "csv", in.Consent, in.ConfigVersion)
	if !ok {
		return
	}
	connection, consentedAt := consentTo(target)
	job, doc, err := h.svc.ReadCSVAgain(c.Request.Context(), userID, jobID, connection, in.Columns, consentedAt, in.ConfigVersion)
	if err != nil {
		h.writeImportError(c, err)
		return
	}
	go h.runImport(target, userID, job.AccountID, jobID, doc)
	c.JSON(http.StatusAccepted, gin.H{"data": job})
}

func consentTo(target *service.ResolvedProvider) (connection int64, at *time.Time) {
	if target == nil {
		return 0, nil
	}
	return target.ConnectionID, new(time.Now())
}

// uploadedStatement reads the file of an upload. The whole request has one limit
// (#960), and nginx applies the same to this path.
func uploadedStatement(c *gin.Context) (doc ingestion.Document, ok bool) {
	refuse := func(err error) {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) || errors.Is(err, service.ErrImportFileTooLarge) {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": service.ErrImportFileTooLarge.Error(), "code": "FILE_TOO_LARGE"})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": "file is required", "code": "INVALID_REQUEST"})
	}
	if c.Request.ContentLength > service.MaxStatementUploadBytes {
		refuse(service.ErrImportFileTooLarge)
		return doc, false
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, service.MaxStatementUploadBytes)
	if err := c.Request.ParseMultipartForm(service.MaxStatementUploadBytes); err != nil {
		refuse(err)
		return doc, false
	}
	defer func() { _ = c.Request.MultipartForm.RemoveAll() }()
	header, err := c.FormFile("file")
	if err != nil {
		refuse(err)
		return doc, false
	}
	f, err := header.Open()
	if err != nil {
		refuse(err)
		return doc, false
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(f)
	if err != nil {
		refuse(err)
		return doc, false
	}
	return ingestion.Document{
		Filename: header.Filename, MIME: ingestion.MediaType(header.Header.Get("Content-Type"), header.Filename),
		Data: data, ChosenAt: time.Now(),
	}, true
}

// importTarget is the AI that may read a file: the one that the owner saw and
// allowed. It is nil for a CSV that is read without AI. When the file cannot be
// read that way, it answers the request and ok is false.
func (h *TransactionHandler) importTarget(c *gin.Context, userID int64, kind string, consent bool, version string) (target *service.ResolvedProvider, ok bool) {
	optional := kind == "csv"
	if optional && (!consent || h.globalAI == nil) {
		return nil, true
	}
	if h.globalAI == nil {
		c.JSON(http.StatusNotImplemented, gin.H{"error": aiNotConnected, "code": "AI_IMPORT_UNAVAILABLE"})
		return nil, false
	}
	if !consent {
		c.JSON(http.StatusBadRequest, gin.H{
			"error": "consent is required: reading sends this document to the selected AI connection",
			"code":  "IMPORT_CONSENT_REQUIRED",
		})
		return nil, false
	}
	ctx := c.Request.Context()
	target, err := h.globalAI.ResolveVersion(ctx, model.AIUseCaseStatementExtraction, version)
	if errors.Is(err, service.ErrAISettingsChanged) {
		settings, err := h.globalAI.Get(ctx, userID)
		if err != nil {
			h.writeImportError(c, err)
			return nil, false
		}
		c.JSON(http.StatusConflict, gin.H{
			"error": "The AI settings changed before sending. Nothing was sent; review the new destination and try again.",
			"code":  "AI_TARGET_CHANGED",
			"data":  settings,
		})
		return nil, false
	}
	if err != nil {
		h.writeImportError(c, err)
		return nil, false
	}
	if optional {
		return target, true
	}
	if target == nil {
		c.JSON(http.StatusConflict, gin.H{"error": aiNotConnected, "code": "AI_IMPORT_UNAVAILABLE"})
		return nil, false
	}
	if target.Provider == "ollama" {
		// Check the selected model's advertised capabilities before creating
		// or dispatching a job. Unsupported image input is blocked entirely;
		// no other provider or model is tried.
		probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		reads, err := ai.Connection{Protocol: target.Provider, Endpoint: target.Endpoint}.ReadsImages(probeCtx, target.Model)
		cancel()
		if err != nil || !reads {
			c.JSON(http.StatusUnprocessableEntity, gin.H{
				"error": "The selected Ollama model does not advertise image input, so it cannot read statements or photos. Nothing was sent to the model; ask an administrator to choose an image-capable model.",
				"code":  "AI_MODEL_UNSUPPORTED",
			})
			return nil, false
		}
	}
	return target, true
}

// ImportCommit applies what a job has staged. No second extractor egress: the
// staged rows are re-validated, deduped, and inserted.
func (h *TransactionHandler) ImportCommit(c *gin.Context) {
	jobID, ok := parseID(c)
	if !ok {
		return
	}
	var payload struct {
		service.ImportReview
		RowCategories map[string]int64 `json:"row_categories,omitempty"`
	}
	if c.Request.ContentLength != 0 && c.ShouldBindJSON(&payload) != nil {
		c.JSON(400, gin.H{"error": "Invalid review", "code": "INVALID_REQUEST"})
		return
	}
	payload.Activities = normalizeReviewActivities(payload.Activities)
	res, err := h.svc.Reviewing(payload.ImportReview).CommitJob(c.Request.Context(), auth.MustUserID(c.Request.Context()), jobID, payload.RowCategories)
	if err != nil {
		h.writeImportError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": res})
}

// writeImportError maps AI-import domain + extraction errors to HTTP codes.
func (h *TransactionHandler) writeImportError(c *gin.Context, err error) {
	var dup *service.DuplicateStatementError
	switch {
	case errors.Is(err, service.ErrDifferenceChanged):
		c.JSON(409, gin.H{"error": "The records changed or the link cannot be verified. Review again.", "code": "REVIEW_CHANGED"})
	case errors.Is(err, service.ErrAssetUnconfirmed):
		c.JSON(http.StatusConflict, gin.H{"error": "Enter the ticker of each security that this statement names without one.", "code": "ASSET_UNCONFIRMED"})
	case errors.Is(err, service.ErrAssetKindRequired):
		c.JSON(http.StatusConflict, gin.H{"error": "Choose an asset type for each new symbol before importing.", "code": "ASSET_KIND_REQUIRED"})
	case errors.As(err, &dup):
		c.JSON(http.StatusConflict, gin.H{
			"error": dup.Error() + " — nothing was sent to your AI provider",
			"code":  "DUPLICATE_STATEMENT",
			"prior": dup.Prior,
		})
	case errors.Is(err, ingestion.ErrUnsupportedMediaType):
		c.JSON(http.StatusUnsupportedMediaType, gin.H{"error": err.Error(), "code": "IMPORT_UNSUPPORTED_TYPE"})
	case errors.Is(err, ingestion.ErrEncryptedPDF):
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": err.Error(), "code": "IMPORT_ENCRYPTED"})
	case errors.Is(err, ingestion.ErrInvalidPDF):
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": err.Error(), "code": "IMPORT_INVALID_FILE"})
	case errors.Is(err, ingestion.ErrPDFToolsUnavailable):
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "PDF tools are not available in this server image", "code": "IMPORT_TOOLS_UNAVAILABLE"})
	case errors.Is(err, ingestion.ErrIncompleteExtraction):
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": err.Error(), "code": "IMPORT_INCOMPLETE_EXTRACTION"})
	case errors.Is(err, ingestion.ErrEmptyExtraction):
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "no transactions could be read from this document — try a clearer file", "code": "IMPORT_EMPTY_EXTRACTION"})
	case errors.Is(err, service.ErrImportFileTooLarge):
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": err.Error(), "code": "FILE_TOO_LARGE"})
	case errors.Is(err, service.ErrImportConsentMissing):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "IMPORT_CONSENT_REQUIRED"})
	case errors.Is(err, service.ErrImportTargetChanged):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "AI_TARGET_CHANGED"})
	case errors.Is(err, service.ErrImportNotConfigured):
		c.JSON(http.StatusConflict, gin.H{"error": aiNotConnected, "code": "AI_IMPORT_UNAVAILABLE"})
	case errors.Is(err, ai.ErrUnauthorized):
		c.JSON(http.StatusBadGateway, gin.H{"error": "the selected connection rejected its saved key — ask an administrator to update it in Settings", "code": "AI_PROVIDER_UNAUTHORIZED"})
	case errors.Is(err, service.ErrImportStagingUnavailable):
		c.JSON(http.StatusNotImplemented, gin.H{"error": err.Error(), "code": "AI_IMPORT_UNAVAILABLE"})
	case errors.Is(err, service.ErrImportJobNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error(), "code": "IMPORT_JOB_NOT_FOUND"})
	case errors.Is(err, service.ErrImportJobDiscarded):
		c.JSON(http.StatusConflict, gin.H{"error": "This preview was discarded. Choose the file again to start a new extraction.", "code": "IMPORT_JOB_DISCARDED"})
	case errors.Is(err, service.ErrImportNotUndoable):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "IMPORT_NOT_UNDOABLE"})
	case errors.Is(err, service.ErrImportJobNotPending):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "IMPORT_JOB_NOT_PENDING"})
	default:
		h.writeServiceError(c, err)
	}
}

// normalizeReviewActivities keeps only supported activity choices keyed by a
// source line. The choice never carries an amount or quantity; those still
// come from the uploaded file.
func normalizeReviewActivities(in map[int]string) map[int]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[int]string, len(in))
	for line, raw := range in {
		if line <= 0 {
			continue
		}
		if activity := ingestion.NormalizeActivityChoice(raw); activity != "" {
			out[line] = activity
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (h *TransactionHandler) Evidence(c *gin.Context) {
	id, ok := parseID(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	user := auth.MustUserID(ctx)
	if c.Request.Method == http.MethodPost {
		var in service.EvidenceChoice
		if c.ShouldBindJSON(&in) != nil {
			c.JSON(400, gin.H{"error": "Invalid choice", "code": "INVALID_REQUEST"})
			return
		}
		if err := h.svc.ChooseEvidence(ctx, user, id, in); err != nil {
			h.writeImportError(c, err)
			return
		}
	}
	rows, err := h.svc.Evidence(ctx, user, id)
	if err != nil {
		h.writeImportError(c, err)
		return
	}
	c.JSON(200, gin.H{"data": rows, "total": len(rows)})
}
