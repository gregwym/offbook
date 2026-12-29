package handler

import (
	"context"
	"encoding/json"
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
	// Reading a PDF or a photo sends it to the AI once. Committing does not (ADR 0019).
	g.POST("/imports/extract", h.ImportExtract)
	g.GET("/imports/:id", h.ImportJob)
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

// Import ingests a CSV statement into the account. Multipart form fields:
//
//	file            — the statement file (required); CSV today, PDF/photo later
//	commit          — "true" writes new rows; otherwise (default) preview only
//	date_col        — optional header-name override for the date column (CSV)
//	amount_col      — optional header-name override for the amount column (CSV)
//	description_col — optional header-name override for the description (CSV)
//	debit_col       — optional money-out column, with credit_col: split-column
//	credit_col        statements instead of one signed amount (CSV, #542)
//	balance_col     — optional column with the balance after each line (CSV)
//	currency_col    — optional column with the currency code of the money (CSV)
//	currency_code   — the currency of all the money, if no column has it (CSV)
//	flip_sign       — "true" negates every amount, for exports that list
//	                  purchases as positive (CSV, #542)
//
// The registry selects an extractor by the upload's MIME type (CSV-only in
// phase 1). Omitted *_col fields are auto-detected from common header aliases.
// A file that lists holdings instead is recognized when no column is named.
// The response is an ImportResult: per-row new/duplicate/error classification
// plus totals. A preview run writes nothing.
func (h *TransactionHandler) Import(c *gin.Context) {
	id, ok := importAccount(c)
	if !ok {
		return
	}
	fileHeader, err := c.FormFile("file")
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "file is required", "code": "INVALID_REQUEST"})
		return
	}
	f, err := fileHeader.Open()
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "cannot read uploaded file", "code": "INVALID_REQUEST"})
		return
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(f)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "cannot read uploaded file", "code": "INVALID_REQUEST"})
		return
	}

	var review service.ImportReview
	if raw := c.PostForm("review"); raw != "" && json.Unmarshal([]byte(raw), &review) != nil {
		c.JSON(400, gin.H{"error": "Invalid review", "code": "INVALID_REQUEST"})
		return
	}
	review.Activities = normalizeReviewActivities(review.Activities)
	var rowCategories map[string]int64
	if raw := c.PostForm("row_categories"); raw != "" && json.Unmarshal([]byte(raw), &rowCategories) != nil {
		c.JSON(400, gin.H{"error": "Invalid row categories", "code": "INVALID_REQUEST"})
		return
	}
	mapping := ingestion.ColumnMapping{
		Date:        c.PostForm("date_col"),
		Amount:      c.PostForm("amount_col"),
		Debit:       c.PostForm("debit_col"),
		Credit:      c.PostForm("credit_col"),
		Description: c.PostForm("description_col"),
		Balance:     c.PostForm("balance_col"),
		FlipSign:    c.PostForm("flip_sign") == "true",
		DateFormat:  c.PostForm("date_format"),
		Activity:    c.PostForm("activity_col"),
		Symbol:      c.PostForm("symbol_col"),
		Quantity:    c.PostForm("quantity_col"),

		Currency:     c.PostForm("currency_col"),
		CurrencyCode: c.PostForm("currency_code"),
	}
	doc := ingestion.Document{
		Filename:      fileHeader.Filename,
		MIME:          fileHeader.Header.Get("Content-Type"),
		Data:          data,
		CSVMapping:    mapping,
		CSVActivities: review.Activities,
	}
	commit := c.PostForm("commit") == "true"
	ext, err := h.registry.For(doc.MIME).Extract(c.Request.Context(), doc)
	columnHelp := !commit && c.PostForm("ai_mapping") == "true" && !mapping.HasColumns()
	uid := auth.MustUserID(c.Request.Context())
	if err != nil {
		// Only the first preview click with explicit consent asks for column
		// help; a commit or a request that already names columns never calls AI.
		var unmappable *ingestion.UnmappableError
		if errors.As(err, &unmappable) && columnHelp {
			if c.PostForm("consent") != "true" {
				message := "consent is required: column help sends the column headings and a few redacted data rows to the selected AI connection"
				if c.PostForm("ai_activity") == "true" {
					message = "consent is required: help sends the column headings and the redacted transaction details of every line to the selected AI connection"
				}
				c.JSON(http.StatusBadRequest, gin.H{
					"error": message,
					"code":  "IMPORT_CONSENT_REQUIRED",
				})
				return
			}
			mapped, mapErr := h.mapCSVWithAI(c, uid, id, doc, unmappable)
			if mapErr != nil {
				var still *ingestion.UnmappableError
				if !errors.As(mapErr, &still) {
					h.writeImportError(c, mapErr)
					return
				}
			}
			ext, err = mapped, mapErr
		}
		if err != nil {
			h.writeImportParseError(c, err)
			return
		}
	} else {
		unclear, err := h.moneyInOtherCurrency(c.Request.Context(), uid, id, ext)
		if err == nil && columnHelp && c.PostForm("consent") == "true" && (unclear || ext.Mapping.LacksTradeColumn()) {
			ext, err = h.completeCSVMapping(c, uid, id, doc, ext)
		}
		if err != nil {
			h.writeImportError(c, err)
			return
		}
	}
	// No answer says which currency the money is in, so the owner does.
	if unclear, err := h.moneyInOtherCurrency(c.Request.Context(), uid, id, ext); err != nil {
		h.writeImportError(c, err)
		return
	} else if unclear {
		mapping := ext.Mapping
		h.writeImportParseError(c, &ingestion.UnmappableError{Missing: []string{ingestion.FieldCurrency}, Headers: ext.Headers, Samples: ext.Samples, Suggestion: &mapping})
		return
	}
	res, err := h.svc.Reviewing(review).ImportDocumentWithChoices(c.Request.Context(), uid, id, doc, ext, commit, rowCategories)
	if err != nil {
		h.writeImportError(c, err)
		return
	}
	// The expanded consent also covers reading the whole file when the preview
	// leaves a question that its words can answer. Old clients never send
	// ai_activity, so their column-help scope stays a few rows. A commit
	// never calls AI.
	var acceptedActivities map[int]string
	if !commit && c.PostForm("ai_activity") == "true" {
		account, err := h.svc.ImportAccount(c.Request.Context(), uid, id)
		if err != nil {
			h.writeImportError(c, err)
			return
		}
		needed, alike := csvUnresolvedLines(ext, model.IsPortfolioAccountType(account.AccountType))
		if len(needed) > 0 || readsBetterWithAI(res) {
			if c.PostForm("consent") != "true" {
				c.JSON(http.StatusBadRequest, gin.H{
					"error": "consent is required: help with a file sends the column headings and the redacted transaction details of every line to the selected AI connection",
					"code":  "IMPORT_CONSENT_REQUIRED",
				})
				return
			}
			reading, err := h.readCSVWithAI(c, uid, id, doc, ext, needed, res)
			if err != nil {
				h.writeImportError(c, err)
				return
			}
			if reading != nil {
				for first, lines := range alike {
					if activity, ok := reading.Activities[first]; ok {
						for _, line := range lines {
							reading.Activities[line] = activity
							needed = append(needed, line)
						}
					}
				}
				chosen, parsed, accepted := applyCSVActivityDecisions(doc.Data, ext.Mapping, review.Activities, reading.Activities, needed)
				if parsed != nil {
					ext = parsed.Extraction()
					review.Activities = chosen
					acceptedActivities = accepted
				}
				if res, err = h.svc.Reviewing(review).PreviewSymbols(c.Request.Context(), uid, id, doc, ext, rowCategories, reading.Kinds, reading.Same); err != nil {
					h.writeImportError(c, err)
					return
				}
				if reading.Partial {
					res.AIFailed = "part"
				}
			}
		}
	}
	for i := range res.Rows {
		if _, ok := acceptedActivities[res.Rows[i].Line]; ok && res.Rows[i].Status != service.ImportError && res.Rows[i].Status != service.ImportReport {
			res.Rows[i].ActivityFromAI = true
		}
	}
	c.JSON(http.StatusOK, gin.H{"data": res})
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

