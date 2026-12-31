package service_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ai"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
	"github.com/gregwym/offbook/backend/internal/testutil/statementfile"
)

func fixedStatementExtraction(t *testing.T, answer string) (*ingestion.Extraction, ingestion.Document) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{
			"finish_reason": "stop",
			"message":       map[string]any{"role": "assistant", "content": answer},
		}}})
	}))
	t.Cleanup(srv.Close)
	ex, err := ai.NewDocumentExtractor(&service.ResolvedProvider{Provider: "openai", Endpoint: srv.URL, Model: "invented"})
	if err != nil {
		t.Fatal(err)
	}
	doc := ingestion.Document{Filename: "positions.pdf", MIME: "application/pdf", Data: []byte("%PDF-1.4 synthetic positions")}
	ext, err := ex.Extract(t.Context(), doc)
	if err != nil {
		t.Fatal(err)
	}
	return ext, doc
}

const positionLotsAnswer = `{"statement":{"account_type":"brokerage","currency":"USD","page_count":1},
	"pages":[{"page":1,"kind":"holdings","rows_count":0,"complete":true}],
	"summary":{"opening":"0.00","closing":"0.00"},"statement_date":"2026-06-30",
	%s
	"positions":[
		{"symbol":"ACME","name":"Acme Robotics Inc","asset_kind":"equity","quantity":"10.125","price":"100.00","value":"1012.50","as_of":"2026-06-30","opening":"10.125","lot":"Lot A","confidence":0.99},
		{"symbol":"ACME","name":"Acme Robotics Inc","asset_kind":"equity","quantity":"20.25","price":"100.00","value":"2025.00","as_of":"2026-06-30","opening":"20.25","lot":"Lot B","confidence":0.99},
		{"symbol":"ACME","name":"Acme Robotics Inc","asset_kind":"equity","quantity":"3.5","price":"100.00","value":"350.00","as_of":"2026-06-30","opening":"3.5","lot":"Lot C","confidence":0.99}
	]}`

// Acceptance 2: a matching printed total is Ready; a different one is Needs a
// look with the printed total, the sum and the difference; no printed total
// behaves as before.
func TestStatementPositions_PrintedTotalReadyOrNeedsLook(t *testing.T) {
	for _, tc := range []struct {
		name, totals, wantState string
		wantReason              []string
	}{
		{"matching total is Ready", `"position_totals":[{"symbol":"ACME","quantity":"33.875"}],`, service.ImportStateReady, nil},
		{"different total is Needs a look", `"position_totals":[{"symbol":"ACME","quantity":"34.875"}],`, service.ImportStateNeedsLook, []string{"34.875", "33.875", "1"}},
		{"no total is unchanged", ``, service.ImportStateReady, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, userID, accountID, g := newAtomicImportSvc(t)
			if err := g.Model(&model.Account{}).Where("id = ?", accountID).Update("account_type", "investment").Error; err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { g.Unscoped().Where("symbol = ?", "ACME").Delete(&model.Asset{}) })
			ext, _ := fixedStatementExtraction(t, strings.Replace(positionLotsAnswer, "%s", tc.totals, 1))
			view := stagedStatement(t, svc, userID, accountID, ext)
			if view.Summary == nil || view.Summary.State != tc.wantState {
				t.Fatalf("summary = %+v, want state %s", view.Summary, tc.wantState)
			}
			for _, want := range tc.wantReason {
				if !strings.Contains(view.Summary.Reason, want) {
					t.Errorf("reason %q lacks %q", view.Summary.Reason, want)
				}
			}
		})
	}
}

