package handler

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
)

type symbolsResult struct {
	Version    string                     `json:"version"`
	NewCount   int                        `json:"new_count"`
	Duplicates int                        `json:"duplicate_count"`
	AssetTypes []service.AssetTypePreview `json:"asset_types"`
	Renames    []service.SymbolRename     `json:"renames"`
	Oversold   []service.Oversold         `json:"oversold"`
	Moved      []service.AssetMove        `json:"moved"`
}

func (r symbolsResult) ends(t *testing.T, symbol string) string {
	t.Helper()
	i := slices.IndexFunc(r.Moved, func(m service.AssetMove) bool { return m.Symbol == symbol })
	if i < 0 {
		return ""
	}
	return r.Moved[i].After.String()
}

func previewSymbols(t *testing.T, env *statementTestEnv, name, file string, fields map[string]string) symbolsResult {
	t.Helper()
	rec := env.postCSVImport(t, name, []byte(file), fields)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Data symbolsResult `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	return body.Data
}

func reviewForm(t *testing.T, commit string, review service.ImportReview) map[string]string {
	t.Helper()
	raw, err := json.Marshal(review)
	if err != nil {
		t.Fatal(err)
	}
	return map[string]string{"commit": commit, "review": string(raw)}
}

const renamedFile = "Date,Description,Activity,Symbol,Security,Quantity,Amount\n" +
	"2026-05-01,Bought,Buy,SYMOLD,Old Harbor Robotics Inc,35,-350.00\n" +
	"2026-05-02,Bought,Buy,SYMFND,Quiet Lake Index Fund,4,-40.00\n" +
	"2026-05-20,Sold,Sell,SYMNEW,New Harbor Robotics Inc,-35,385.00\n"

// AI names the type of each new symbol and says which two are one security. The
// sale would go below zero alone, so both are booked as the symbol of today.
func TestImportCSVSymbols_TypesAndNewTicker(t *testing.T) {
	env := newCSVMappingEnv(t, "investment")
	cleanupAccountAssets(t, env, "SYMOLD", "SYMNEW", "SYMFND")
	provider := &mappingProvider{}
	provider.reply(mappingJSON(t, map[string]any{
		"assets": []any{map[string]any{"symbol": "SYMOLD", "kind": "equity"}, map[string]any{"symbol": "symnew", "kind": "Equity"}, map[string]any{"symbol": "SYMFND", "kind": "fund"},
			map[string]any{"symbol": "ELSE", "kind": "equity"}},
		"same_security": []any{map[string]any{"old": "SYMOLD", "now": "SYMNEW"}},
	}))
	srv := provider.server(t)
	defer srv.Close()
	_, version := env.bindExtraction(t, srv.URL, "mock-mapping")
	ask := map[string]string{"commit": "false", "ai_mapping": "true", "ai_activity": "true", "consent": "true", "config_version": version}

	got := previewSymbols(t, env, "renamed.csv", renamedFile, ask)
	if provider.calls() != 1 {
		t.Fatalf("calls = %d, want one request for the types and the ticker", provider.calls())
	}
	if _, user := providerRequestParts(t, provider.allBodies()[0]); !strings.Contains(user, `{"symbol":"SYMOLD","name":"Old Harbor Robotics Inc"}`) || !strings.Contains(user, `"needed_lines":[]`) {
		t.Errorf("request = %s, want the name of each security", user)
	}
	if len(got.AssetTypes) != 2 || len(got.Oversold) != 0 || len(got.Renames) != 1 {
		t.Fatalf("preview = %+v", got)
	}
	for _, a := range got.AssetTypes {
		if want := map[string]string{"SYMNEW": "equity", "SYMFND": "fund"}[a.Symbol]; a.Kind != want || !a.FromAI || a.Name == "" {
			t.Errorf("type = %+v, want %s read by AI with its name", a, want)
		}
	}
	if r := got.Renames[0]; r.Symbol != "SYMOLD" || r.To != "SYMNEW" || !r.Merged || !r.FromAI {
		t.Errorf("rename = %+v", r)
	}
	if got.ends(t, "SYMFND") != "4" || got.ends(t, "SYMOLD") != "" || got.ends(t, "SYMNEW") != "" {
		t.Errorf("moved = %+v, want only the fund", got.Moved)
	}

	kinds := map[string]string{"SYMNEW": "equity", "SYMFND": "fund"}
	t.Run("the owner can keep them apart", func(t *testing.T) {
		apart := previewSymbols(t, env, "renamed.csv", renamedFile, reviewForm(t, "false", service.ImportReview{Symbols: map[string]string{"SYMOLD": "SYMOLD"}, AssetKinds: kinds}))
		if len(apart.Oversold) != 1 || apart.Oversold[0].Symbol != "SYMNEW" || apart.Oversold[0].After.String() != "-35" || apart.Oversold[0].Settled {
			t.Fatalf("oversold = %+v", apart.Oversold)
		}
		if same := apart.Oversold[0].Same; len(same) != 1 || same[0].Symbol != "SYMOLD" || same[0].To != "SYMNEW" {
			t.Errorf("same = %+v, want the symbol that holds enough", same)
		}
		right := previewSymbols(t, env, "renamed.csv", renamedFile, reviewForm(t, "false", service.ImportReview{Symbols: map[string]string{"SYMOLD": "SYMOLD", "SYMNEW": "SYMNEW"}, AssetKinds: kinds}))
		if len(right.Oversold) != 1 || !right.Oversold[0].Settled {
			t.Errorf("oversold = %+v, want it settled", right.Oversold)
		}
	})

	review := service.ImportReview{Symbols: map[string]string{"SYMOLD": "SYMNEW"}, AssetKinds: kinds, Version: got.Version}
	if rec := env.postCSVImport(t, "renamed.csv", []byte(renamedFile), reviewForm(t, "true", review)); rec.Code != http.StatusOK {
		t.Fatalf("commit = %d %s", rec.Code, rec.Body.String())
	}
	if assetIDBySymbolKind(t, env, "SYMOLD", "equity") != 0 {
		t.Error("the old symbol has an asset of its own")
	}
	held, err := repository.NewTransactionRepository(env.g).FoldQuantity(t.Context(), env.userID, env.accountID, assetIDBySymbolKind(t, env, "SYMNEW", "equity"))
	if err != nil || !held.IsZero() {
		t.Errorf("held = %s, %v, want none left", held, err)
	}
	again := previewSymbols(t, env, "renamed.csv", renamedFile, ask)
	if again.NewCount != 0 || again.Duplicates != 3 || provider.calls() != 1 {
		t.Errorf("the same file again = %+v after %d calls", again, provider.calls())
	}
	// Another file prints the old symbol again. It finds the same entries.
	later := previewSymbols(t, env, "later.csv", renamedFile+"2026-06-01,Bought,Buy,SYMNEW,New Harbor Robotics Inc,1,-12.00\n", ask)
	if later.NewCount != 1 || later.Duplicates != 3 || later.ends(t, "SYMNEW") != "1" || len(later.Renames) != 1 || provider.calls() != 1 {
		t.Errorf("a later file = %+v after %d calls", later, provider.calls())
	}
}

// The ledger decides, not the word of AI alone: a pair that nothing needs stays
// apart, and one short and one long security that AI says nothing about are two.
func TestImportCSVSymbols_StayApart(t *testing.T) {
	for _, c := range []struct {
		name     string
		lines    string
		same     []any
		renames  int
		oversold string
	}{
		{"AI says nothing", "2026-05-01,Bought,Buy,SYMOLD,35,-350\n2026-05-20,Sold,Sell,SYMNEW,-35,385\n", nil, 0, "SYMNEW"},
		{"both are held", "2026-05-01,Bought,Buy,SYMOLD,35,-350\n2026-05-20,Bought,Buy,SYMNEW,5,-55\n", []any{map[string]any{"old": "SYMOLD", "now": "SYMNEW"}}, 1, ""},
		{"it is short together too", "2026-05-01,Bought,Buy,SYMOLD,10,-100\n2026-05-20,Sold,Sell,SYMNEW,-35,385\n", []any{map[string]any{"old": "SYMOLD", "now": "SYMNEW"}}, 1, "SYMNEW"},
		{"AI contradicts itself", "2026-05-01,Bought,Buy,SYMOLD,35,-350\n2026-05-20,Sold,Sell,SYMNEW,-35,385\n",
			[]any{map[string]any{"old": "SYMOLD", "now": "SYMNEW"}, map[string]any{"old": "SYMNEW", "now": "SYMOLD"}}, 0, "SYMNEW"},
	} {
		t.Run(c.name, func(t *testing.T) {
			env := newCSVMappingEnv(t, "investment")
			cleanupAccountAssets(t, env, "SYMOLD", "SYMNEW")
			provider := &mappingProvider{}
			provider.reply(mappingJSON(t, map[string]any{"assets": []any{map[string]any{"symbol": "SYMOLD", "kind": "equity"}, map[string]any{"symbol": "SYMNEW", "kind": "equity"}}, "same_security": c.same}))
			srv := provider.server(t)
			defer srv.Close()
			_, version := env.bindExtraction(t, srv.URL, "mock-mapping")
			got := previewSymbols(t, env, "apart.csv", "Date,Description,Activity,Symbol,Quantity,Amount\n"+c.lines,
				map[string]string{"commit": "false", "ai_mapping": "true", "ai_activity": "true", "consent": "true", "config_version": version})
			if len(got.Renames) != c.renames || slices.ContainsFunc(got.Renames, func(r service.SymbolRename) bool { return r.Merged }) {
				t.Errorf("renames = %+v", got.Renames)
			}
			short := ""
			if len(got.Oversold) > 0 {
				short = got.Oversold[0].Symbol
			}
			if short != c.oversold {
				t.Errorf("oversold = %+v, want %q", got.Oversold, c.oversold)
			}
		})
	}
}

// The ledger has the old symbol, so what the file sells under the new one is
// booked there. An import moves no entry to another asset.
func TestImportCSVSymbols_LedgerHasTheOldTicker(t *testing.T) {
	env := newCSVMappingEnv(t, "investment")
	cleanupAccountAssets(t, env, "SYMOLD", "SYMNEW")
	ensureEquityAsset(t, env, "SYMOLD")
	day := model.Transaction{UserID: env.userID, AccountID: env.accountID, AssetID: assetIDBySymbolKind(t, env, "SYMOLD", "equity"), Kind: model.KindFlow,
		Amount: decimal.NewFromInt(35), Source: "manual", TransactionDate: time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)}
	if err := env.g.Create(&day).Error; err != nil {
		t.Fatal(err)
	}
	provider := &mappingProvider{}
	provider.reply(mappingJSON(t, map[string]any{"assets": []any{map[string]any{"symbol": "SYMNEW", "kind": "equity"}}}))
	srv := provider.server(t)
	defer srv.Close()
	_, version := env.bindExtraction(t, srv.URL, "mock-mapping")
	file := "Date,Description,Activity,Symbol,Quantity,Amount\n2026-05-20,Sold,Sell,SYMNEW,-35,385\n"
	got := previewSymbols(t, env, "sold.csv", file, map[string]string{"commit": "false", "ai_mapping": "true", "ai_activity": "true", "consent": "true", "config_version": version})
	if len(got.Oversold) != 1 || len(got.Oversold[0].Same) != 1 || got.Oversold[0].Same[0].Symbol != "SYMNEW" || got.Oversold[0].Same[0].To != "SYMOLD" {
		t.Fatalf("oversold = %+v, want the holding of the ledger offered", got.Oversold)
	}
	merged := previewSymbols(t, env, "sold.csv", file, reviewForm(t, "false", service.ImportReview{Symbols: map[string]string{"SYMNEW": "SYMOLD"}}))
	if len(merged.Oversold) != 0 || merged.ends(t, "SYMOLD") != "0" || len(merged.AssetTypes) != 0 {
		t.Errorf("merged = %+v", merged)
	}
}

// A bank lists an old buy under the new ticker. The file has it under the old
// one, and neither symbol is short, but the buy must not count twice.
func TestImportCSVSymbols_LedgerHasTheNewTicker(t *testing.T) {
	for _, c := range []struct {
		name   string
		units  int64
		merged bool
		dup    int
	}{
		{"the ledger has the trade", 35, true, 1},
		{"the ledger has another trade", 20, false, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			env := newCSVMappingEnv(t, "investment")
			cleanupAccountAssets(t, env, "SYMOLD", "SYMNEW")
			ensureEquityAsset(t, env, "SYMNEW")
			leg := func(symbol, kind string, amount int64) *model.Transaction {
				return &model.Transaction{UserID: env.userID, AccountID: env.accountID, AssetID: assetIDBySymbolKind(t, env, symbol, kind), Kind: model.KindTradeLeg,
					Amount: decimal.NewFromInt(amount), Source: model.SourcePlaid, TransactionDate: time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)}
			}
			if err := repository.NewTransactionRepository(env.g).CreateTradePair(t.Context(), leg("SYMNEW", "equity", c.units), leg("USD", "currency", -10*c.units)); err != nil {
				t.Fatal(err)
			}
			provider := &mappingProvider{}
			provider.reply(mappingJSON(t, map[string]any{"assets": []any{map[string]any{"symbol": "SYMOLD", "kind": "equity"}, map[string]any{"symbol": "SYMNEW", "kind": "equity"}},
				"same_security": []any{map[string]any{"old": "SYMOLD", "now": "SYMNEW"}}}))
			srv := provider.server(t)
			defer srv.Close()
			_, version := env.bindExtraction(t, srv.URL, "mock-mapping")
			got := previewSymbols(t, env, "old.csv", "Date,Description,Activity,Symbol,Quantity,Amount\n2026-05-01,Bought,Buy,SYMOLD,35,-350\n2026-05-20,Bought,Buy,SYMNEW,5,-55\n",
				map[string]string{"commit": "false", "ai_mapping": "true", "ai_activity": "true", "consent": "true", "config_version": version})
			if len(got.Renames) != 1 || got.Renames[0].Merged != c.merged || got.Duplicates != c.dup {
				t.Errorf("renames = %+v, duplicates = %d", got.Renames, got.Duplicates)
			}
		})
	}
}

// The date is the first column, so a text of one cell stands in it. Neither the
// text below the table nor one between its lines goes to AI.
func TestImportCSVSymbols_TextIsNotSent(t *testing.T) {
	env := newCSVMappingEnv(t, "investment")
	cleanupAccountAssets(t, env, "SYMTXT")
	provider := &mappingProvider{}
	provider.reply(mappingJSON(t, map[string]any{"assets": []any{map[string]any{"symbol": "SYMTXT", "kind": "equity"}}}))
	srv := provider.server(t)
	defer srv.Close()
	_, version := env.bindExtraction(t, srv.URL, "mock-mapping")
	file := "Exported for Robin Above\n" +
		"Date,Description,Activity,Symbol,Quantity,Amount\n" +
		"2026-05-01,Bought,Buy,SYMTXT,6,-60.00\n" +
		"Continued for Robin Between\n" +
		"Page of Robin Column,Robin Description,,SYMROBIN,,\n" +
		"2026-05-02,Record date of the payment,Notice,SYMTXT,,\n" +
		"2026-05-03,Bought,Buy,SYMTXT,1,-10.00\n" +
		"Prepared for Robin Below\n" +
		"\"1 Example Street, Robin Town\",,,,,\n"
	previewSymbols(t, env, "text.csv", file, map[string]string{
		"commit": "false", "ai_mapping": "true", "ai_activity": "true", "consent": "true", "config_version": version,
	})
	if provider.calls() != 1 {
		t.Fatalf("calls = %d, want 1", provider.calls())
	}
	_, user := providerRequestParts(t, provider.allBodies()[0])
	if strings.Contains(strings.ToLower(user), "robin") || strings.Count(user, `"line":`) != 3 || !strings.Contains(user, "Record date of the payment") {
		t.Errorf("request = %s, want the three lines with a date and no other text", user)
	}
}
