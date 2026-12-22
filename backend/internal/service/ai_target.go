package service

import (
	"context"
	"time"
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

	// Per-request values set by an owner's analysis, never stored.
	ClassificationPrompt string `json:"-"`
	ScanAnalysis         bool   `json:"-"`
}

// sameDestination reports whether two resolutions send the same request to
// the same place. A replaced key is still the same destination.
func (p *ResolvedProvider) sameDestination(o *ResolvedProvider) bool {
	return p != nil && o != nil && p.ConnectionID == o.ConnectionID && p.Provider == o.Provider &&
		p.Endpoint == o.Endpoint && p.Model == o.Model && p.Effort == o.Effort
}

// TargetSource answers where classification requests go right now. It returns
// nil when classification is switched off.
type TargetSource func(ctx context.Context) (*ResolvedProvider, error)
