package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/gregwym/offbook/backend/internal/logging"
	"github.com/gregwym/offbook/backend/internal/model"
)

type DebugTools struct {
	server *mcp.Server
	reader reader
}

func (t *DebugTools) IsUnified() bool {
	return t.reader.grant.Kind == model.MCPUnified
}

type DebugResult struct {
	SpendTotal *string   `json:"spend_total,omitempty"`
	Source     string    `json:"source"`
	ReadAt     time.Time `json:"read_at"`
	Data       any       `json:"data"`
	Total      *int64    `json:"total,omitempty"`

	StatementStatus     string  `json:"statement_status,omitempty"`
	AdjustmentsToReview []int64 `json:"adjustments_to_review,omitempty"`
}

// DebugError is a message safe to show to a client, such as a missing record
// or invalid filter. Other errors are kept out of the tool response.
type DebugError string

func (e DebugError) Error() string { return string(e) }

// AddDebugTool ties a named read to the authenticated user and rechecks the
// credential before the callback. The callback cannot pick an identity.
func AddDebugTool[I any](t *DebugTools, name, description string, read func(context.Context, int64, I) (DebugResult, error)) {
	if t.IsUnified() {
		name = "read_" + strings.TrimPrefix(name, "offbook_")
		if name == "read_plaid_archive" {
			name = "read_plaid_originals"
		}
	}
	tool := &mcp.Tool{
		Name: name, Description: description,
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}
	addLedgerTool(t, tool, read)
}

// AddCorrectionTool registers a write protected by an operation ID and receipt.
func AddCorrectionTool[I any](t *DebugTools, name, description string, destructive bool, write func(context.Context, int64, I) (DebugResult, error)) {
	addWriteTool(t, name, description, destructive, true, write)
}

// AddWriteTool registers an ordinary business write. Never promise safe retries.
func AddWriteTool[I any](t *DebugTools, name, description string, destructive bool, write func(context.Context, int64, I) (DebugResult, error)) {
	addWriteTool(t, name, description, destructive, false, write)
}

func addWriteTool[I any](t *DebugTools, name, description string, destructive, receipted bool, write func(context.Context, int64, I) (DebugResult, error)) {
	if !t.IsUnified() {
		return
	}
	addLedgerTool(t, &mcp.Tool{
		Name: name, Description: description,
		Annotations: &mcp.ToolAnnotations{DestructiveHint: &destructive, IdempotentHint: receipted},
	}, write)
}

func addLedgerTool[I any](t *DebugTools, tool *mcp.Tool, call func(context.Context, int64, I) (DebugResult, error)) {
	retry := "Check the current record before requesting another write."
	if tool.Annotations.IdempotentHint {
		retry = "Check the receipt by operation ID before retrying."
	}
	mcp.AddTool(t.server, tool, func(ctx context.Context, _ *mcp.CallToolRequest, in I) (*mcp.CallToolResult, any, error) {
		ctx = logging.WithPrivateLogs(ctx)
		g := t.reader.grant
		if err := t.reader.grants.Authorize(ctx, g); err != nil {
			return toolError("This credential can no longer be used for this tool."), nil, nil
		}
		out, err := call(ctx, g.Ledger.UserID, in)
		var safe DebugError
		switch {
		case errors.As(err, &safe):
			return toolError(safe.Error()), nil, nil
		case err != nil:
			t.reader.logf("mcp: tool %s failed (%T)", tool.Name, err)
			if !tool.Annotations.ReadOnlyHint {
				return toolError(retry), nil, nil
			}
			return toolError("Offbook could not complete this read."), nil, nil
		}
		if out.Source == "" {
			out.Source = "offbook"
		}
		if out.ReadAt.IsZero() {
			out.ReadAt = time.Now().UTC()
		}
		// Keep the same object in content and structuredContent for clients
		// that support either representation. Limit unexpectedly large reads.
		raw, err := json.Marshal(out)
		if err != nil || len(raw) > maxRequestBytes {
			if !tool.Annotations.ReadOnlyHint {
				return toolError(retry), nil, nil
			}
			return toolError("Offbook could not return this result. Try narrowing the query."), nil, nil
		}
		return nil, json.RawMessage(raw), nil
	})
}

// AddFilteredRead exposes the extra inputs only on the unified key.
func AddFilteredRead[Old, New any](t *DebugTools, name, description string, extend func(Old) New, read func(context.Context, int64, New) (DebugResult, error)) {
	if t.IsUnified() {
		AddDebugTool(t, name, description, read)
		return
	}
	AddDebugTool(t, name, description, func(ctx context.Context, userID int64, in Old) (DebugResult, error) {
		return read(ctx, userID, extend(in))
	})
}
