package mcpservertest

import (
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Action builds a wire request independently of the server's registry.
func Action(name string, input any) *mcp.CallToolParams {
	group := "records"
	switch {
	case strings.HasPrefix(name, "offbook_"):
		return &mcp.CallToolParams{Name: name, Arguments: input}
	case strings.HasPrefix(name, "read_plaid_"), name == "read_imports", name == "read_sync":
		group = "sources"
	case strings.HasPrefix(name, "read_household"), strings.HasPrefix(name, "read_personal_"), name == "read_balance_at", name == "read_dashboard", name == "read_prices", name == "read_positions":
		group = "reports"
	case strings.Contains(name, "correction"), strings.HasSuffix(name, "_transfer"), strings.HasSuffix(name, "_opening"), name == "recover_bank_entries", name == "withdraw_adjustments", name == "report_balance", name == "confirm_difference", name == "read_history", name == "read_reconciliation", name == "read_record_undo", name == "undo_records", name == "refill_plaid_originals":
		group = "ledger"
	}
	args := map[string]any{"action": name}
	if input != nil {
		args["input"] = input
	}
	return &mcp.CallToolParams{Name: group, Arguments: args}
}
