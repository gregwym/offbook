package handler

import (
	"context"
	"errors"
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

// mapCSVWithAI asks the configured Statement extraction target for a column
// mapping when local detection failed on a preview. Only the headings and the
// first two data rows go out; the answer is checked against the original CSV
// by ingestion. Any problem leaves the manual mapper with its samples.
func (h *TransactionHandler) mapCSVWithAI(c *gin.Context, doc ingestion.Document, ue *ingestion.UnmappableError) (*ingestion.Extraction, error) {
	if h.globalAI == nil || len(ue.Samples) == 0 || len(ue.Headers) == 0 {
		return nil, ue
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
