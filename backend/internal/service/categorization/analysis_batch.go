package categorization

import "context"

// AnalysisBatchInfo identifies the background job batch currently being sent
// so provider diagnostics can name the batch without logging request content.
type AnalysisBatchInfo struct {
	JobID    int64
	Sequence int
}

type analysisBatchKey struct{}

func WithAnalysisBatch(ctx context.Context, info AnalysisBatchInfo) context.Context {
	return context.WithValue(ctx, analysisBatchKey{}, info)
}

func AnalysisBatch(ctx context.Context) AnalysisBatchInfo {
	if ctx == nil {
		return AnalysisBatchInfo{}
	}
	info, _ := ctx.Value(analysisBatchKey{}).(AnalysisBatchInfo)
	return info
}
