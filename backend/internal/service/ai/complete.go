package ai

import (
	"context"
	"errors"
	"log"
	"strings"

	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

// complete asks one question about categories or names and returns the text of
// the answer. Every failure is a service.AnalysisFailure.
func (c *PatternCategorizer) complete(ctx context.Context, q question) (string, error) {
	text, err := c.ask(ctx, q)
	var reply replyError
	switch {
	case err == nil:
		return text, nil
	case errors.As(err, &reply):
		return "", c.reject(ctx, q, "envelope", reply.finish, 0, 0)
	case errors.Is(err, errCutOff):
		return "", service.AnalysisTruncated
	case errors.Is(err, ErrUnauthorized):
		return "", errors.Join(service.AnalysisDenied, ErrUnauthorized)
	case errors.Is(err, ErrRejected), errors.Is(err, ErrUnsupported):
		return "", service.AnalysisRejected
	case errors.Is(err, ErrTimeout):
		return "", service.AnalysisTimeout
	case errors.Is(err, ErrQuota):
		return "", service.AnalysisQuota
	case errors.Is(err, ErrRateLimited):
		return "", service.AnalysisLimited
	}
	return "", service.AnalysisUnavailable
}

// reject logs why a reply was unusable, without its content.
func (c *PatternCategorizer) reject(ctx context.Context, q question, reason, finish string, valid, invalid int) error {
	batch := categorization.AnalysisBatch(ctx)
	log.Printf("ai: %s reply rejected provider=%s run=%d batch=%d reason=%s finish_reason=%s valid_rows=%d invalid_rows=%d",
		q.kind, c.provider, batch.JobID, batch.Sequence, reason, finish, valid, invalid)
	return service.AnalysisInvalid
}

// unfence drops a Markdown code fence around a reply.
func unfence(text string) string {
	s := strings.TrimSpace(text)
	if rest, ok := strings.CutPrefix(s, "```"); ok {
		rest = strings.TrimPrefix(strings.TrimPrefix(rest, "json"), "csv")
		s = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(rest), "```"))
	}
	return s
}

// object cuts the outermost JSON object out of a reply.
func object(s string) string {
	if start, end := strings.IndexByte(s, '{'), strings.LastIndexByte(s, '}'); start >= 0 && end >= start {
		return s[start : end+1]
	}
	return s
}

func listOf(name string, required []string, fields map[string]any) map[string]any {
	return map[string]any{
		"type": "object", "required": []string{name},
		"properties": map[string]any{name: map[string]any{
			"type": "array", "items": map[string]any{"type": "object", "properties": fields, "required": required},
		}},
	}
}

func jsonType(name string) map[string]any { return map[string]any{"type": name} }
