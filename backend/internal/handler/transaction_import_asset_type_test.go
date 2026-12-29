package handler

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

const assetTypeETradeCSV = `Activity for period

Trade Dt,Action,Symbol,Quantity,Price,Security Description,Net Cash
12/15/2026,Buy,ABC,2,40,"Buy Example, Inc.",-81.00
12/17/2026,Sell,ABC,-1,44,Sell Example,43.00
`

type assetTypePreview struct {
	Symbol string `json:"symbol"`
	Name   string `json:"name,omitempty"`
	Kind   string `json:"kind,omitempty"`
}

type assetTypeRow struct {
	Line     int     `json:"line"`
	Date     string  `json:"date"`
	Amount   string  `json:"amount"`
	Cash     *string `json:"cash"`
	Activity string  `json:"activity"`
	Symbol   string  `json:"symbol"`
	Status   string  `json:"status"`
	Error    string  `json:"error"`
}

type assetTypeImportResult struct {
	Version        string             `json:"version"`
	Committed      bool               `json:"committed"`
	InsertedCount  int                `json:"inserted_count"`
	NewCount       int                `json:"new_count"`
	DuplicateCount int                `json:"duplicate_count"`
	ErrorCount     int                `json:"error_count"`
	AssetTypes     []assetTypePreview `json:"asset_types"`
	Rows           []assetTypeRow     `json:"rows"`
}

