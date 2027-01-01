// Package mcpserver serves Offbook's Model Context Protocol endpoint
// (Streamable HTTP, stateless, JSON responses). It owns the transport,
// authentication, input checks and limits. The tools are in package mcptools.
package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/gregwym/offbook/backend/internal/mcpscope"
	"github.com/gregwym/offbook/backend/internal/service"
)

// Path is the route under /api/v1 that Register serves.
const Path = "/mcp"

const (
	maxMessageBytes = 1 << 20
	maxSecretLength = 512
)

// Principal is who a request acts for and what the key may read. Empty Scopes
// means full access.
type Principal struct {
	UserID int64
	Scopes []string
}

// Keys finds the principal a presented bearer key belongs to.
type Keys interface {
	Authenticate(ctx context.Context, key string) (userID int64, scopes []string, known bool, err error)
}

// Tool is one operation offered to a client. Its caller comes from the key,
// never from the input.
type Tool struct {
	spec  *mcp.Tool
	debug bool
	call  func(ctx context.Context, userID int64, raw json.RawMessage) (any, error)
}

// Effect tells a client what calling a tool can do.
type Effect struct{ Writes, Destroys, Repeats bool }

// ForDebug offers the tool only to Debug keys.
func (t Tool) ForDebug() Tool {
	t.debug = true
	return t
}

// NewTool describes a tool. I is a struct whose JSON fields are the input.
func NewTool[I any](name, title, about string, effect Effect, call func(context.Context, int64, I) (any, error)) Tool {
	input := NewInput[I]()
	return Tool{
		spec: &mcp.Tool{
			Name: name, Title: title, Description: about, InputSchema: input.Schema(),
			Annotations: &mcp.ToolAnnotations{
				Title: title, ReadOnlyHint: !effect.Writes, DestructiveHint: &effect.Destroys,
				IdempotentHint: !effect.Writes || effect.Repeats, OpenWorldHint: new(false),
			},
		},
		call: func(ctx context.Context, userID int64, raw json.RawMessage) (any, error) {
			in, err := input.Decode(raw)
			if err != nil {
				return nil, err
			}
			return call(ctx, userID, in)
		},
	}
}

// Options configures the handler.
type Options struct {
	Version      string
	Instructions string
	Keys         Keys
	Tools        []Tool
	// Logf receives failures, without secrets or record contents.
	Logf func(format string, args ...any)
}

// Handler is the MCP endpoint.
type Handler struct {
	Options
	next http.Handler
}

type principalKey struct{}

// Scopes returns the presented key's scopes. An empty list means full access.
func Scopes(ctx context.Context) []string {
	p, _ := ctx.Value(principalKey{}).(Principal)
	return p.Scopes
}

func withPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, p)
}

func NewHandler(opts Options) *Handler {
	h := &Handler{Options: opts}
	cache := mcp.NewSchemaCache()
	// Stateless: every request gets its own server bound to its own user, so
	// nothing carries over from one key to the next.
	h.next = mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		p, ok := r.Context().Value(principalKey{}).(Principal)
		if !ok {
			return nil
		}
		server := mcp.NewServer(&mcp.Implementation{Name: "offbook", Version: opts.Version},
			&mcp.ServerOptions{Instructions: opts.Instructions, SchemaCache: cache})
		access := mcpscope.New(p.Scopes)
		for _, tool := range opts.Tools {
			// A limited key is read-only: its tool list carries only read-only tools.
			if !access.Full() && !tool.spec.Annotations.ReadOnlyHint || tool.debug && !access.Debug() {
				continue
			}
			server.AddTool(tool.spec, h.run(tool, p))
		}
		return server
	}, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true, MaxRequestBodyBytes: maxMessageBytes})
	return h
}

// Register serves the endpoint on g, outside the session middleware: the
// bearer key is its only authentication.
func (h *Handler) Register(g *gin.RouterGroup) {
	g.Match([]string{http.MethodPost, http.MethodGet, http.MethodDelete}, Path, gin.WrapH(h))
}

// ServeHTTP authenticates the request, then serves MCP for its user.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	secret, ok := bearerSecret(r.Header.Values("Authorization"))
	if !ok {
		writeError(w, http.StatusUnauthorized, "Bearer", "A bearer credential is required.", "MCP_UNAUTHORIZED")
		return
	}
	userID, scopes, known, err := h.Keys.Authenticate(r.Context(), secret)
	if err != nil {
		h.Logf("mcp: check credential failed (%T)", err)
		writeError(w, http.StatusServiceUnavailable, "", "Credentials cannot be checked right now.", "MCP_UNAVAILABLE")
		return
	}
	if !known {
		writeError(w, http.StatusUnauthorized, `Bearer error="invalid_token"`, "The credential is not valid.", "MCP_UNAUTHORIZED")
		return
	}
	principal := Principal{UserID: userID, Scopes: scopes}
	h.next.ServeHTTP(w, r.WithContext(withPrincipal(r.Context(), principal)))
}

// run calls a tool. Only messages written for the client reach it; other
// failures are logged by type.
func (h *Handler) run(tool Tool, principal Principal) mcp.ToolHandler {
	return func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		ctx = withPrincipal(ctx, principal)
		out, err := tool.call(ctx, principal.UserID, req.Params.Arguments)
		if err != nil {
			var input *service.InputError
			if errors.As(err, &input) {
				return failure(err.Error()), nil
			}
			h.Logf("mcp: tool %s failed (%T)", tool.spec.Name, err)
			if tool.spec.Annotations.ReadOnlyHint {
				return failure("Offbook could not complete this read."), nil
			}
			return failure("Offbook could not confirm the result. Read the current records or receipts before trying again."), nil
		}
		raw, err := json.Marshal(out)
		if err != nil {
			h.Logf("mcp: encode %s result (%T)", tool.spec.Name, err)
			return failure("Offbook could not return this result."), nil
		}
		if len(raw) > maxMessageBytes {
			return failure("This result is too large. Ask for less at a time."), nil
		}
		// Both forms carry the same object, for clients that read only one.
		return &mcp.CallToolResult{
			Content:           []mcp.Content{&mcp.TextContent{Text: string(raw)}},
			StructuredContent: json.RawMessage(raw),
		}, nil
	}
}

func failure(text string) *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: text}}}
}

// bearerSecret extracts the secret from exactly one "Bearer <secret>" header.
func bearerSecret(values []string) (string, bool) {
	if len(values) != 1 {
		return "", false
	}
	scheme, secret, ok := strings.Cut(values[0], " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	if secret == "" || len(secret) > maxSecretLength || strings.ContainsAny(secret, " \t") {
		return "", false
	}
	return secret, true
}

func writeError(w http.ResponseWriter, status int, challenge, message, code string) {
	if challenge != "" {
		w.Header().Set("WWW-Authenticate", challenge)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": message, "code": code})
}
