package handler

import (
	"net/http"
	"strings"
	"testing"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// An exchange reward line with a commission prints its gross value as the
// subtotal and the net money as the total. The reward is still the units.
const exchangeRewardCSV = "ID,Date,Activity,Asset,Quantity,Currency,Price,Subtotal,Amount,Fees,Description\n" +
	"a1,2026-11-09 08:00:00 UTC,Staking Income,XYZ,0.02,USD,$200.00,$4.00,$6.15,$2.15,Staking payout\n" +
	"a2,2026-11-08 08:00:00 UTC,Staking Income,XYZ,0.03,USD,$200.00,$6.00,$9.225,$3.225,Staking payout\n"

func ensureExchangeRewardAsset(t *testing.T, env *statementTestEnv, symbol string) {
	t.Helper()
	if _, err := repository.NewAssetRepository(env.g).EnsureBySymbolKind(t.Context(), symbol, model.AssetKindCrypto, symbol); err != nil {
		t.Fatalf("ensure %s: %v", symbol, err)
	}
}

func exchangeRewardEntries(t *testing.T, env *statementTestEnv) map[string]int {
	t.Helper()
	var usd model.Asset
	if err := env.g.Where("symbol = ? AND kind = ?", "USD", model.AssetKindFiat).First(&usd).Error; err != nil {
		t.Fatal(err)
	}
	var entries []model.Transaction
	if err := env.g.Where("account_id = ?", env.accountID).Order("id").Find(&entries).Error; err != nil {
		t.Fatal(err)
	}
	got := map[string]int{}
	for _, e := range entries {
		if e.AssetID == usd.ID {
			t.Errorf("reward import booked a cash entry: %+v", e)
		}
		var asset model.Asset
		if err := env.g.First(&asset, e.AssetID).Error; err != nil {
			t.Fatal(err)
		}
		got[asset.Symbol+" "+e.Amount.String()]++
	}
	return got
}

func previewExchangeRewardsWithAI(t *testing.T, env *statementTestEnv) (semanticsResult, *mappingProvider) {
	t.Helper()
	provider := &mappingProvider{}
	provider.replySequence(mappingJSON(t, map[string]any{"activities": []any{
		map[string]any{"line": 2, "activity": "reward"},
	}}))
	srv := provider.server(t)
	t.Cleanup(srv.Close)
	_, version := env.bindExtraction(t, srv.URL, "mock-mapping")
	fields := map[string]string{
		"commit": "false", "ai_mapping": "true", "ai_activity": "true", "consent": "true", "config_version": version,
	}
	rec := env.postCSVImport(t, "exchange.csv", []byte(exchangeRewardCSV), fields)
	if rec.Code != http.StatusOK {
		t.Fatalf("preview status = %d body = %s", rec.Code, rec.Body.String())
	}
	return decodeSemanticsResult(t, rec.Body.Bytes()), provider
}

// With AI, both reward lines of one wording are one question. The preview has
// no error and no pending choice, and saving books only the units, no cash.
func TestImportCSVSemantics_ExchangeRewardCommissionPreviewSavesWithoutCash(t *testing.T) {
	env := newCSVMappingEnv(t, "investment")
	cleanupAccountAssets(t, env, "XYZ")
	ensureExchangeRewardAsset(t, env, "XYZ")

	preview, provider := previewExchangeRewardsWithAI(t, env)
	if provider.calls() != 1 {
		t.Fatalf("provider calls = %d, want one activity request for both lines", provider.calls())
	}
	_, user := providerRequestParts(t, provider.allBodies()[0])
	open := user[strings.Index(user, `"open_lines"`):]
	if strings.Count(open, `"line":`) != 1 || !strings.Contains(open, `"line":2`) {
		t.Errorf("open lines = %s, want one question for the shared wording", open)
	}
	if preview.NewCount != 2 || preview.ErrorCount != 0 || preview.DuplicateCount != 0 || len(preview.Rows) != 2 {
		t.Fatalf("preview = %+v, want both rewards ready", preview)
	}
	for line, units := range map[int]string{2: "0.02", 3: "0.03"} {
		row := semanticsRowAt(t, preview.Rows, line)
		if row.Status != "new" || row.Error != "" || row.NeedsActivity || row.Activity != "reward" ||
			row.Symbol != "XYZ" || row.Amount != units || row.Cash != nil || !row.ActivityFromAI {
			t.Errorf("line %d = %+v, want reward %s XYZ from AI without cash", line, row, units)
		}
	}

	activities := map[int]string{2: "reward", 3: "reward"}
	savedRec := env.postCSVImport(t, "exchange.csv", []byte(exchangeRewardCSV), commitFields(t, preview.Mapping, activities, preview.Version, nil))
	if savedRec.Code != http.StatusOK {
		t.Fatalf("commit status = %d body = %s", savedRec.Code, savedRec.Body.String())
	}
	if provider.calls() != 1 {
		t.Fatalf("commit called provider; calls = %d", provider.calls())
	}
	saved := decodeSemanticsResult(t, savedRec.Body.Bytes())
	if !saved.Committed || saved.InsertedCount != 2 || saved.NewCount != 2 || saved.ErrorCount != 0 {
		t.Fatalf("saved = %+v, want two reward entries and no cash", saved)
	}
	got := exchangeRewardEntries(t, env)
	if len(got) != 2 || got["XYZ 0.02"] != 1 || got["XYZ 0.03"] != 1 {
		t.Errorf("booked entries = %v, want only the two XYZ rewards", got)
	}
}

// Without AI, the owner chooses Reward on the pending lines; the result is the
// same reward with only the units booked.
func TestImportCSVSemantics_ExchangeRewardCommissionManualChoiceSaves(t *testing.T) {
	env := newCSVMappingEnv(t, "investment")
	cleanupAccountAssets(t, env, "XYZ")
	ensureExchangeRewardAsset(t, env, "XYZ")

	rec := env.postCSVImport(t, "exchange.csv", []byte(exchangeRewardCSV), map[string]string{"commit": "false"})
	if rec.Code != http.StatusOK {
		t.Fatalf("preview status = %d body = %s", rec.Code, rec.Body.String())
	}
	preview := decodeSemanticsResult(t, rec.Body.Bytes())
	if preview.NewCount != 0 || preview.ErrorCount != 2 || len(preview.Rows) != 2 {
		t.Fatalf("preview = %+v, want both unknown lines left for the owner", preview)
	}
	for _, line := range []int{2, 3} {
		row := semanticsRowAt(t, preview.Rows, line)
		if row.Status != "error" || row.Error == "" || !row.NeedsActivity || row.ActivityFromAI {
			t.Errorf("line %d = %+v, want a pending activity choice", line, row)
		}
	}

	activities := map[int]string{2: "reward", 3: "reward"}
	resolvedRec := env.postCSVImport(t, "exchange.csv", []byte(exchangeRewardCSV), previewWithActivities(t, preview.Mapping, activities, nil))
	if resolvedRec.Code != http.StatusOK {
		t.Fatalf("resolved preview status = %d body = %s", resolvedRec.Code, resolvedRec.Body.String())
	}
	resolved := decodeSemanticsResult(t, resolvedRec.Body.Bytes())
	if resolved.NewCount != 2 || resolved.ErrorCount != 0 {
		t.Fatalf("resolved preview = %+v, want both rewards accepted", resolved)
	}
	for line, units := range map[int]string{2: "0.02", 3: "0.03"} {
		row := semanticsRowAt(t, resolved.Rows, line)
		if row.Status != "new" || row.Error != "" || row.NeedsActivity || row.Activity != "reward" ||
			row.Symbol != "XYZ" || row.Amount != units || row.Cash != nil || row.ActivityFromAI {
			t.Errorf("line %d = %+v, want manual reward %s XYZ without cash", line, row, units)
		}
	}
	savedRec := env.postCSVImport(t, "exchange.csv", []byte(exchangeRewardCSV), commitFields(t, preview.Mapping, activities, resolved.Version, nil))
	if savedRec.Code != http.StatusOK {
		t.Fatalf("commit status = %d body = %s", savedRec.Code, savedRec.Body.String())
	}
	saved := decodeSemanticsResult(t, savedRec.Body.Bytes())
	if !saved.Committed || saved.InsertedCount != 2 || saved.NewCount != 2 || saved.ErrorCount != 0 {
		t.Fatalf("saved = %+v, want two reward entries", saved)
	}
	got := exchangeRewardEntries(t, env)
	if len(got) != 2 || got["XYZ 0.02"] != 1 || got["XYZ 0.03"] != 1 {
		t.Errorf("booked entries = %v, want only the two XYZ rewards", got)
	}
}

// A preview left pending before the upgrade keeps its rows open: the answer
// that was dropped was never stored. Choosing Reward saves them, and entries
// already in the ledger stay as they were.
func TestImportCSVSemantics_OldExchangePreviewStaysPendingUntilManualReward(t *testing.T) {
	env := newCSVMappingEnv(t, "investment")
	cleanupAccountAssets(t, env, "XYZ")
	ensureExchangeRewardAsset(t, env, "XYZ")
	bank := ingestion.ColumnMapping{Date: "Date", Description: "Description", Amount: "Amount"}
	bankSaved := env.postCSVImport(t, "bank.csv", []byte("Date,Description,Amount\n2026-11-01,Opening deposit,100.00\n"), withFields(mappingForm(bank), map[string]string{"commit": "true"}))
	if bankSaved.Code != http.StatusOK {
		t.Fatalf("existing import status = %d body = %s", bankSaved.Code, bankSaved.Body.String())
	}
	if saved := decodeSemanticsResult(t, bankSaved.Body.Bytes()); saved.InsertedCount != 1 {
		t.Fatalf("existing import = %+v, want one booked entry", saved)
	}
	var before model.Transaction
	if err := env.g.Where("account_id = ?", env.accountID).Order("id").First(&before).Error; err != nil {
		t.Fatal(err)
	}

	rec := env.postCSVImport(t, "exchange.csv", []byte(exchangeRewardCSV), map[string]string{"commit": "false"})
	if rec.Code != http.StatusOK {
		t.Fatalf("old preview status = %d body = %s", rec.Code, rec.Body.String())
	}
	preview := decodeSemanticsResult(t, rec.Body.Bytes())
	if preview.NewCount != 0 || preview.ErrorCount != 2 || preview.JobID == nil {
		t.Fatalf("old preview = %+v, want both reward lines open with a staged job", preview)
	}
	view, err := env.svc.GetImportJob(t.Context(), env.userID, *preview.JobID)
	if err != nil || view.Preview == nil {
		t.Fatalf("reopen staged preview: view=%+v err=%v", view, err)
	}
	if view.Preview.NewCount != 0 || view.Preview.ErrorCount != 2 {
		t.Fatalf("reopened preview = %+v, want no answer to appear", view.Preview)
	}
	for _, row := range view.Preview.Rows {
		if row.Status != service.ImportError || !row.NeedsActivity || row.ActivityFromAI {
			t.Errorf("reopened row = %+v, want it pending", row)
		}
	}
	var afterPreview int64
	if err := env.g.Model(&model.Transaction{}).Where("account_id = ?", env.accountID).Count(&afterPreview).Error; err != nil || afterPreview != 1 {
		t.Fatalf("booked entries after preview = %d (err %v), want the existing one unchanged", afterPreview, err)
	}

	activities := map[int]string{2: "reward", 3: "reward"}
	resolvedRec := env.postCSVImport(t, "exchange.csv", []byte(exchangeRewardCSV), previewWithActivities(t, preview.Mapping, activities, nil))
	if resolvedRec.Code != http.StatusOK {
		t.Fatalf("resolved preview status = %d body = %s", resolvedRec.Code, resolvedRec.Body.String())
	}
	resolved := decodeSemanticsResult(t, resolvedRec.Body.Bytes())
	if resolved.NewCount != 2 || resolved.ErrorCount != 0 {
		t.Fatalf("resolved preview = %+v, want both rewards accepted", resolved)
	}
	savedRec := env.postCSVImport(t, "exchange.csv", []byte(exchangeRewardCSV), commitFields(t, preview.Mapping, activities, resolved.Version, nil))
	if savedRec.Code != http.StatusOK {
		t.Fatalf("commit status = %d body = %s", savedRec.Code, savedRec.Body.String())
	}
	if saved := decodeSemanticsResult(t, savedRec.Body.Bytes()); saved.InsertedCount != 2 || saved.ErrorCount != 0 {
		t.Fatalf("saved = %+v, want two reward entries", saved)
	}
	var entries []model.Transaction
	if err := env.g.Where("account_id = ?", env.accountID).Order("id").Find(&entries).Error; err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("booked entries = %d, want the old entry plus two rewards", len(entries))
	}
	if old := entries[0]; old.ID != before.ID || old.AssetID != before.AssetID || !old.Amount.Equal(before.Amount) ||
		!old.TransactionDate.Equal(before.TransactionDate) {
		t.Errorf("existing entry changed: before=%+v after=%+v", before, old)
	}
	got := map[string]int{}
	for _, e := range entries[1:] {
		var asset model.Asset
		if err := env.g.First(&asset, e.AssetID).Error; err != nil {
			t.Fatal(err)
		}
		got[asset.Symbol+" "+e.Amount.String()]++
	}
	if len(got) != 2 || got["XYZ 0.02"] != 1 || got["XYZ 0.03"] != 1 {
		t.Errorf("new entries = %v, want only the two XYZ rewards", got)
	}
}