// Overlay: undoing an import and importing the same statement again saves the
// same summed quantity.
func TestStatementPositions_UndoAndReimportKeepSum(t *testing.T) {
	svc, userID, accountID, g := newAtomicImportSvc(t)
	if err := g.Model(&model.Account{}).Where("id = ?", accountID).Update("account_type", "investment").Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { g.Unscoped().Where("symbol = ?", "ACME").Delete(&model.Asset{}) })
	t.Cleanup(func() { g.Unscoped().Where("account_id = ?", accountID).Delete(&model.Position{}) })
	t.Cleanup(func() { g.Where("account_id = ?", accountID).Delete(&model.AccountBalanceObservation{}) })
	ext, doc := fixedStatementExtraction(t, strings.Replace(positionLotsAnswer, "%s", "", 1))
	ctx := context.Background()
	quantity := func() decimal.Decimal {
		var obs model.AccountBalanceObservation
		if err := g.Where("account_id = ? AND report_kind = ?", accountID, "position").Order("id DESC").First(&obs).Error; err != nil {
			t.Fatalf("position observation: %v", err)
		}
		return obs.ObservedQuantity
	}
	res, err := statementfile.Import(ctx, svc, service.ImportReview{}, userID, accountID, doc, ext, true, nil)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if got := quantity(); !got.Equal(decimal.RequireFromString("33.875")) {
		t.Fatalf("after import quantity = %s, want 33.875", got)
	}
	if _, err := svc.UndoImport(ctx, userID, *res.JobID); err != nil {
		t.Fatalf("undo: %v", err)
	}
	if _, err := statementfile.Import(ctx, svc, service.ImportReview{}, userID, accountID, doc, ext, true, nil); err != nil {
		t.Fatalf("reimport: %v", err)
	}
	if got := quantity(); !got.Equal(decimal.RequireFromString("33.875")) {
		t.Errorf("after undo and reimport quantity = %s, want 33.875", got)
	}
}

// Overlay: a preview read before the upgrade (an extraction without any of the
// new model fields) still previews and saves unchanged.
func TestStatementPositions_OldPreviewStillDisplaysAndSaves(t *testing.T) {
	svc, userID, accountID, g := newAtomicImportSvc(t)
	if err := g.Model(&model.Account{}).Where("id = ?", accountID).Update("account_type", "investment").Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { g.Unscoped().Where("symbol = ?", "OLDSUM").Delete(&model.Asset{}) })
	t.Cleanup(func() { g.Unscoped().Where("account_id = ?", accountID).Delete(&model.Position{}) })
	t.Cleanup(func() { g.Where("account_id = ?", accountID).Delete(&model.AccountBalanceObservation{}) })
	asOf := time.Date(2026, 6, 30, 0, 0, 0, 0, time.UTC)
	ext := &ingestion.Extraction{
		Source: "pdf",
		Positions: []ingestion.ParsedPosition{{
			Line: 1, Symbol: "OLDSUM", Name: "Old Sum Inc", AssetKind: "equity",
			Quantity: decimal.RequireFromString("33.875"), Opening: decimalPtr(decimal.RequireFromString("33.875")),
			Value: decimalPtr(decimal.RequireFromString("3387.50")), AsOf: asOf, Confidence: 0.98,
		}},
		Statement: &ingestion.StatementMetadata{
			AccountType: "brokerage", Currency: "USD", PageCount: 1, ProcessedPages: 1,
			Pages:   []ingestion.StatementPage{{Page: 1, Complete: true}},
			Summary: ingestion.StatementSummary{Opening: "0.00", Closing: "0.00"},
		},
	}
	doc := ingestion.Document{Filename: "old.pdf", MIME: "application/pdf", Data: []byte("%PDF-1.4 old preview")}
	preview, err := statementfile.Import(context.Background(), svc, service.ImportReview{}, userID, accountID, doc, ext, false, nil)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if len(preview.Positions) != 1 || !preview.Positions[0].Quantity.Equal(decimal.RequireFromString("33.875")) {
		t.Fatalf("positions = %+v, want old summed 33.875", preview.Positions)
	}
	if _, err := statementfile.Import(context.Background(), svc, service.ImportReview{Version: preview.Version}, userID, accountID, doc, ext, true, nil); err != nil {
		t.Fatalf("save: %v", err)
	}
	var obs model.AccountBalanceObservation
	if err := g.Where("account_id = ? AND report_kind = ?", accountID, "position").Order("id DESC").First(&obs).Error; err != nil {
		t.Fatalf("observation: %v", err)
	}
	if !obs.ObservedQuantity.Equal(decimal.RequireFromString("33.875")) {
		t.Errorf("saved quantity = %s, want 33.875", obs.ObservedQuantity)
	}
}

func decimalPtr(d decimal.Decimal) *decimal.Decimal { return &d }
