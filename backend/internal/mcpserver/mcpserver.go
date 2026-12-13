// Package mcpserver serves Offbook's Model Context Protocol
// endpoint (Streamable HTTP, stateless, JSON responses).
//
// Report keys select one book. Debug keys select named detail reads.
// A unified key exposes both sets, with separate book reads and owner-only account operations and corrections.
// Every call rechecks its credential before execution.
package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/gregwym/offbook/backend/internal/model"
)

// Path is the route under /api/v1 that Register serves.
const Path = "/mcp"

const (
	maxRequestBytes = 1 << 20
	maxSecretLength = 512
	serverName      = "offbook"
	instructions    = "Read-only access to one Offbook ledger, chosen when the credential was issued. " +
		"Tools cannot select another user or household and cannot change any data. " +
		"Each report identifies its book as personal or household. Amounts are exact decimal strings. " +
		"The generated_at timestamp is when Offbook prepared the report. Use data_health for available balance observation dates."
)

// Ledger identifies a book resolved from the credential, never from tool input.
type Ledger struct {
	UserID int64
	// HouseholdID is 0 for the user's personal book.
	HouseholdID int64
}

// IsHousehold reports whether the ledger is a household book.
func (l Ledger) IsHousehold() bool { return l.HouseholdID != 0 }

// Grant is what a presented bearer credential resolves to.
type Grant struct {
	KeyHash      string `json:"-"`
	CredentialID int64
	Ledger       Ledger
	Kind         model.MCPKeyKind
}

var (
	// ErrInvalidCredential means the credential is unknown, expired or
	// revoked. The request gets 401.
	ErrInvalidCredential = errors.New("mcpserver: invalid credential")
	// ErrNotAllowed means the credential's user may no longer read its
	// ledger, for example after leaving the household. The read is refused.
	ErrNotAllowed = errors.New("mcpserver: ledger access not allowed")
)

// Grants resolves credentials and re-checks eligibility. The implementation
// owns credential storage (store a hash, never the secret), expiry and
// revocation.
type Grants interface {
	// Resolve is called on every HTTP request with the presented secret. It
	// returns ErrInvalidCredential for an unknown, expired or revoked one.
	Resolve(ctx context.Context, secret string) (Grant, error)
	// Authorize is called immediately before every read. It returns
	// ErrNotAllowed when the grant's user may no longer read the ledger.
	Authorize(ctx context.Context, g Grant) error
}

// Reports reads the reports of one ledger. Every method must be read-only and
// must scope its reads to the ledger it is given. Each type parameter must
// marshal to a JSON object; NewHandler infers the tool output schemas from
// them and validates every result against its schema.
type Reports[O, B, H, D any] interface {
	Overview(ctx context.Context, l Ledger) (O, error)
	// Budgets reads one calendar month, given as YYYY-MM; "" means the
	// current month.
	Budgets(ctx context.Context, l Ledger, month string) (B, error)
	Holdings(ctx context.Context, l Ledger) (H, error)
	DataHealth(ctx context.Context, l Ledger) (D, error)
}

// Options configures the handler.
type Options struct {
	// Version is reported to clients as the server version.
	Version string
	// Logf receives failures. Secrets are never passed to it.
	Logf func(format string, args ...any)
	// DebugTools registers the reads offered to a debug credential.
	DebugTools func(*DebugTools)
}

// Handler is the MCP endpoint as an http.Handler.
type Handler struct {
	grants Grants
	logf   func(format string, args ...any)
	next   http.Handler
}

// Register serves the endpoint at Path on g. Mount it on the /api/v1 group,
// outside the session middleware: the bearer credential is its only
// authentication.
func (h *Handler) Register(g *gin.RouterGroup) {
	g.Match([]string{http.MethodPost, http.MethodGet, http.MethodDelete}, Path, gin.WrapH(h))
}

// ServeHTTP authenticates the request, then serves MCP for its grant.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	secret, ok := bearerSecret(r.Header.Values("Authorization"))
	if !ok {
		writeError(w, http.StatusUnauthorized, "Bearer", "A bearer credential is required.", "MCP_UNAUTHORIZED")
		return
	}
	g, err := h.grants.Resolve(r.Context(), secret)
	switch {
	case errors.Is(err, ErrInvalidCredential):
		writeError(w, http.StatusUnauthorized, `Bearer error="invalid_token"`, "The credential is not valid.", "MCP_UNAUTHORIZED")
		return
	case err != nil:
		h.logf("mcp: resolve credential: %v", err)
		writeError(w, http.StatusServiceUnavailable, "", "Credentials cannot be checked right now.", "MCP_UNAVAILABLE")
		return
	}
	h.next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), grantKey{}, g)))
}

