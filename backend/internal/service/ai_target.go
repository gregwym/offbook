package service

import (
	"context"
	"time"

	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

// ResolvedProvider is one AI use case resolved to a concrete destination: the
// connection, model and thinking depth an administrator saved, plus the
// decrypted credential. It never leaves the server.
type ResolvedProvider struct {
	Key          string // use case
	ConnectionID int64
	Provider     string // protocol: "claude" | "ollama" | "openai"
	Endpoint     string
	Host         string // for display
	Model        string // "" keeps the provider's default
	Effort       string // "" sends no thinking depth
	Token        string // "" sends no credential
	// Since is when automatic classification was switched on; nil elsewhere.
	Since *time.Time

	// ClassificationPrompt replaces the default guidance for one run, never
	// stored in Settings.
	ClassificationPrompt string `json:"-"`
}

// SameDestination reports whether two resolutions send the same request to
// the same place. A replaced key is still the same destination.
func (p *ResolvedProvider) SameDestination(o *ResolvedProvider) bool {
	return p != nil && o != nil && p.ConnectionID == o.ConnectionID && p.Provider == o.Provider &&
		p.Endpoint == o.Endpoint && p.Model == o.Model && p.Effort == o.Effort
}

// TargetSource answers where classification requests go right now. It returns
// nil when classification is switched off.
type TargetSource func(ctx context.Context) (*ResolvedProvider, error)

// CategorizerFactory builds the client for a resolved destination.
type CategorizerFactory func(*ResolvedProvider) (categorization.Categorizer, error)

// AnalysisFailure is why a classification request failed, as shown to the
// owner.
type AnalysisFailure string

func (e AnalysisFailure) Error() string { return string(e) }

const (
	AnalysisDenied      AnalysisFailure = "ANALYSIS_DENIED"
	AnalysisRejected    AnalysisFailure = "ANALYSIS_REJECTED"
	AnalysisLimited     AnalysisFailure = "ANALYSIS_LIMITED"
	AnalysisQuota       AnalysisFailure = "ANALYSIS_QUOTA"
	AnalysisTimeout     AnalysisFailure = "ANALYSIS_TIMEOUT"
	AnalysisTruncated   AnalysisFailure = "ANALYSIS_TRUNCATED"
	AnalysisInvalid     AnalysisFailure = "ANALYSIS_INVALID"
	AnalysisUnavailable AnalysisFailure = "ANALYSIS_UNAVAILABLE"
	AnalysisSettings    AnalysisFailure = "ANALYSIS_SETTINGS"
)

// classificationWake tells the classification worker, which runs in the same
// process, that there may be work. What to do follows from the ledger, so a
// lost signal only means waiting for the worker's next look.
var classificationWake = make(chan struct{}, 1)

// NotifyClassificationWork is called after transactions were added or
// changed. Calling it before the transaction commits is fine: the worker
// waits a moment before it reads.
func NotifyClassificationWork() {
	select {
	case classificationWake <- struct{}{}:
	default:
	}
}

func ClassificationWake() <-chan struct{} { return classificationWake }
