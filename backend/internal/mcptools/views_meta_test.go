package mcptools

import (
	"testing"

	"github.com/gregwym/offbook/backend/internal/mcpscope"
)

type viewMeta struct {
	category  string
	shared    bool
	household bool
	either    bool
}

// TestEveryViewDeclaresCategory pins the table in the requirement: every view
// says which data category it belongs to and which books it can read from.
func TestEveryViewDeclaresCategory(t *testing.T) {
	want := map[string]viewMeta{
		"categories": {category: mcpscope.Always}, "assets": {category: mcpscope.Always}, "settings": {category: mcpscope.Always},

		"reports.summary":    {category: mcpscope.Totals, shared: true, household: true},
		"reports.net_worth":  {category: mcpscope.Totals, shared: true, household: true},
		"reports.cash_flow":  {category: mcpscope.Totals, shared: true, household: true},
		"reports.allocation": {category: mcpscope.Totals, shared: true, household: true},

		"accounts": {category: mcpscope.Accounts}, "account": {category: mcpscope.Accounts},
		"balance_at": {category: mcpscope.Accounts}, "loan": {category: mcpscope.Accounts},
		"account_shares":   {category: mcpscope.Accounts},
		"reports.accounts": {category: mcpscope.Accounts, shared: true, household: true},
		"household":        {category: mcpscope.Accounts, household: true, either: true},

		"reports.spending":       {category: mcpscope.Spending, shared: true, household: true},
		"reports.category_trend": {category: mcpscope.Spending, shared: true, household: true},
		"reports.merchants":      {category: mcpscope.Spending, shared: true, household: true},
		"reports.recurring":      {category: mcpscope.Spending, shared: true, household: true},

		"transactions": {category: mcpscope.Transactions}, "transaction": {category: mcpscope.Transactions},
		"tags": {category: mcpscope.Transactions}, "category_usage": {category: mcpscope.Transactions},
		"rules": {category: mcpscope.Transactions}, "suggestions": {category: mcpscope.Transactions},
		"improvements": {category: mcpscope.Transactions},

		"positions": {category: mcpscope.Investments}, "prices": {category: mcpscope.Investments},
		"reports.portfolio":          {category: mcpscope.Investments, shared: true, household: true},
		"reports.portfolio_activity": {category: mcpscope.Investments, shared: true, household: true},
		"reports.trades":             {category: mcpscope.Investments, shared: true, household: true},

		"budgets":                     {category: mcpscope.Budgets, shared: true, household: true},
		"budgets.limits":              {category: mcpscope.Budgets, shared: true, household: true},
		"budgets.spend":               {category: mcpscope.Budgets, shared: true, household: true},
		"budgets.month":               {category: mcpscope.Budgets, shared: true, household: true},
		"savings_goals":               {category: mcpscope.Budgets, shared: true, household: true},
		"savings_goals.contributions": {category: mcpscope.Budgets, shared: true, household: true},

		"reconciliation": {category: mcpscope.SourceRecords},
		"bank.current":   {category: mcpscope.SourceRecords}, "bank.originals": {category: mcpscope.SourceRecords},
		"bank.original":    {category: mcpscope.SourceRecords},
		"sync.connections": {category: mcpscope.SourceRecords}, "sync.errors": {category: mcpscope.SourceRecords},
		"sync.account_links": {category: mcpscope.SourceRecords},
		"imports":            {category: mcpscope.SourceRecords}, "imports.jobs": {category: mcpscope.SourceRecords},
		"imports.rows": {category: mcpscope.SourceRecords},
		"records":      {category: mcpscope.SourceRecords}, "record": {category: mcpscope.SourceRecords},
		"receipts": {category: mcpscope.SourceRecords}, "receipt": {category: mcpscope.SourceRecords},
		"deleted.accounts": {category: mcpscope.SourceRecords}, "deleted.transactions": {category: mcpscope.SourceRecords},
		"advisor.threads":  {category: mcpscope.SourceRecords, shared: true},
		"advisor.messages": {category: mcpscope.SourceRecords},
	}
	seen := map[string]bool{}
	for _, v := range (Sources{}).views() {
		if v.category == "" {
			t.Errorf("view %s does not declare a category", v.Name)
			continue
		}
		if v.category != mcpscope.Always {
			valid := false
			for _, c := range []string{mcpscope.Totals, mcpscope.Accounts, mcpscope.Spending, mcpscope.Transactions, mcpscope.Investments, mcpscope.Budgets, mcpscope.SourceRecords} {
				if v.category == c {
					valid = true
				}
			}
			if !valid {
				t.Errorf("view %s declares unknown category %q", v.Name, v.category)
			}
		}
		if v.shared && !v.either && !v.household && v.category != mcpscope.SourceRecords {
			t.Errorf("view %s accepts shared but has no household book rule", v.Name)
		}
		if v.either && v.shared {
			t.Errorf("view %s cannot be both shared-input and either-book", v.Name)
		}
		w, ok := want[v.Name]
		if !ok {
			t.Errorf("view %s is not in the category table", v.Name)
			continue
		}
		if seen[v.Name] {
			t.Errorf("view %s is listed twice", v.Name)
		}
		seen[v.Name] = true
		if v.category != w.category || v.shared != w.shared || v.household != w.household || v.either != w.either {
			t.Errorf("view %s metadata %+v, want %+v", v.Name, viewMeta{v.category, v.shared, v.household, v.either}, w)
		}
	}
	for name := range want {
		if !seen[name] {
			t.Errorf("view %s is missing", name)
		}
	}
}