type grantKey struct{}

// NewHandler builds the endpoint. It fails when a report type does not
// marshal to a JSON object.
func NewHandler[O, B, H, D any](grants Grants, reports Reports[O, B, H, D], opts Options) (*Handler, error) {
	if grants == nil || reports == nil {
		return nil, errors.New("mcpserver: grants and reports are required")
	}
	logf := opts.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	version := opts.Version
	if version == "" {
		version = "dev"
	}

	tools, err := buildTools[O, B, H, D]()
	if err != nil {
		return nil, err
	}
	cache := mcp.NewSchemaCache()
	// build makes a server whose tools are bound to one grant. The handler
	// is stateless, so every HTTP request gets its own server and nothing
	// carries over from one credential to the next.
	build := func(g Grant) *mcp.Server {
		text := instructions
		switch g.Kind {
		case model.MCPUnified:
			text = "Read reports and financial records for the key owner. Household reports require active membership. Amounts are exact decimal strings. Preview corrections first. Direct access includes all available writes without a gateway prompt. Get owner approval before writing. If a response is lost, check the correction receipt or current records before retrying."
		case model.MCPDebug:
			text = "Read-only troubleshooting for the Offbook user who issued this credential. Use the named tools and their filters to read records visible to that user."
		}
		s := mcp.NewServer(
			&mcp.Implementation{Name: serverName, Version: version},
			&mcp.ServerOptions{Instructions: text, SchemaCache: cache},
		)
		read := reader{grants: grants, grant: g, logf: logf}
		if g.Kind == model.MCPDebug || g.Kind == model.MCPUnified {
			if opts.DebugTools != nil {
				opts.DebugTools(&DebugTools{server: s, reader: read})
			}
		}
		switch g.Kind {
		case model.MCPReport:
			registerReports(s, tools, reports, read, "")
		case model.MCPUnified:
			family := read
			family.requireHousehold = true
			registerReports(s, tools, reports, family, "read_household_")
			read.grant.Ledger.HouseholdID = 0
			registerReports(s, tools, reports, read, "read_personal_")
			s.AddReceivingMiddleware(unifiedTools)
		}
		return s
	}
	// AddTool panics on a schema it cannot use; build once here so that
	// fails at startup, not on the first request.
	if err := tryBuild(build); err != nil {
		return nil, err
	}
	h := &Handler{grants: grants, logf: logf}
	h.next = mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		g, ok := r.Context().Value(grantKey{}).(Grant)
		if !ok {
			return nil
		}
		return build(g)
	}, &mcp.StreamableHTTPOptions{
		Stateless:           true,
		JSONResponse:        true,
		MaxRequestBodyBytes: maxRequestBytes,
	})
	return h, nil
}

func registerReports[O, B, H, D any](s *mcp.Server, tools toolSet, reports Reports[O, B, H, D], read reader, prefix string) {
	named := func(tool *mcp.Tool) *mcp.Tool {
		copy := *tool
		copy.Name = prefix + tool.Name
		return &copy
	}
	mcp.AddTool(s, named(tools.overview), func(ctx context.Context, _ *mcp.CallToolRequest, _ noInput) (*mcp.CallToolResult, O, error) {
		return readReport(ctx, read, "overview", func(ctx context.Context) (O, error) { return reports.Overview(ctx, read.grant.Ledger) })
	})
	// The SDK validates in.Month against monthPattern before this runs.
	mcp.AddTool(s, named(tools.budgets), func(ctx context.Context, _ *mcp.CallToolRequest, in budgetsInput) (*mcp.CallToolResult, B, error) {
		return readReport(ctx, read, "budgets", func(ctx context.Context) (B, error) { return reports.Budgets(ctx, read.grant.Ledger, in.Month) })
	})
	mcp.AddTool(s, named(tools.holdings), func(ctx context.Context, _ *mcp.CallToolRequest, _ noInput) (*mcp.CallToolResult, H, error) {
		return readReport(ctx, read, "holdings", func(ctx context.Context) (H, error) { return reports.Holdings(ctx, read.grant.Ledger) })
	})
	mcp.AddTool(s, named(tools.dataHealth), func(ctx context.Context, _ *mcp.CallToolRequest, _ noInput) (*mcp.CallToolResult, D, error) {
		return readReport(ctx, read, "data_health", func(ctx context.Context) (D, error) { return reports.DataHealth(ctx, read.grant.Ledger) })
	})
}

func tryBuild(build func(Grant) *mcp.Server) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("mcpserver: %v", r)
		}
	}()
	build(Grant{})
	build(Grant{Kind: model.MCPDebug})
	build(Grant{Kind: model.MCPUnified})
	return nil
}