// Uploading the same file again finds the reward rows already booked and adds
// nothing.
func TestImportCSVSemantics_ExchangeRewardCommissionReplayFindsBookedRows(t *testing.T) {
	env := newCSVMappingEnv(t, "investment")
	cleanupAccountAssets(t, env, "XYZ")
	ensureExchangeRewardAsset(t, env, "XYZ")

	preview, provider := previewExchangeRewardsWithAI(t, env)
	activities := map[int]string{2: "reward", 3: "reward"}
	savedRec := env.postCSVImport(t, "exchange.csv", []byte(exchangeRewardCSV), commitFields(t, preview.Mapping, activities, preview.Version, nil))
	if savedRec.Code != http.StatusOK {
		t.Fatalf("commit status = %d body = %s", savedRec.Code, savedRec.Body.String())
	}
	if saved := decodeSemanticsResult(t, savedRec.Body.Bytes()); saved.InsertedCount != 2 {
		t.Fatalf("saved = %+v, want two reward entries", saved)
	}

	replayRec := env.postCSVImport(t, "exchange.csv", []byte(exchangeRewardCSV), commitFields(t, preview.Mapping, activities, "", nil))
	if replayRec.Code != http.StatusOK {
		t.Fatalf("replay status = %d body = %s", replayRec.Code, replayRec.Body.String())
	}
	replayed := decodeSemanticsResult(t, replayRec.Body.Bytes())
	if !replayed.Committed || replayed.InsertedCount != 0 || replayed.DuplicateCount != 2 || replayed.ErrorCount != 0 {
		t.Fatalf("replay = %+v, want both reward rows recognized as booked", replayed)
	}
	if provider.calls() != 1 {
		t.Fatalf("replay called provider; calls = %d", provider.calls())
	}
	got := exchangeRewardEntries(t, env)
	if len(got) != 2 || got["XYZ 0.02"] != 1 || got["XYZ 0.03"] != 1 {
		t.Errorf("booked entries after replay = %v, want no duplicates", got)
	}
}
