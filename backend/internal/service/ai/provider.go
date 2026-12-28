// Package ai asks the models an administrator connected: which category a
// merchant belongs to, what a statement says and which models a connection
// offers. It speaks three protocols (OpenAI, Claude, Ollama) over plain HTTP
// and only ever contacts the connection it is given.
package ai

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"sync/atomic"
	"time"
)

const (
	// DefaultOpenAIBaseURL and DefaultOllamaBaseURL are used by a connection
	// without its own address.
	DefaultOpenAIBaseURL  = "https://api.openai.com/v1"
	DefaultOllamaBaseURL  = "http://localhost:11434"
	defaultClaudeEndpoint = "https://api.anthropic.com/v1/messages"
	anthropicVersion      = "2023-06-01"
	// clientUserAgent identifies Offbook itself on AI requests instead of
	// letting Go's default client name through.
	clientUserAgent = "offbook/1.0"
	// sessionHeader is required by gateways that route requests by session.
	sessionHeader = "x-opencode-session"
)

func setClientUserAgent(header http.Header) {
	header.Set("User-Agent", clientUserAgent)
}

func setSessionID(header http.Header, session string) {
	header.Set(sessionHeader, session)
}

var fallbackSession atomic.Uint64

// newSessionID identifies one AI task without carrying any account or
// statement data.
func newSessionID() string {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return fmt.Sprintf("offbook-%x-%x", time.Now().UnixNano(), fallbackSession.Add(1))
	}
	return "offbook-" + hex.EncodeToString(raw[:])
}

// jobSessionID gives every batch of one analysis job the same identifier
// without exposing its number.
func jobSessionID(jobID int64) string {
	sum := sha256.Sum256([]byte("offbook-session:" + strconv.FormatInt(jobID, 10)))
	return "offbook-" + hex.EncodeToString(sum[:16])
}

type taskSessionKey struct{}

// withTaskSession ties every request made under ctx to one session.
func withTaskSession(ctx context.Context, session string) context.Context {
	return context.WithValue(ctx, taskSessionKey{}, session)
}

// taskSession returns the session of the surrounding extraction, or a new one
// when no caller set it.
func taskSession(ctx context.Context) string {
	if ctx != nil {
		if session, _ := ctx.Value(taskSessionKey{}).(string); session != "" {
			return session
		}
	}
	return newSessionID()
}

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