// reader runs one read for one grant.
type reader struct {
	requireHousehold bool
	grants           Grants
	grant            Grant
	logf             func(format string, args ...any)
}

func readReport[T any](ctx context.Context, r reader, tool string, read func(context.Context) (T, error)) (*mcp.CallToolResult, T, error) {
	var zero T
	if r.requireHousehold && !r.grant.Ledger.IsHousehold() {
		return toolError("No active household membership is available."), zero, nil
	}
	if err := r.grants.Authorize(ctx, r.grant); err != nil {
		if errors.Is(err, ErrNotAllowed) {
			return toolError("This credential may no longer read its ledger."), zero, nil
		}
		r.logf("mcp: authorize credential %d for %s: %v", r.grant.CredentialID, tool, err)
		return toolError("Access cannot be checked right now."), zero, nil
	}
	out, err := read(ctx)
	if err == nil && isNilPointer(out) {
		err = errors.New("reader returned no report")
	}
	if err != nil {
		r.logf("mcp: read %s for credential %d: %v", tool, r.grant.CredentialID, err)
		return toolError(fmt.Sprintf("The %s report cannot be read right now.", tool)), zero, nil
	}
	return nil, out, nil
}

// isNilPointer catches a nil report, which the SDK would otherwise send as a
// zero-valued one: zeros that look like real balances.
func isNilPointer(v any) bool {
	rv := reflect.ValueOf(v)
	return rv.Kind() == reflect.Pointer && rv.IsNil()
}

func toolError(text string) *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: text}}}
}

type noInput struct{}

type budgetsInput struct {
	Month string `json:"month,omitempty" jsonschema:"Calendar month as YYYY-MM. Omit for the current month."`
}

// monthPattern accepts YYYY-MM with a month from 01 to 12.
const monthPattern = `^[0-9]{4}-(0[1-9]|1[0-2])$`

type toolSet struct {
	overview, budgets, holdings, dataHealth *mcp.Tool
}

func buildTools[O, B, H, D any]() (toolSet, error) {
	empty, err := objectSchema[noInput]()
	if err != nil {
		return toolSet{}, err
	}
	budgetsIn, err := objectSchema[budgetsInput]()
	if err != nil {
		return toolSet{}, err
	}
	budgetsIn.Properties["month"].Pattern = monthPattern

	var ts toolSet
	if ts.overview, err = readOnlyTool[O]("overview", "Overview",
		"Net worth, this month's income and spending, and account counts for this credential's ledger.", empty); err != nil {
		return toolSet{}, err
	}
	if ts.budgets, err = readOnlyTool[B]("budgets", "Budgets",
		"Aggregate budget limits, remaining funds and spending for one calendar month. Limits and remaining funds cover active monthly budgets only; weekly and annual limits are excluded. Total spending includes spending outside those budgets.", budgetsIn); err != nil {
		return toolSet{}, err
	}
	if ts.holdings, err = readOnlyTool[H]("holdings", "Holdings",
		"Personal positions with quantities and values, or shared household value by asset class. Incomplete valuations are flagged.", empty); err != nil {
		return toolSet{}, err
	}
	if ts.dataHealth, err = readOnlyTool[D]("data_health", "Data health",
		"Personal account sync, balance observations and reconciliation flags, or a household summary of shared balance check dates and incomplete valuations. A shared account can lack a check date even after a successful sync, including accounts with only Plaid cash observations.", empty); err != nil {
		return toolSet{}, err
	}
	return ts, nil
}

func readOnlyTool[Out any](name, title, description string, input *jsonschema.Schema) (*mcp.Tool, error) {
	output, err := objectSchema[Out]()
	if err != nil {
		return nil, fmt.Errorf("mcpserver: %s output: %w", name, err)
	}
	no := false
	return &mcp.Tool{
		Name:         name,
		Title:        title,
		Description:  description,
		InputSchema:  input,
		OutputSchema: output,
		Annotations: &mcp.ToolAnnotations{
			Title:           title,
			ReadOnlyHint:    true,
			DestructiveHint: &no,
			IdempotentHint:  true,
			OpenWorldHint:   &no,
		},
	}, nil
}

// objectSchema infers the schema of T, or of *T's element, and requires an
// object: structuredContent must be a JSON object.
func objectSchema[T any]() (*jsonschema.Schema, error) {
	rt := reflect.TypeFor[T]()
	if rt.Kind() == reflect.Pointer {
		rt = rt.Elem()
	}
	s, err := jsonschema.ForType(rt, &jsonschema.ForOptions{})
	if err != nil {
		return nil, err
	}
	if s.Type != "object" {
		return nil, fmt.Errorf("%v must marshal to a JSON object", rt)
	}
	return s, nil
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
