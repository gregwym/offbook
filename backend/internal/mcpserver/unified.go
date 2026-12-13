package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Only explicitly classified actions are reachable. Keep the SDK's typed
// decoders, per-call authorization and result validation on the inner call.
var groups = map[string]string{
	"records": "read_accounts read_transactions read_transaction_tags read_categories read_categorization read_budgets read_savings_goals read_preferences read_advisor create_account update_account delete_account create_transaction edit_transaction revise_transaction delete_transaction review_transactions split_transaction bulk_edit_transactions undo_bulk_edit read_records read_record_preview apply_records",
	"sources": "read_sync read_plaid_source read_plaid_originals read_plaid_preview read_imports",
	"reports": "read_balance_at read_positions read_prices read_dashboard read_personal_overview read_personal_holdings read_personal_budgets read_personal_data_health read_household read_household_overview read_household_holdings read_household_budgets read_household_data_health",
	"ledger":  "read_reconciliation read_history read_correction_preview read_correction_receipt report_balance confirm_difference recover_bank_entries apply_correction revise_opening withdraw_opening withdraw_adjustments undo_correction confirm_transfer dismiss_transfer unlink_transfer read_record_undo undo_records refill_plaid_originals",
}

func unifiedTools(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		switch r := req.(type) {
		case *mcp.ListToolsRequest:
			list := &mcp.ListToolsResult{}
			for _, name := range []string{"records", "reports", "sources", "ledger"} {
				readOnly := name == "reports" || name == "sources"
				destructive := !readOnly
				description := "Set describe=true to see the action's input schema and approval requirements without executing it. Otherwise supply input as an object."
				if !readOnly {
					description += " Get explicit owner approval before every write. Check receipts or reread state before retrying."
				}
				list.Tools = append(list.Tools, &mcp.Tool{Name: name, Description: description, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: readOnly, DestructiveHint: &destructive},
					InputSchema: map[string]any{"type": "object", "required": []string{"action"}, "additionalProperties": false, "properties": map[string]any{
						"action": map[string]any{"type": "string", "enum": strings.Fields(groups[name])}, "input": map[string]string{"type": "object"}, "describe": map[string]string{"type": "boolean"},
					}}})
			}
			return list, nil
		case *mcp.CallToolRequest:
			if r.Params == nil || groups[r.Params.Name] == "" {
				return nil, fmt.Errorf("unknown tool")
			}
			var call struct {
				Action   string          `json:"action"`
				Input    json.RawMessage `json:"input"`
				Describe bool            `json:"describe"`
			}
			decoder := json.NewDecoder(bytes.NewReader(r.Params.Arguments))
			decoder.DisallowUnknownFields()
			if err := decoder.Decode(&call); err != nil || !slices.Contains(strings.Fields(groups[r.Params.Name]), call.Action) {
				return nil, fmt.Errorf("invalid action or arguments")
			}
			if call.Describe {
				catalog, err := next(ctx, "tools/list", &mcp.ListToolsRequest{Session: r.Session, Extra: r.Extra, Params: &mcp.ListToolsParams{}})
				if err != nil {
					return nil, err
				}
				for _, tool := range catalog.(*mcp.ListToolsResult).Tools {
					if tool.Name == call.Action {
						detail := map[string]any{"action": tool.Name, "description": tool.Description, "inputSchema": tool.InputSchema, "annotations": tool.Annotations}
						raw, err := json.Marshal(detail)
						if err != nil {
							return nil, err
						}
						return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(raw)}}, StructuredContent: detail}, nil
					}
				}
				return nil, fmt.Errorf("unavailable action")
			}
			if len(call.Input) == 0 {
				call.Input = json.RawMessage("{}")
			}
			if call.Input[0] != '{' {
				return nil, fmt.Errorf("input must be an object")
			}
			inner, params := *r, *r.Params
			params.Name, params.Arguments = call.Action, call.Input
			inner.Params = &params
			return next(ctx, method, &inner)
		}
		return next(ctx, method, req)
	}
}