// ImportExtract has the AI read an uploaded statement and stages its preview
// for review. AI egress is the single outbound event and requires explicit
// consent. Multipart fields:
//
//	file    — the statement (required)
//	consent — must be "true"; the upload is sent to the user's AI provider
//	allow_duplicate — "true" to extract a document already imported into this account
//
// Returns an ImportResult preview with a job_id; the client reviews, then POSTs
// to the commit endpoint. Writes no transactions.
func (h *TransactionHandler) ImportExtract(c *gin.Context) {
	id, ok := importAccount(c)
	if !ok {
		return
	}
	// Whole multipart request cap before parsing forms (#960). Nginx applies
	// the same 16 MiB ceiling to exactly this upload path.
	if c.Request.ContentLength > service.MaxStatementUploadBytes {
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": service.ErrImportFileTooLarge.Error(), "code": "FILE_TOO_LARGE"})
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, service.MaxStatementUploadBytes)
	// Parse the multipart envelope under the same whole-request cap before
	// reading any field, so an oversized upload has one uniform 413 path.
	if perr := c.Request.ParseMultipartForm(service.MaxStatementUploadBytes); perr != nil {
		var maxErr *http.MaxBytesError
		if errors.As(perr, &maxErr) {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": service.ErrImportFileTooLarge.Error(), "code": "FILE_TOO_LARGE"})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": "file is required", "code": "INVALID_REQUEST"})
		return
	}
	if c.Request.MultipartForm != nil {
		defer func() { _ = c.Request.MultipartForm.RemoveAll() }()
	}
	fileHeader, err := c.FormFile("file")
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": service.ErrImportFileTooLarge.Error(), "code": "FILE_TOO_LARGE"})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": "file is required", "code": "INVALID_REQUEST"})
		return
	}
	f, err := fileHeader.Open()
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "cannot read uploaded file", "code": "INVALID_REQUEST"})
		return
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(f)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "cannot read uploaded file", "code": "INVALID_REQUEST"})
		return
	}
	if len(data) > service.MaxStatementUploadBytes {
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": service.ErrImportFileTooLarge.Error(), "code": "FILE_TOO_LARGE"})
		return
	}

	userID := auth.MustUserID(c.Request.Context())
	now := time.Now()
	doc := ingestion.Document{
		Filename: fileHeader.Filename,
		MIME:     ingestion.MediaType(fileHeader.Header.Get("Content-Type"), fileHeader.Filename),
		Data:     data,
	}
	if h.globalAI == nil {
		c.JSON(http.StatusNotImplemented, gin.H{"error": aiNotConnected, "code": "AI_IMPORT_UNAVAILABLE"})
		return
	}
	// Consent gate: the document leaves the app for the selected global target.
	if c.PostForm("consent") != "true" {
		c.JSON(http.StatusBadRequest, gin.H{
			"error": "consent is required: extracting sends this document to the selected AI connection",
			"code":  "IMPORT_CONSENT_REQUIRED",
		})
		return
	}

	submittedVersion := strings.TrimSpace(c.PostForm("config_version"))
	resolved, rerr := h.globalAI.ResolveVersion(c.Request.Context(), model.AIUseCaseStatementExtraction, submittedVersion)
	if errors.Is(rerr, service.ErrAISettingsChanged) {
		settings, gerr := h.globalAI.Get(c.Request.Context(), userID)
		if gerr != nil {
			h.writeImportError(c, gerr)
			return
		}
		c.JSON(http.StatusConflict, gin.H{
			"error": "The AI settings changed before sending. Nothing was sent; review the new destination and click Send & preview again.",
			"code":  "AI_TARGET_CHANGED",
			"data":  settings,
		})
		return
	}
	if rerr != nil {
		h.writeImportError(c, rerr)
		return
	}
	if resolved == nil {
		c.JSON(http.StatusConflict, gin.H{
			"error": aiNotConnected,
			"code":  "AI_IMPORT_UNAVAILABLE",
		})
		return
	}
	if resolved.Provider == "ollama" {
		// Check the selected model's advertised capabilities before creating
		// or dispatching a job. Unsupported image input is blocked entirely;
		// no other provider or model is tried.
		probeCtx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
		ok, perr := ai.Connection{Protocol: resolved.Provider, Endpoint: resolved.Endpoint}.ReadsImages(probeCtx, resolved.Model)
		cancel()
		if perr != nil || !ok {
			c.JSON(http.StatusUnprocessableEntity, gin.H{
				"error": "The selected Ollama model does not advertise image input, so it cannot read statements or photos. Nothing was sent to the model; ask an administrator to choose an image-capable model.",
				"code":  "AI_MODEL_UNSUPPORTED",
			})
			return
		}
	}
	job, created, serr := h.svc.StartStatementExtraction(c.Request.Context(), userID, id, resolved.ConnectionID, doc, &now, submittedVersion, c.PostForm("allow_duplicate") == "true")
	if serr != nil {
		h.writeImportError(c, serr)
		return
	}
	// Only the request that created the job may launch execution. A
	// resumed, duplicate or conflicting request just returns the same job.
	if created && job.Status == "processing" {
		go h.runStatementExtraction(resolved, userID, id, job.ID, doc)
	}
	c.JSON(http.StatusAccepted, gin.H{"data": job})
}

