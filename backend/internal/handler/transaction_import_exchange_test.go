package handler

import (
	"net/http"
	"strings"
	"testing"
)

// The lines of an exchange's history that say the same are one question, and the
// answer holds for all of them. The money of a line that only moves units is what
// they were worth.
func TestImportCSVSemantics_ExchangeHistoryAsksOncePerWording(t *testing.T) {
	env := newCSVMappingEnv(t, "investment")
	cleanupAccountAssets(t, env, "XYZ")
	ensureEquityAsset(t, env, "XYZ")
	file := []byte("ID,Date,Activity,Asset,Quantity,Currency,Price,Subtotal,Amount,Fees,Description\n" +
		"a1,2026-11-09 08:00:00 UTC,Sell,XYZ,-1,USD,$20.00,$20.00,$19.80,$0.20,Sold 1 XYZ for 19.80 USD\n" +
		"a2,2026-11-08 08:00:00 UTC,Staking Income,XYZ,0.5,USD,$20.00,$10.00,$10.00,$0.00,\n" +
		"a3,2026-11-07 08:00:00 UTC,Staking Income,XYZ,0.25,USD,$20.00,$5.00,$5.00,$0.00,\n" +
		"a4,2026-11-06 08:00:00 UTC,Convert,XYZ,2,USD,$20.00,$40.00,$40.40,$0.40,Converted 41 QRS to 2 XYZ\n" +
		"a5,2026-11-05 08:00:00 UTC,Convert,XYZ,3,USD,$20.00,$60.00,$60.60,$0.60,Converted 61 QRS to 3 XYZ\n" +
		"a6,2026-11-04 08:00:00 UTC,Move,XYZ,-3,USD,$20.00,-$60.00,-$60.00,$0.00,\n" +
		"a7,2026-11-04 08:00:00 UTC,Move,XYZ,3,USD,$20.00,$60.00,$60.00,$0.00,\n" +
		"a8,2026-11-03 08:00:00 UTC,Deposit,USD,100,USD,$1.00,$100.00,$100.00,$0.00,Deposit from Example Bank\n")
	provider := &mappingProvider{}
	provider.replySequence(mappingJSON(t, map[string]any{"activities": []any{
		map[string]any{"line": 3, "activity": "reward"}, map[string]any{"line": 5, "activity": "buy"},
		map[string]any{"line": 7, "activity": "transfer"}, map[string]any{"line": 8, "activity": "transfer"},
	}}))
	srv := provider.server(t)
	defer srv.Close()
	_, version := env.bindExtraction(t, srv.URL, "mock-mapping")
	rec := env.postCSVImport(t, "exchange.csv", file, map[string]string{"commit": "false", "ai_mapping": "true", "ai_activity": "true", "consent": "true", "config_version": version})
	if rec.Code != http.StatusOK {
		t.Fatalf("preview status = %d body = %s", rec.Code, rec.Body.String())
	}
	preview := decodeSemanticsResult(t, rec.Body.Bytes())
	if provider.calls() != 1 || preview.ErrorCount != 0 || preview.NewCount != 8 {
		t.Fatalf("calls = %d, preview = %+v, want one request and every line ready", provider.calls(), preview)
	}
	_, user := providerRequestParts(t, provider.allBodies()[0])
	if open := user[strings.Index(user, `"open_lines"`):]; strings.Count(open, `"line":`) != 4 {
		t.Errorf("open lines = %s, want one for each wording", open)
	}
	for line, want := range map[int]string{3: "reward 0.5", 4: "reward 0.25", 5: "buy 2 -40.4", 6: "buy 3 -60.6", 7: "transfer -3", 8: "transfer 3", 9: "deposit 100"} {
		row := semanticsRowAt(t, preview.Rows, line)
		got := row.Activity + " " + row.Amount
		if row.Cash != nil {
			got += " " + *row.Cash
		}
		if got != want {
			t.Errorf("line %d = %s, want %s", line, got, want)
		}
	}
}
