package handler

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ai"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// csvMappingTimeout bounds one column-mapping request. A failure only falls
// back to the manual mapper, so it never blocks a preview for long.
const csvMappingTimeout = 60 * time.Second

// csvFileTimeout bounds all the parts of one file. With the column request
// before it, a preview stays below the time that frontend/nginx.conf waits.
const csvFileTimeout = 100 * time.Second

// mapCSVWithAI asks the configured Statement extraction target for a column
// mapping when local detection failed on a preview, or left out a column that a
// file of units needs. Before anything leaves Offbook, the account must still be
// visible to its owner and the consent is recorded in ingestion_jobs; the
// outbound request contains only the headings and a few redacted rows. The
// answer is checked against the original CSV by ingestion. Any problem leaves
// the manual mapper with its samples.
func (h *TransactionHandler) mapCSVWithAI(c *gin.Context, userID, accountID int64, doc ingestion.Document, ue *ingestion.UnmappableError) (*ingestion.Extraction, error) {
	if h.globalAI == nil || len(ue.Samples) == 0 || len(ue.Headers) == 0 {
		return nil, ue
	}
	if _, err := h.svc.ImportAccount(c.Request.Context(), userID, accountID); err != nil {
		return nil, err
	}
	version := strings.TrimSpace(c.PostForm("config_version"))
	resolved, err := h.globalAI.ResolveVersion(c.Request.Context(), model.AIUseCaseStatementExtraction, version)
	if err != nil || resolved == nil {
		if errors.Is(err, service.ErrAISettingsChanged) {
			ue.AIStatus = "target_changed"
		} else {
			ue.AIStatus = "unavailable"
		}
		return nil, ue
	}
	audit, err := h.svc.StartCSVMappingAudit(c.Request.Context(), userID, accountID, resolved.ConnectionID, resolved.Provider, version, sanitizeUploadName(doc.Filename))
	if err != nil {
		if errors.Is(err, service.ErrAccountNotFound) {
			return nil, err
		}
		ue.AIStatus = "unavailable"
		return nil, ue
	}
	if err := h.svc.MarkCSVMappingDispatched(c.Request.Context(), userID, audit.ID); err != nil {
		ue.AIStatus = "unavailable"
		return nil, ue
	}
	rows := make([][]string, 0, len(ue.Samples))
	for _, sample := range ue.Samples {
		rows = append(rows, sample.Values)
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), csvMappingTimeout)
	defer cancel()
	proposal, err := ai.SuggestCSVMapping(ctx, resolved, ue.Headers, rows)
	if err != nil {
		ue.AIStatus = "unavailable"
		return nil, ue
	}
	// The answer arrived; an audit update failure does not make it unusable.
	_, _ = h.svc.MarkCSVMappingAnswered(c.Request.Context(), userID, audit.ID)
	suggested, err := ingestion.ApplyMappingProposal(doc.Data, proposal)
	if err != nil {
		ue.AIStatus = "unavailable"
		return nil, ue
	}
	if suggested.Result != nil {
		return suggested.Result.Extraction(), nil
	}
	ue.AIStatus = "uncertain"
	mapping := suggested.Mapping
	ue.Suggestion = &mapping
	if len(suggested.Missing) > 0 {
		ue.Missing = suggested.Missing
	}
	if len(suggested.Samples) > 0 {
		ue.Samples = suggested.Samples
	}
	return nil, ue
}

// moneyInOtherCurrency reports whether a file prints currencies, one of them not
// the account's, without a word on which is the currency of its money. That money
// would silently count as the account's.
func (h *TransactionHandler) moneyInOtherCurrency(ctx context.Context, userID, accountID int64, ext *ingestion.Extraction) (bool, error) {
	if len(ext.Currencies) == 0 {
		return false, nil
	}
	own, err := h.svc.ImportCurrency(ctx, userID, accountID)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(ext.Currencies, func(code string) bool { return !strings.EqualFold(code, own) }), nil
}

// completeCSVMapping asks for the columns that a file lacks after the familiar
// headings are matched: what a line of units did, its money, or the currency of
// that. Without them a sale would look like a purchase. The columns that were
// matched stay.
func (h *TransactionHandler) completeCSVMapping(c *gin.Context, userID, accountID int64, doc ingestion.Document, ext *ingestion.Extraction) (*ingestion.Extraction, error) {
	unmappable := &ingestion.UnmappableError{Headers: ext.Headers, Samples: ext.Samples}
	mapped, err := h.mapCSVWithAI(c, userID, accountID, doc, unmappable)
	var still *ingestion.UnmappableError
	if err != nil && !errors.As(err, &still) {
		return nil, err
	}
	found := unmappable.Suggestion
	if mapped != nil {
		found = &mapped.Mapping
	}
	if found == nil {
		return ext, nil
	}
	doc.CSVMapping = ext.Mapping.Completed(*found)
	if mapped, err = h.registry.For(doc.MIME).Extract(c.Request.Context(), doc); err != nil {
		return ext, nil
	}
	return mapped, nil
}
