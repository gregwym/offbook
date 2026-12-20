package household_test

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/router"
	"github.com/gregwym/offbook/backend/internal/service/auth"
)

func openReadOnlyDebug(t *testing.T, db *gorm.DB, userID int64) *mcp.ClientSession {
	t.Helper()
	return openReadOnlyKey(t, db, userID, model.MCPDebug)
}

func openReadOnlyKey(t *testing.T, db *gorm.DB, userID int64, kind model.MCPKeyKind) *mcp.ClientSession {
	t.Helper()
	ctx := t.Context()
	token, err := auth.NewMCPKeyService(repository.NewMCPKeyRepository(db), testSecret).IssueUserKey(ctx, kind, userID)
	if err != nil {
		t.Fatal(err)
	}
	readOnly := db.Begin(&sql.TxOptions{ReadOnly: true})
	if readOnly.Error != nil {
		t.Fatal(readOnly.Error)
	}
	t.Cleanup(func() { readOnly.Rollback() })
	server := httptest.NewServer(router.New(config.Config{SessionSecret: testSecret, FrontendURL: "http://localhost"}, readOnly))
	t.Cleanup(server.Close)
	client := mcp.NewClient(&mcp.Implementation{Name: "offbook-business-check", Version: "1"}, nil)
	cs, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: server.URL + "/api/v1/mcp",
		HTTPClient: &http.Client{Transport: mcpBearer(token)}, MaxRetries: -1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func TestMCPDebugPlanning_PersonalBudgetsGoalsAndRules(t *testing.T) {
	_, db := newAggregator(t)
	user := seedUser(t, db, "debug-overlay")
	other := seedUser(t, db, "debug-overlay-other")
	ownAccount := seedAccount(t, db, user, "personal")
	day := seedWhen()
	create := func(row any) {
		t.Helper()
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := db.Unscoped().Delete(row).Error; err != nil {
				t.Error(err)
			}
		})
	}
	ownCat := &model.Category{UserID: &user, Name: "budget-plan-only", Slug: fmt.Sprintf("mcp-plan-%d", user)}
	foreignCat := &model.Category{UserID: &other, Name: "other-category-secret", Slug: fmt.Sprintf("mcp-plan-%d", other)}
	create(ownCat)
	create(foreignCat)
	budget := &model.Budget{UserID: &user, CategoryID: ownCat.ID, Period: "monthly", IsActive: true, Amount: decimal.NewFromInt(40)}
	foreignBudget := &model.Budget{UserID: &other, CategoryID: foreignCat.ID, Period: "monthly", IsActive: true, Amount: decimal.NewFromInt(80)}
	create(budget)
	create(foreignBudget)
	create(&model.BudgetAmount{BudgetID: budget.ID, EffectiveFrom: day, Amount: decimal.NewFromInt(40)})
	goal := &model.SavingsGoal{UserID: &user, Name: "Goal sample", TargetAmount: decimal.NewFromInt(100), CurrentAmount: decimal.NewFromInt(30)}
	foreignGoal := &model.SavingsGoal{UserID: &other, Name: "other-goal-secret", TargetAmount: decimal.NewFromInt(200)}
	create(goal)
	create(foreignGoal)
	create(&model.SavingsGoalContribution{GoalID: goal.ID, UserID: &user, Amount: decimal.NewFromInt(30), BalanceAfter: decimal.NewFromInt(30)})
	rule := &model.CategorizationRule{UserID: user, Pattern: "test rule", MatchType: "contains", CategoryID: &ownCat.ID}
	foreignRule := &model.CategorizationRule{UserID: other, Pattern: "other-rule-secret", MatchType: "exact"}
	create(rule)
	create(foreignRule)
	seedTxn(t, db, user, ownAccount.ID, "-6", &ownCat.ID, day)
	olderAccount := seedAccount(t, db, user, "older-account")
	seedTxn(t, db, user, olderAccount.ID, "1", nil, day.AddDate(-5, 0, 0))
	historyDay := day.AddDate(0, -1, 0)
	seedTxn(t, db, user, ownAccount.ID, "15", nil, historyDay)
	foreignAccount := seedAccount(t, db, other, "foreign-balance")
	cs := openReadOnlyDebug(t, db, user)
	for _, tc := range []struct {
		tool      string
		args      map[string]any
		expected  string
		wantError bool
	}{
		{"offbook_balance_at", map[string]any{"account_id": ownAccount.ID, "on": historyDay.Format(time.DateOnly)}, `"balance":"15"`, false},
		{"offbook_balance_at", map[string]any{"account_id": ownAccount.ID, "on": historyDay.AddDate(0, 0, -1).Format(time.DateOnly)}, `"balance":null`, false},
		{"offbook_balance_at", map[string]any{"account_id": foreignAccount.ID, "on": historyDay.Format(time.DateOnly)}, "", true},
		{"offbook_budgets", map[string]any{"view": "detail", "budget_id": budget.ID}, `"amount":"40"`, false},
		{"offbook_budgets", map[string]any{"view": "detail", "budget_id": foreignBudget.ID}, "", true},
		{"offbook_budgets", map[string]any{"view": "limit_history", "budget_id": budget.ID}, `"effective_from":`, false},
		{"offbook_budgets", map[string]any{"view": "summary", "on": day.Format(time.DateOnly)}, `"spent_in_budgets":"6"`, false},
		{"offbook_savings_goals", map[string]any{"goal_id": goal.ID}, `"progress_pct":0.3`, false},
		{"offbook_savings_goals", map[string]any{"goal_id": goal.ID, "contributions": true}, `"balance_after":"30"`, false},
		{"offbook_savings_goals", map[string]any{"goal_id": foreignGoal.ID}, "", true},
		{"offbook_categories", map[string]any{"category_id": ownCat.ID}, `"transactions":1`, false},
		{"offbook_categories", map[string]any{"category_id": foreignCat.ID}, `"transactions":0`, false},
		{"offbook_categorization", map[string]any{"view": "detail", "rule_id": rule.ID}, "test rule", false},
		{"offbook_categorization", map[string]any{"view": "detail", "rule_id": foreignRule.ID}, "", true},
		{"offbook_dashboard", map[string]any{"view": "spend_by_category", "from": day.Format(time.DateOnly), "to": day.Format(time.DateOnly)}, "budget-plan-only", false},
		{"offbook_dashboard", map[string]any{"view": "summary"}, `"period":`, false},
	} {
		res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: tc.tool, Arguments: tc.args})
		if err != nil {
			t.Fatal(err)
		}
		if res.IsError != tc.wantError {
			t.Fatalf("%s %v returned error %t, want %t: %+v", tc.tool, tc.args, res.IsError, tc.wantError, res.Content)
		}
		raw, err := json.Marshal(res.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		if tc.expected != "" && !strings.Contains(string(raw), tc.expected) {
			t.Fatalf("%s %v missing %s: %s", tc.tool, tc.args, tc.expected, raw)
		}
		for _, forbidden := range []string{"other-category-secret", "other-rule-secret", "other-goal-secret"} {
			if strings.Contains(string(raw), forbidden) {
				t.Fatalf("returned private business object %q", forbidden)
			}
		}
	}
	for _, view := range []string{"net_worth", "cash_flow", "category_trend"} {
		result, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "offbook_dashboard", Arguments: map[string]any{
			"view": view, "months": 48, "to": day.Format(time.DateOnly),
		}})
		if err != nil || result.IsError {
			t.Fatalf("%s trend failed: %v (%+v)", view, err, result)
		}
		raw, err := json.Marshal(result.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		var trend struct {
			Data []struct {
				Months []json.RawMessage `json:"months"`
			} `json:"data"`
		}
		if err := json.Unmarshal(raw, &trend); err != nil {
			t.Fatal(err)
		}
		count := len(trend.Data)
		if view == "category_trend" {
			if count == 0 {
				t.Fatal("category trend did not contain the sample category")
			}
			count = len(trend.Data[0].Months)
		}
		if count != 36 {
			t.Errorf("%s returned %d months; want the web limit of 36", view, count)
		}
	}

}