func decodeAssetTypeResultBytes(t *testing.T, body []byte) assetTypeImportResult {
	t.Helper()
	var env struct {
		Data assetTypeImportResult `json:"data"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatalf("decode import result: %v body=%s", err, body)
	}
	return env.Data
}

func assetMappingFields() map[string]string {
	return map[string]string{
		"date_col": "Trade Dt", "date_format": "MM/DD/YYYY", "amount_col": "Net Cash",
		"description_col": "Security Description", "activity_col": "Action",
		"symbol_col": "Symbol", "quantity_col": "Quantity",
	}
}

func withFields(base map[string]string, extra map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range base {
		out[k] = v
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

func reviewFields(review map[string]any, extra map[string]string) map[string]string {
	b, _ := json.Marshal(review)
	return withFields(extra, map[string]string{"review": string(b)})
}

func cleanupAccountAssets(t *testing.T, env *statementTestEnv, symbols ...string) {
	t.Helper()
	t.Cleanup(func() {
		env.g.Unscoped().Where("account_id = ?", env.accountID).Delete(&model.SourceRecord{})
		env.g.Unscoped().Where("account_id = ?", env.accountID).Delete(&model.Transaction{})
		env.g.Unscoped().Where("account_id = ?", env.accountID).Delete(&model.Position{})
		env.g.Unscoped().Where("symbol IN ? AND kind <> ?", symbols, model.AssetKindFiat).Delete(&model.Asset{})
	})
}

func assetIDBySymbolKind(t *testing.T, env *statementTestEnv, symbol, kind string) int64 {
	t.Helper()
	var asset model.Asset
	err := env.g.Where("symbol = ? AND kind = ?", symbol, kind).First(&asset).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0
	}
	if err != nil {
		t.Fatalf("look up asset %s/%s: %v", symbol, kind, err)
	}
	return asset.ID
}

func rowAtLine(t *testing.T, rows []assetTypeRow, line int) assetTypeRow {
	t.Helper()
	for _, row := range rows {
		if row.Line == line {
			return row
		}
	}
	t.Fatalf("line %d not in %+v", line, rows)
	return assetTypeRow{}
}

func TestImportCSVMapping_NewSymbolShowsRowsThenAsksAssetTypeOnceAndSaves(t *testing.T) {
	env := newCSVMappingEnv(t, "investment")
	cleanupAccountAssets(t, env, "ABC")
	for _, kind := range []string{model.AssetKindEquity, model.AssetKindFund, model.AssetKindCrypto, model.AssetKindBond, model.AssetKindCommodity, model.AssetKindOther} {
		if id := assetIDBySymbolKind(t, env, "ABC", kind); id != 0 {
			t.Fatalf("test requires an empty securities directory; ABC/%s already exists as %d", kind, id)
		}
	}

	provider := &mappingProvider{}
	provider.reply(mappingJSON(t, map[string]any{
		"date": "Trade Dt", "date_format": "MM/DD/YYYY", "description": "Security Description",
		"amount": "Net Cash", "debit": "", "credit": "", "activity": "Action", "symbol": "Symbol",
		"quantity": "Quantity", "balance": "",
	}))
	srv := provider.server(t)
	defer srv.Close()
	_, version := env.bindExtraction(t, srv.URL, "mock-mapping")

	// The production regression: one preview of the E*TRADE-shaped file into an
	// account whose securities directory is empty. Both trades stay visible;
	// the symbol is listed once and waits for its asset type instead of being
	// skipped with "Specify the asset kind for new symbols".
	first := env.postCSVImport(t, "etrade-activity.csv", []byte(assetTypeETradeCSV), map[string]string{
		"commit": "false", "ai_mapping": "true", "consent": "true", "config_version": version,
	})
	if first.Code != http.StatusOK {
		t.Fatalf("preview status = %d body = %s", first.Code, first.Body.String())
	}
	if provider.calls() != 2 {
		t.Fatalf("provider calls = %d, want the columns and the new symbol", provider.calls())
	}
	preview := decodeAssetTypeResultBytes(t, first.Body.Bytes())
	if preview.NewCount != 2 || preview.ErrorCount != 0 || preview.DuplicateCount != 0 || len(preview.Rows) != 2 {
		t.Fatalf("preview counts = new %d error %d duplicate %d rows %d, want 2/0/0/2", preview.NewCount, preview.ErrorCount, preview.DuplicateCount, len(preview.Rows))
	}
	for _, want := range []struct {
		line     int
		date     string
		activity string
		amount   string
		cash     string
	}{
		{4, "2026-12-15", "buy", "2", "-81"},
		{5, "2026-12-17", "sell", "-1", "43"},
	} {
		row := rowAtLine(t, preview.Rows, want.line)
		if row.Error != "" || row.Status != "new" || row.Symbol != "ABC" || row.Date[:10] != want.date ||
			row.Activity != want.activity || row.Amount != want.amount || row.Cash == nil || *row.Cash != want.cash {
			t.Errorf("line %d = %+v, want date %s %s %s cash %s ABC new", want.line, row, want.date, want.activity, want.amount, want.cash)
		}
	}
	if len(preview.AssetTypes) != 1 || preview.AssetTypes[0].Symbol != "ABC" || preview.AssetTypes[0].Kind != "" {
		t.Fatalf("asset_types = %+v, want one pending ABC", preview.AssetTypes)
	}

	// Saving without choosing the type is refused before anything is written.
	refused := env.postCSVImport(t, "etrade-activity.csv", []byte(assetTypeETradeCSV), withFields(assetMappingFields(), map[string]string{"commit": "true"}))
	if refused.Code != http.StatusConflict {
		t.Fatalf("commit without asset type = %d %s, want 409", refused.Code, refused.Body.String())
	}
	var apiErr struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(refused.Body.Bytes(), &apiErr); err != nil || apiErr.Code != "ASSET_KIND_REQUIRED" {
		t.Errorf("commit error = %s", refused.Body.String())
	}
	var count int64
	if err := env.g.Model(&model.Transaction{}).Where("account_id = ?", env.accountID).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("refused commit wrote %d transactions (err %v)", count, err)
	}
	if id := assetIDBySymbolKind(t, env, "ABC", model.AssetKindEquity); id != 0 {
		t.Fatalf("refused commit created ABC equity %d", id)
	}

	// Choosing the type re-previews locally from the same mapping; no second AI call.
	chosen := reviewFields(map[string]any{"asset_kinds": map[string]string{"ABC": "equity"}}, withFields(assetMappingFields(), map[string]string{"commit": "false"}))
	again := env.postCSVImport(t, "etrade-activity.csv", []byte(assetTypeETradeCSV), chosen)
	if again.Code != http.StatusOK {
		t.Fatalf("re-preview status = %d body = %s", again.Code, again.Body.String())
	}
	if provider.calls() != 2 {
		t.Fatalf("re-preview called provider; calls = %d", provider.calls())
	}
	resolved := decodeAssetTypeResultBytes(t, again.Body.Bytes())
	if resolved.NewCount != 2 || resolved.ErrorCount != 0 || len(resolved.AssetTypes) != 1 || resolved.AssetTypes[0].Kind != "equity" {
		t.Fatalf("resolved preview = %+v", resolved)
	}
	if resolved.Version == "" {
		t.Fatal("resolved preview has no version")
	}

	// Saving applies the same choice, creates the asset and books both trades.
	commitFields := reviewFields(map[string]any{
		"asset_kinds": map[string]string{"ABC": "equity"},
		"version":     resolved.Version,
	}, withFields(assetMappingFields(), map[string]string{"commit": "true"}))
	savedRec := env.postCSVImport(t, "etrade-activity.csv", []byte(assetTypeETradeCSV), commitFields)
	if savedRec.Code != http.StatusOK {
		t.Fatalf("commit status = %d body = %s", savedRec.Code, savedRec.Body.String())
	}
	saved := decodeAssetTypeResultBytes(t, savedRec.Body.Bytes())
	if !saved.Committed || saved.InsertedCount != 4 || saved.NewCount != 2 || saved.ErrorCount != 0 {
		t.Fatalf("commit = %+v, want committed 4 legs, 2 rows, no errors", saved)
	}
	if provider.calls() != 2 {
		t.Fatalf("commit called provider; calls = %d", provider.calls())
	}
	equityID := assetIDBySymbolKind(t, env, "ABC", model.AssetKindEquity)
	if equityID == 0 {
		t.Fatal("commit did not create the ABC equity asset")
	}
	var usd model.Asset
	if err := env.g.Where("symbol = ? AND kind = ?", "USD", model.AssetKindFiat).First(&usd).Error; err != nil {
		t.Fatal(err)
	}
	var entries []model.Transaction
	if err := env.g.Where("account_id = ?", env.accountID).Order("id").Find(&entries).Error; err != nil {
		t.Fatal(err)
	}
	if len(entries) != 4 {
		t.Fatalf("booked %d legs, want 4: %+v", len(entries), entries)
	}
	got := map[string]bool{}
	for _, e := range entries {
		if e.AssetID == equityID {
			got["ABC "+e.Amount.String()] = true
		}
		if e.AssetID == usd.ID {
			got["USD "+e.Amount.String()] = true
		}
		if e.AssetID != equityID && e.AssetID != usd.ID {
			t.Errorf("unexpected asset on booked leg: %+v", e)
		}
	}
	for _, want := range []string{"ABC 2", "ABC -1", "USD -81", "USD 43"} {
		if !got[want] {
			t.Errorf("missing booked leg %q; got %v", want, got)
		}
	}

	// Replaying the file (now with the asset in place) adds nothing and never asks AI.
	replayFields := withFields(assetMappingFields(), map[string]string{"commit": "true"})
	replayRec := env.postCSVImport(t, "etrade-activity.csv", []byte(assetTypeETradeCSV), replayFields)
	if replayRec.Code != http.StatusOK {
		t.Fatalf("replay status = %d body = %s", replayRec.Code, replayRec.Body.String())
	}
	replayed := decodeAssetTypeResultBytes(t, replayRec.Body.Bytes())
	if replayed.InsertedCount != 0 || replayed.DuplicateCount != 2 || replayed.ErrorCount != 0 {
		t.Fatalf("replay = %+v, want 0 inserted, 2 duplicates", replayed)
	}
	if provider.calls() != 2 {
		t.Fatalf("replay called provider; calls = %d", provider.calls())
	}
	if err := env.g.Model(&model.Transaction{}).Where("account_id = ?", env.accountID).Count(&count).Error; err != nil || count != 4 {
		t.Fatalf("replay changed transaction count to %d (err %v)", count, err)
	}
}

func TestImportCSVAssetType_MixedExistingFundAndUnknownSymbol(t *testing.T) {
	env := newCSVMappingEnv(t, "investment")
	cleanupAccountAssets(t, env, "EXFUND", "NEW1")
	assets := repository.NewAssetRepository(env.g)
	fund, err := assets.EnsureBySymbolKind(t.Context(), "EXFUND", model.AssetKindFund, "Existing Fund")
	if err != nil {
		t.Fatal(err)
	}
	unknown := assetIDBySymbolKind(t, env, "NEW1", model.AssetKindEquity)
	if unknown != 0 {
		t.Fatalf("test requires no NEW1 asset, found equity %d", unknown)
	}

	csv := "Date,Description,Amount,Activity,Symbol,Quantity\n" +
		"2026-12-01,Buy existing fund,-100,Buy,EXFUND,2\n" +
		"2026-12-02,Buy new security,-50,Buy,NEW1,1\n"
	prevRec := env.postCSVImport(t, "mixed.csv", []byte(csv), map[string]string{"commit": "false"})
	if prevRec.Code != http.StatusOK {
		t.Fatalf("preview status = %d body = %s", prevRec.Code, prevRec.Body.String())
	}
	preview := decodeAssetTypeResultBytes(t, prevRec.Body.Bytes())
	if preview.NewCount != 2 || preview.ErrorCount != 0 {
		t.Fatalf("preview = %+v", preview)
	}
	if len(preview.AssetTypes) != 1 || preview.AssetTypes[0].Symbol != "NEW1" || preview.AssetTypes[0].Kind != "" {
		t.Fatalf("asset_types = %+v, want only NEW1 pending; existing fund keeps its type", preview.AssetTypes)
	}

	again := env.postCSVImport(t, "mixed.csv", []byte(csv), reviewFields(map[string]any{
		"asset_kinds": map[string]string{"NEW1": "crypto"},
	}, map[string]string{"commit": "false"}))
	if again.Code != http.StatusOK {
		t.Fatalf("re-preview status = %d body = %s", again.Code, again.Body.String())
	}
	resolved := decodeAssetTypeResultBytes(t, again.Body.Bytes())
	if resolved.NewCount != 2 || resolved.ErrorCount != 0 || len(resolved.AssetTypes) != 1 || resolved.AssetTypes[0].Kind != "crypto" {
		t.Fatalf("resolved preview = %+v", resolved)
	}
	savedRec := env.postCSVImport(t, "mixed.csv", []byte(csv), reviewFields(map[string]any{
		"asset_kinds": map[string]string{"NEW1": "crypto"},
		"version":     resolved.Version,
	}, map[string]string{"commit": "true"}))
	if savedRec.Code != http.StatusOK {
		t.Fatalf("commit status = %d body = %s", savedRec.Code, savedRec.Body.String())
	}
	saved := decodeAssetTypeResultBytes(t, savedRec.Body.Bytes())
	if saved.InsertedCount != 4 || saved.ErrorCount != 0 {
		t.Fatalf("commit = %+v", saved)
	}
	if id := assetIDBySymbolKind(t, env, "EXFUND", model.AssetKindFund); id != fund.ID {
		t.Errorf("existing fund id = %d, want %d", id, fund.ID)
	}
	if id := assetIDBySymbolKind(t, env, "EXFUND", model.AssetKindEquity); id != 0 {
		t.Errorf("existing fund was duplicated as equity asset %d", id)
	}
	cryptoID := assetIDBySymbolKind(t, env, "NEW1", model.AssetKindCrypto)
	if cryptoID == 0 {
		t.Fatal("chosen crypto asset for NEW1 was not created")
	}
	if id := assetIDBySymbolKind(t, env, "NEW1", model.AssetKindEquity); id != 0 {
		t.Errorf("NEW1 was also created as equity asset %d", id)
	}
	var entries []model.Transaction
	if err := env.g.Where("account_id = ?", env.accountID).Find(&entries).Error; err != nil {
		t.Fatal(err)
	}
	seenFund, seenCrypto := false, false
	for _, e := range entries {
		if e.AssetID == fund.ID {
			seenFund = true
		}
		if e.AssetID == cryptoID {
			seenCrypto = true
		}
	}
	if !seenFund || !seenCrypto {
		t.Errorf("booked legs did not use existing fund %d and new crypto %d: %+v", fund.ID, cryptoID, entries)
	}
}

func TestImportCSVAssetType_ExplicitKindsAreAdoptedPerRow(t *testing.T) {
	env := newCSVMappingEnv(t, "investment")
	cleanupAccountAssets(t, env, "EXF", "EXC", "DUAL")
	csv := "Date,Description,Asset kind,Activity,Symbol,Quantity,Amount\n" +
		"2026-12-01,Fund purchase,fund,Buy,EXF,2,-20\n" +
		"2026-12-02,Crypto purchase,crypto,Buy,EXC,3,-30\n" +
		"2026-12-03,Share purchase,equity,Buy,DUAL,1,-10\n" +
		"2026-12-04,Coin sale,crypto,Sell,DUAL,-1,7\n"
	prevRec := env.postCSVImport(t, "kinds.csv", []byte(csv), map[string]string{"commit": "false"})
	if prevRec.Code != http.StatusOK {
		t.Fatalf("preview status = %d body = %s", prevRec.Code, prevRec.Body.String())
	}
	preview := decodeAssetTypeResultBytes(t, prevRec.Body.Bytes())
	if preview.NewCount != 4 || preview.ErrorCount != 0 || len(preview.Rows) != 4 {
		t.Fatalf("preview = %+v", preview)
	}
	if len(preview.AssetTypes) != 0 {
		t.Fatalf("explicit kinds must be adopted without asking: %+v", preview.AssetTypes)
	}
	savedRec := env.postCSVImport(t, "kinds.csv", []byte(csv), map[string]string{"commit": "true"})
	if savedRec.Code != http.StatusOK {
		t.Fatalf("commit status = %d body = %s", savedRec.Code, savedRec.Body.String())
	}
	saved := decodeAssetTypeResultBytes(t, savedRec.Body.Bytes())
	if saved.InsertedCount != 8 || saved.ErrorCount != 0 {
		t.Fatalf("commit = %+v", saved)
	}
	for _, want := range [][2]string{
		{"EXF", model.AssetKindFund},
		{"EXC", model.AssetKindCrypto},
		{"DUAL", model.AssetKindEquity},
		{"DUAL", model.AssetKindCrypto},
	} {
		if id := assetIDBySymbolKind(t, env, want[0], want[1]); id == 0 {
			t.Errorf("missing asset %s/%s", want[0], want[1])
		}
	}
}

func TestImportCSVAssetType_AmbiguousExistingSymbolPromptsAndUsesChosenKind(t *testing.T) {
	env := newCSVMappingEnv(t, "investment")
	cleanupAccountAssets(t, env, "AMB")
	assets := repository.NewAssetRepository(env.g)
	equity, err := assets.EnsureBySymbolKind(t.Context(), "AMB", model.AssetKindEquity, "Ambiguous Shares")
	if err != nil {
		t.Fatal(err)
	}
	crypto, err := assets.EnsureBySymbolKind(t.Context(), "AMB", model.AssetKindCrypto, "Ambiguous Coin")
	if err != nil {
		t.Fatal(err)
	}
	csv := "Date,Description,Amount,Activity,Symbol,Quantity\n2026-12-01,Buy ambiguous,-50,Buy,AMB,2\n"
	prevRec := env.postCSVImport(t, "ambiguous.csv", []byte(csv), map[string]string{"commit": "false"})
	if prevRec.Code != http.StatusOK {
		t.Fatalf("preview status = %d body = %s", prevRec.Code, prevRec.Body.String())
	}
	preview := decodeAssetTypeResultBytes(t, prevRec.Body.Bytes())
	if preview.NewCount != 1 || preview.ErrorCount != 0 || preview.Rows[0].Error != "" || preview.Rows[0].Status != "new" {
		t.Fatalf("ambiguous preview must keep the row visible, got %+v", preview)
	}
	if len(preview.AssetTypes) != 1 || preview.AssetTypes[0].Symbol != "AMB" || preview.AssetTypes[0].Kind != "" {
		t.Fatalf("asset_types = %+v, want pending AMB", preview.AssetTypes)
	}
	refused := env.postCSVImport(t, "ambiguous.csv", []byte(csv), map[string]string{"commit": "true"})
	if refused.Code != http.StatusConflict {
		t.Fatalf("commit without kind = %d %s, want 409", refused.Code, refused.Body.String())
	}

	resolvedRec := env.postCSVImport(t, "ambiguous.csv", []byte(csv), reviewFields(map[string]any{
		"asset_kinds": map[string]string{"AMB": "crypto"},
	}, map[string]string{"commit": "false"}))
	if resolvedRec.Code != http.StatusOK {
		t.Fatalf("resolved preview = %d %s", resolvedRec.Code, resolvedRec.Body.String())
	}
	resolved := decodeAssetTypeResultBytes(t, resolvedRec.Body.Bytes())
	if len(resolved.AssetTypes) != 1 || resolved.AssetTypes[0].Kind != "crypto" {
		t.Fatalf("resolved asset_types = %+v", resolved.AssetTypes)
	}
	savedRec := env.postCSVImport(t, "ambiguous.csv", []byte(csv), reviewFields(map[string]any{
		"asset_kinds": map[string]string{"AMB": "crypto"},
		"version":     resolved.Version,
	}, map[string]string{"commit": "true"}))
	if savedRec.Code != http.StatusOK {
		t.Fatalf("commit status = %d body = %s", savedRec.Code, savedRec.Body.String())
	}
	saved := decodeAssetTypeResultBytes(t, savedRec.Body.Bytes())
	if saved.InsertedCount != 2 || saved.ErrorCount != 0 {
		t.Fatalf("commit = %+v", saved)
	}
	var entries []model.Transaction
	if err := env.g.Where("account_id = ?", env.accountID).Find(&entries).Error; err != nil {
		t.Fatal(err)
	}
	sawSecurity := false
	for _, e := range entries {
		if e.AssetID == crypto.ID {
			sawSecurity = true
		}
		if e.AssetID == equity.ID {
			t.Errorf("chosen crypto import booked a leg to the existing equity asset: %+v", e)
		}
	}
	if !sawSecurity {
		t.Errorf("chosen crypto asset %d has no booked leg: %+v", crypto.ID, entries)
	}

	// Reopening the file after saving recognizes the booked rows by file and
	// line even though the symbol still has two existing assets. It must not
	// ask for the asset type again or import anything a second time.
	replayPrevRec := env.postCSVImport(t, "ambiguous.csv", []byte(csv), map[string]string{"commit": "false"})
	if replayPrevRec.Code != http.StatusOK {
		t.Fatalf("replay preview status = %d body = %s", replayPrevRec.Code, replayPrevRec.Body.String())
	}
	replayPrev := decodeAssetTypeResultBytes(t, replayPrevRec.Body.Bytes())
	if replayPrev.NewCount != 0 || replayPrev.DuplicateCount != 1 || replayPrev.ErrorCount != 0 || len(replayPrev.Rows) != 1 || replayPrev.Rows[0].Status != "duplicate" || len(replayPrev.AssetTypes) != 0 {
		t.Fatalf("replay preview = %+v, want one duplicate and no pending asset type", replayPrev)
	}
	replayRec := env.postCSVImport(t, "ambiguous.csv", []byte(csv), map[string]string{"commit": "true"})
	if replayRec.Code != http.StatusOK {
		t.Fatalf("replay commit status = %d body = %s", replayRec.Code, replayRec.Body.String())
	}
	replayed := decodeAssetTypeResultBytes(t, replayRec.Body.Bytes())
	if replayed.InsertedCount != 0 || replayed.DuplicateCount != 1 || replayed.ErrorCount != 0 || len(replayed.AssetTypes) != 0 {
		t.Fatalf("replay commit = %+v, want one duplicate, no inserts and no pending asset type", replayed)
	}
	var afterReplay int64
	if err := env.g.Model(&model.Transaction{}).Where("account_id = ?", env.accountID).Count(&afterReplay).Error; err != nil || afterReplay != 2 {
		t.Fatalf("replay changed transaction count to %d (err %v), want 2", afterReplay, err)
	}
}

func TestImportCSVAssetType_ExplicitKindAndUnspecifiedRowStayConsistentInEitherOrder(t *testing.T) {
	for _, tc := range []struct {
		name   string
		symbol string
		csv    string
	}{
		{
			name:   "explicit fund first",
			symbol: "MIXF",
			csv: "Date,Description,Asset kind,Activity,Symbol,Quantity,Amount\n" +
				"2026-12-01,Fund purchase,fund,Buy,MIXF,2,-20\n" +
				"2026-12-02,Purchase without kind,,Buy,MIXF,3,-30\n",
		},
		{
			name:   "unspecified row first",
			symbol: "MIXR",
			csv: "Date,Description,Asset kind,Activity,Symbol,Quantity,Amount\n" +
				"2026-12-02,Purchase without kind,,Buy,MIXR,3,-30\n" +
				"2026-12-01,Fund purchase,fund,Buy,MIXR,2,-20\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newCSVMappingEnv(t, "investment")
			cleanupAccountAssets(t, env, tc.symbol)

			// An explicit kind on one row does not settle another row of the
			// same symbol in the same file: no asset exists before the import.
			prevRec := env.postCSVImport(t, "mixed-kinds.csv", []byte(tc.csv), map[string]string{"commit": "false"})
			if prevRec.Code != http.StatusOK {
				t.Fatalf("preview status = %d body = %s", prevRec.Code, prevRec.Body.String())
			}
			preview := decodeAssetTypeResultBytes(t, prevRec.Body.Bytes())
			if preview.NewCount != 2 || preview.ErrorCount != 0 || len(preview.Rows) != 2 {
				t.Fatalf("preview = %+v, want both rows new", preview)
			}
			if len(preview.AssetTypes) != 1 || preview.AssetTypes[0].Symbol != tc.symbol || preview.AssetTypes[0].Kind != "" {
				t.Fatalf("asset_types = %+v, want one pending %s", preview.AssetTypes, tc.symbol)
			}

			refused := env.postCSVImport(t, "mixed-kinds.csv", []byte(tc.csv), map[string]string{"commit": "true"})
			if refused.Code != http.StatusConflict {
				t.Fatalf("commit without kind = %d %s, want 409", refused.Code, refused.Body.String())
			}
			var count int64
			if err := env.g.Model(&model.Transaction{}).Where("account_id = ?", env.accountID).Count(&count).Error; err != nil || count != 0 {
				t.Fatalf("refused commit wrote %d transactions (err %v)", count, err)
			}
			for _, kind := range []string{model.AssetKindEquity, model.AssetKindFund, model.AssetKindCrypto, model.AssetKindBond, model.AssetKindCommodity, model.AssetKindOther} {
				if id := assetIDBySymbolKind(t, env, tc.symbol, kind); id != 0 {
					t.Fatalf("refused commit created %s/%s as %d", tc.symbol, kind, id)
				}
			}

			// The unspecified row takes the chosen type; the row that names
			// fund keeps its own type.
			resolvedRec := env.postCSVImport(t, "mixed-kinds.csv", []byte(tc.csv), reviewFields(map[string]any{
				"asset_kinds": map[string]string{tc.symbol: "crypto"},
			}, map[string]string{"commit": "false"}))
			if resolvedRec.Code != http.StatusOK {
				t.Fatalf("resolved preview status = %d body = %s", resolvedRec.Code, resolvedRec.Body.String())
			}
			resolved := decodeAssetTypeResultBytes(t, resolvedRec.Body.Bytes())
			if len(resolved.AssetTypes) != 1 || resolved.AssetTypes[0].Kind != "crypto" || resolved.Version == "" {
				t.Fatalf("resolved preview = %+v", resolved)
			}
			savedRec := env.postCSVImport(t, "mixed-kinds.csv", []byte(tc.csv), reviewFields(map[string]any{
				"asset_kinds": map[string]string{tc.symbol: "crypto"},
				"version":     resolved.Version,
			}, map[string]string{"commit": "true"}))
			if savedRec.Code != http.StatusOK {
				t.Fatalf("commit status = %d body = %s", savedRec.Code, savedRec.Body.String())
			}
			saved := decodeAssetTypeResultBytes(t, savedRec.Body.Bytes())
			if saved.InsertedCount != 4 || saved.NewCount != 2 || saved.ErrorCount != 0 {
				t.Fatalf("commit = %+v, want 4 legs and 2 rows", saved)
			}
			fundID := assetIDBySymbolKind(t, env, tc.symbol, model.AssetKindFund)
			cryptoID := assetIDBySymbolKind(t, env, tc.symbol, model.AssetKindCrypto)
			if fundID == 0 || cryptoID == 0 || fundID == cryptoID {
				t.Fatalf("assets for %s = fund %d, crypto %d, want both created separately", tc.symbol, fundID, cryptoID)
			}
			if id := assetIDBySymbolKind(t, env, tc.symbol, model.AssetKindEquity); id != 0 {
				t.Errorf("unexpected %s equity asset %d", tc.symbol, id)
			}
			var entries []model.Transaction
			if err := env.g.Where("account_id = ?", env.accountID).Find(&entries).Error; err != nil {
				t.Fatal(err)
			}
			seen := map[string]bool{}
			for _, e := range entries {
				switch e.AssetID {
				case fundID:
					seen["fund "+e.Amount.String()] = true
				case cryptoID:
					seen["crypto "+e.Amount.String()] = true
				}
			}
			if !seen["fund 2"] || !seen["crypto 3"] {
				t.Errorf("booked legs = %v, want 2 fund units and 3 crypto units", seen)
			}
		})
	}
}

func TestImportCSVAssetType_ChangedChoiceAndInvalidChoice(t *testing.T) {
	env := newCSVMappingEnv(t, "investment")
	cleanupAccountAssets(t, env, "SWCH")
	csv := "Date,Description,Amount,Activity,Symbol,Quantity\n2026-12-01,Buy switch,-50,Buy,SWCH,2\n"

	invalidRec := env.postCSVImport(t, "switch.csv", []byte(csv), reviewFields(map[string]any{
		"asset_kinds": map[string]string{"SWCH": "stock"},
	}, map[string]string{"commit": "false"}))
	if invalidRec.Code != http.StatusOK {
		t.Fatalf("invalid-choice preview = %d %s", invalidRec.Code, invalidRec.Body.String())
	}
	invalid := decodeAssetTypeResultBytes(t, invalidRec.Body.Bytes())
	if len(invalid.AssetTypes) != 1 || invalid.AssetTypes[0].Kind != "" {
		t.Fatalf("an unknown kind must stay pending, got %+v", invalid.AssetTypes)
	}

	for _, kind := range []string{"equity", "fund"} {
		rec := env.postCSVImport(t, "switch.csv", []byte(csv), reviewFields(map[string]any{
			"asset_kinds": map[string]string{"SWCH": kind},
		}, map[string]string{"commit": "false"}))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s preview = %d %s", kind, rec.Code, rec.Body.String())
		}
		res := decodeAssetTypeResultBytes(t, rec.Body.Bytes())
		if len(res.AssetTypes) != 1 || res.AssetTypes[0].Kind != kind || len(res.Rows) != 1 || res.Rows[0].Status != "new" || res.Rows[0].Error != "" {
			t.Fatalf("%s preview = %+v", kind, res)
		}
	}

	finalRec := env.postCSVImport(t, "switch.csv", []byte(csv), reviewFields(map[string]any{
		"asset_kinds": map[string]string{"SWCH": "fund"},
	}, map[string]string{"commit": "true"}))
	if finalRec.Code != http.StatusOK {
		t.Fatalf("commit status = %d body = %s", finalRec.Code, finalRec.Body.String())
	}
	saved := decodeAssetTypeResultBytes(t, finalRec.Body.Bytes())
	if saved.InsertedCount != 2 || saved.ErrorCount != 0 {
		t.Fatalf("commit = %+v", saved)
	}
	if id := assetIDBySymbolKind(t, env, "SWCH", model.AssetKindFund); id == 0 {
		t.Error("chosen fund asset was not created")
	}
	if id := assetIDBySymbolKind(t, env, "SWCH", model.AssetKindEquity); id != 0 {
		t.Errorf("earlier equity choice leaked into save: asset %d", id)
	}
}
