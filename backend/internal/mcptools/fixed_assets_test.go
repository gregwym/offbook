package mcptools_test

import (
	"strconv"
	"strings"
	"testing"

	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/model"
)

// MCP reads the fixed asset type and loan link, can create and link them,
// and refuses bad links with the same input errors as the web app.
func TestFixedAsset_MCPReadsAndChangesLink(t *testing.T) {
	w := newWorld(t, config.Config{})
	u := w.user("fixed-asset-mcp")
	other := w.user("fixed-asset-other")
	otherAsset := add(w, model.Account{UserID: other, Name: "Theirs", InstitutionSlug: "manual", AccountType: "fixed_asset", PrimaryQuoteAssetID: w.usd, IsActive: true})
	checking := w.account(u, "Checking", "checking")
	theirsLoan := w.account(other, "Theirs loan", "loan")

	c := w.connect(u)
	create := func(fields obj) int64 {
		c.Helper()
		out := c.call("change", obj{"edits": []obj{{"table": "accounts", "action": "create", "fields": fields}}})
		return int64(out["ids"].([]any)[0].(float64))
	}
	home := create(obj{"name": "Home", "account_type": "fixed_asset", "opening_balance": "500000"})
	loan := create(obj{"name": "Mortgage", "institution_slug": "manual", "account_type": "loan", "opening_balance": "-300000"})

	// Type and link are readable.
	accounts := c.read("accounts", nil)
	contains(t, accounts, `"account_type":"fixed_asset"`, `"name":"Home"`)
	lacks(t, accounts, `"fixed_asset_account_id":`)

	// Link the loan; account reads show the link and the asset summary.
	c.call("change", obj{"edits": []obj{{"table": "accounts", "action": "update", "id": loan, "fields": obj{"fixed_asset_account_id": home}}}})
	accounts = c.read("accounts", nil)
	contains(t, accounts, `"fixed_asset_account_id":`+jsonInt(home))
	detail := c.read("account", obj{"account_id": home})
	contains(t, detail, `"fixed_asset"`, `"equity":"200000"`, `"owed":"300000"`, `"owed_percent":"60"`)
	loanDetail := c.read("account", obj{"account_id": loan})
	contains(t, loanDetail, `"fixed_asset_account_id":`+jsonInt(home))
	loanView := c.read("loan", obj{"account_id": loan})
	contains(t, loanView, `"fixed_asset":{"id":`+jsonInt(home), `"name":"Home"`, `"hidden":false`)

	// Relink to a second asset and back to no asset.
	car := create(obj{"name": "Car", "institution_slug": "manual", "account_type": "fixed_asset", "opening_balance": "20000"})
	c.call("change", obj{"edits": []obj{{"table": "accounts", "action": "update", "id": loan, "fields": obj{"fixed_asset_account_id": car}}}})
	contains(t, c.read("accounts", nil), `"fixed_asset_account_id":`+jsonInt(car))
	c.call("change", obj{"edits": []obj{{"table": "accounts", "action": "update", "id": loan, "fields": obj{"fixed_asset_account_id": nil, "unsecured": true}}}})
	accounts = c.read("accounts", nil)
	lacks(t, accounts, `"fixed_asset_account_id":`)

	// Bad links are input errors, not failures.
	for _, tc := range []struct {
		name string
		edit obj
		want string
	}{
		{"another owner's asset", obj{"table": "accounts", "action": "update", "id": loan, "fields": obj{"fixed_asset_account_id": otherAsset.ID}}, "one of your fixed asset accounts"},
		{"not a fixed asset", obj{"table": "accounts", "action": "update", "id": loan, "fields": obj{"fixed_asset_account_id": checking.ID}}, "one of your fixed asset accounts"},
		{"not a loan", obj{"table": "accounts", "action": "update", "id": checking.ID, "fields": obj{"fixed_asset_account_id": home}}, "only a loan can point"},
		{"another owner's loan", obj{"table": "accounts", "action": "update", "id": theirsLoan.ID, "fields": obj{"fixed_asset_account_id": home}}, "not found"},
		{"no asset with link", obj{"table": "accounts", "action": "update", "id": loan, "fields": obj{"fixed_asset_account_id": home, "unsecured": true}}, "cannot point to a fixed asset"},
	} {
		text, failed := c.try("change", obj{"edits": []obj{tc.edit}})
		if !failed || !strings.Contains(text, tc.want) || strings.Contains(text, "could not complete") {
			t.Errorf("%s: got %q (failed=%v), want input error with %q", tc.name, text, failed, tc.want)
		}
	}
}

func jsonInt(v int64) string { return strconv.FormatInt(v, 10) }