// ImportCommit applies the rows staged by a prior ImportExtract call. No second
// extractor egress — the staged rows are re-validated, deduped, and inserted.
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

// writeImportParseError maps ingestion parse failures to 400s with a machine
// code the UI can branch on (e.g. IMPORT_UNMAPPABLE → show column pickers).
func (h *TransactionHandler) writeImportParseError(c *gin.Context, err error) {
	var unmappable *ingestion.UnmappableError
	switch {
	case errors.As(err, &unmappable):
		body := gin.H{
			"error":   unmappable.Error(),
			"code":    "IMPORT_UNMAPPABLE",
			"headers": unmappable.Headers,
			"missing": unmappable.Missing,
			"samples": unmappable.Samples,
		}
		if unmappable.Suggestion != nil {
			body["mapping"] = unmappable.Suggestion
		}
		if unmappable.AIStatus != "" {
			body["ai_status"] = unmappable.AIStatus
		}
		c.JSON(http.StatusBadRequest, body)
	case errors.Is(err, ingestion.ErrEmptyFile), errors.Is(err, ingestion.ErrNoDataRows):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "IMPORT_EMPTY"})
	case errors.Is(err, ingestion.ErrSeveralAccounts):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "IMPORT_SEVERAL_ACCOUNTS"})
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "IMPORT_PARSE_ERROR"})
	}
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
