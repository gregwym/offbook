package household_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
)

func TestMCPDebugBusiness_HouseholdVisibilityAndReadOnlyViews(t *testing.T) {
	ctx := t.Context()
	_, db := newAggregator(t)
	user := seedUser(t, db, "debug-business")
	other := seedUser(t, db, "debug-business-other")
	hh := seedHouseholdRow(t, db, other, "Debug household", 7)
	addMember(t, db, hh.ID, other, model.RoleOwner, nil)
	membership := addMember(t, db, hh.ID, user, model.RoleViewOnly, nil)
	own := seedAccount(t, db, user, "mine")
	balances := seedAccount(t, db, other, "shares-balance")
	activity := seedAccount(t, db, other, "shares-activity")
	private := seedAccount(t, db, other, "mcp-test-private")
	setShare(t, db, balances.ID, hh.ID, model.VisibilityBalanceOnly)
	setShare(t, db, activity.ID, hh.ID, model.VisibilityBalanceAndTxns)
	for _, row := range []*model.Account{balances, activity, private} {
		upsertPosition(t, db, other, row.ID, row.PrimaryQuoteAssetID, "8")
	}
	today := time.Now().UTC().Truncate(24 * time.Hour)
	for i, account := range []*model.Account{balances, activity, private} {
		merchant := fmt.Sprintf("memo-merchant-%d", i)
		tx := &model.Transaction{UserID: other, AccountID: account.ID, AssetID: account.PrimaryQuoteAssetID, Source: "manual",
			TransactionDate: today, Amount: decimal.NewFromInt(int64(-20 - i)), MerchantName: &merchant}
		if err := db.Create(tx).Error; err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Unscoped().Delete(tx) })
	}

	title := "shared thread"
	shared := &model.AIThread{UserID: other, HouseholdID: &hh.ID, SharedWithHousehold: true, Title: &title}
	if err := db.Create(shared).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Unscoped().Delete(shared) })
	message := &model.AIMessage{ThreadID: shared.ID, Role: "assistant", Content: "visible answer",
		ContextSnapshot: json.RawMessage(`{"data":"withdrawn source sample"}`)}
	if err := db.Create(message).Error; err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { db.Unscoped().Delete(message) })
	cs := openReadOnlyDebug(t, db, user)

	read := func(t *testing.T, tool string, args map[string]any, wantError bool) string {
		t.Helper()
		out, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
		if err != nil {
			t.Fatal(err)
		}
		if out.IsError != wantError {
			t.Fatalf("tool %s error=%t: %+v", tool, out.IsError, out.Content)
		}
		raw, err := json.Marshal(out.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	for _, tc := range []struct {
		tool, view string
	}{
		{"offbook_preferences", "scope"}, {"offbook_preferences", "assets"}, {"offbook_preferences", "profile"}, {"offbook_preferences", "settings"},
		{"offbook_household", "dashboard"}, {"offbook_household", "members"}, {"offbook_household", "shared_budgets"},
		{"offbook_household", "shared_goals"}, {"offbook_household", "goal_progress"}, {"offbook_household", "advisor_context"},
	} {
		t.Run(tc.tool+" "+tc.view, func(t *testing.T) {
			args := map[string]any{}
			if tc.view != "" {
				args["view"] = tc.view
			}
			read(t, tc.tool, args, false)
		})
	}
	read(t, "offbook_household", map[string]any{"view": "net_worth", "months": 61}, true)
	overview := read(t, "offbook_household", map[string]any{"view": "dashboard", "period": "ytd"}, false)
	if !strings.Contains(overview, `"key":"ytd"`) {
		t.Fatalf("household dashboard did not use its requested period: %s", overview)
	}
	cashFlow := read(t, "offbook_household", map[string]any{"view": "cash_flow", "months": 48}, false)
	var trend struct {
		Data []json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal([]byte(cashFlow), &trend); err != nil || len(trend.Data) != 36 {
		t.Fatalf("household cash-flow points: %d, want 36 (decode: %v)", len(trend.Data), err)
	}
	asJSON := read(t, "offbook_household", map[string]any{"view": "accounts"}, false)
	if !strings.Contains(asJSON, balances.Name) || !strings.Contains(asJSON, activity.Name) || strings.Contains(asJSON, private.Name) {
		t.Fatalf("household account visibility: %s", asJSON)
	}
	merchants := read(t, "offbook_household", map[string]any{"view": "top_merchants"}, false)
	if !strings.Contains(merchants, "memo-merchant-1") || strings.Contains(merchants, "memo-merchant-0") || strings.Contains(merchants, "memo-merchant-2") {
		t.Fatalf("household activity visibility: %s", merchants)
	}
	yesterday := today.AddDate(0, 0, -1).Format(time.DateOnly)
	prior := read(t, "offbook_household", map[string]any{"view": "top_merchants", "from": yesterday, "to": yesterday}, false)
	if strings.Contains(prior, "memo-merchant-") {
		t.Fatalf("household activity escaped the requested day: %s", prior)
	}
	read(t, "offbook_accounts", map[string]any{"account_id": activity.ID}, true)
	read(t, "offbook_preferences", map[string]any{"view": "account_shares", "account_id": own.ID}, false)
	read(t, "offbook_preferences", map[string]any{"view": "account_shares", "account_id": activity.ID}, true)
	msg := read(t, "offbook_advisor", map[string]any{"shared": true, "thread_id": shared.ID}, false)
	if !strings.Contains(msg, "visible answer") || strings.Contains(msg, "withdrawn source sample") {
		t.Fatalf("shared thread response: %s", msg)
	}
	read(t, "offbook_advisor", map[string]any{"thread_id": shared.ID}, true)
	if err := db.Model(membership).Update("left_at", time.Now().UTC()).Error; err != nil {
		t.Fatal(err)
	}
	read(t, "offbook_household", map[string]any{"view": "accounts"}, true)
	read(t, "offbook_advisor", map[string]any{"shared": true, "thread_id": shared.ID}, true)
}
