// Package ai asks the models an administrator connected: which category a
// merchant belongs to, what a statement says and which models a connection
// offers. It speaks three protocols (OpenAI, Claude, Ollama) over plain HTTP
// and only ever contacts the connection it is given.
package ai

import (
	"errors"
	"net/http"
)

const (
	// DefaultOpenAIBaseURL and DefaultOllamaBaseURL are used by a connection
	// without its own address.
	DefaultOpenAIBaseURL  = "https://api.openai.com/v1"
	DefaultOllamaBaseURL  = "http://localhost:11434"
	defaultClaudeEndpoint = "https://api.anthropic.com/v1/messages"
	anthropicVersion      = "2023-06-01"
)

// Failure classes shown to the owner. The provider's own reply is never
// attached: proxies can echo keys, headers or statement text.
var (
	ErrUnauthorized = errors.New("ai: provider rejected credentials")
	ErrRateLimited  = errors.New("ai: provider rate limit or request cap reached")
	ErrQuota        = errors.New("ai: provider quota exhausted")
	ErrTimeout      = errors.New("ai: provider request timed out")
	ErrUnavailable  = errors.New("ai: provider unavailable")
	ErrRejected     = errors.New("ai: provider rejected the request")
	ErrUnsupported  = errors.New("ai: provider/model does not support this input")
)

// noRedirect keeps the saved key from being forwarded to another address.
func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

type openAIMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type ollamaMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}
