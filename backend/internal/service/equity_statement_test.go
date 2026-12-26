package service_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
	"github.com/gregwym/offbook/backend/internal/service/valuation"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

var eqSvcCols = [8]float64{30, 100, 250, 330, 410, 480, 550, 630}

type eqSvcLine struct {
	cells map[int]string
	x     float64
	text  string
}

func eqSvcHeader() []eqSvcLine {
	return []eqSvcLine{
		{cells: map[int]string{0: "Entry Date", 1: "Activity", 2: "Source", 3: "Cash", 4: "Number of", 5: "Share Price", 6: "Book Value", 7: "Market"}},
		{cells: map[int]string{4: "Shares", 7: "Value"}},
	}
}

func eqSvcPages(groups ...[]eqSvcLine) []ingestion.PDFPage {
	pages := make([]ingestion.PDFPage, 0, len(groups))
	for pi, lines := range groups {
		page := ingestion.PDFPage{Number: pi + 1, Width: 720, Height: 792}
		var texts []string
		y := 40.0
		for _, l := range lines {
			var words []ingestion.PDFWord
			var parts []string
			if l.cells != nil {
				for col := 0; col < 8; col++ {
					cell := l.cells[col]
					if cell == "" {
						continue
					}
					x := eqSvcCols[col]
					for _, w := range strings.Fields(cell) {
						words = append(words, ingestion.PDFWord{XMin: x, XMax: x + float64(len(w))*4.5, YMin: y, YMax: y + 10, Text: w})
						x += float64(len(w))*4.5 + 2
					}
					parts = append(parts, cell)
				}
			} else {
				x := l.x
				if x == 0 {
					x = 30
				}
				for _, w := range strings.Fields(l.text) {
					words = append(words, ingestion.PDFWord{XMin: x, XMax: x + float64(len(w))*4.5, YMin: y, YMax: y + 10, Text: w})
					x += float64(len(w))*4.5 + 2
				}
				parts = append(parts, l.text)
			}
			page.Lines = append(page.Lines, ingestion.PDFLine{Y: y, X: eqSvcCols[0], Text: strings.Join(parts, " "), Words: words})
			texts = append(texts, strings.Join(parts, " "))
			y += 12
		}
		page.Text = strings.Join(texts, "\n")
		pages = append(pages, page)
	}
	return pages
}

func eqSvcRow(cells map[int]string) eqSvcLine { return eqSvcLine{cells: cells} }

// eqSvcStatement builds a two-plan fictional Account Summary for 2025. With
// interest it adds one new cash row (a statement overlapping the first one).
func eqSvcStatement(withInterest bool) *ingestion.PDFAnalysis {
	periodEnd := "30-Sep-2025"
	if withInterest {
		periodEnd = "31-Dec-2025"
	}
	header := []eqSvcLine{
		{text: "Example Holder Account Summary"},
		{text: "Summary Period: 01-Jan-2025 to " + periodEnd},
		{text: "Account Number: XX-123456-78"},
		{text: "Company: ACME"},
		{text: "All currencies are in US Dollars unless specified."},
		{text: "Summary of Long Share Holding Account"},
	}
	cashClosing := "$10.00"
	activity := append([]eqSvcLine{{text: "Activity"}}, eqSvcHeader()...)
	activity = append(activity,
		eqSvcRow(map[int]string{0: "Stock: Cash - USD"}),
		eqSvcRow(map[int]string{0: "01-Jan-2025", 1: "Opening Value", 3: "$10.00", 7: "$10.00"}),
		eqSvcRow(map[int]string{0: "10-Mar-2025", 1: "Cash Transfer In", 2: "Participant", 3: "$90.00"}),
		eqSvcRow(map[int]string{0: "11-Mar-2025", 1: "Transfer out", 2: "Participant", 3: "$-90.00"}),
	)
	if withInterest {
		activity = append(activity, eqSvcRow(map[int]string{0: "15-Dec-2025", 1: "Interest", 2: "Participant", 3: "$20.00"}))
		cashClosing = "$30.00"
	}
	activity = append(activity,
		eqSvcRow(map[int]string{0: periodEnd, 1: "Closing Value", 3: cashClosing, 7: cashClosing}),
		eqSvcRow(map[int]string{0: "Stock: ACME - NYSE"}),
		eqSvcRow(map[int]string{0: "01-Jan-2025", 1: "Opening Value", 3: "$0.00", 4: "90.000000", 5: "$50.00", 6: "$4,500.00", 7: "$4,500.00"}),
		eqSvcRow(map[int]string{0: "10-Mar-2025", 1: "Dividend (Cash)", 2: "Participant", 3: "$100.00"}),
		eqSvcRow(map[int]string{0: "10-Mar-2025", 1: "IRS Nonresident Alien Withholding", 2: "Participant", 3: "$-10.00"}),
		eqSvcRow(map[int]string{0: "10-Mar-2025", 1: "Cash Transfer Out", 2: "Participant", 3: "$-90.00"}),
		eqSvcRow(map[int]string{0: "15-Jul-2025", 1: "Release (RB12345678)", 2: "Participant", 4: "30.000000", 7: "$1,800.00"}),
		eqSvcRow(map[int]string{0: periodEnd, 1: "Closing Value", 3: "$0.00", 4: "120.000000", 5: "$70.00", 6: "$8,400.00", 7: "$8,400.00"}),
		eqSvcRow(map[int]string{0: "Stock: ACME - NYSE"}),
		eqSvcRow(map[int]string{0: "01-Jan-2025", 1: "Opening Value", 3: "$0.00", 4: "20.000000", 5: "$50.00", 6: "$1,000.00", 7: "$1,000.00"}),
		eqSvcRow(map[int]string{0: "30-Jun-2025", 1: "ESPP Purchase", 2: "Participant", 4: "5.000000", 7: "$250.00"}),
		eqSvcRow(map[int]string{0: periodEnd, 1: "Closing Value", 3: "$0.00", 4: "25.000000", 5: "$70.00", 6: "$1,750.00", 7: "$1,750.00"}),
	)
	return &ingestion.PDFAnalysis{Pages: eqSvcPages(header, activity)}
}

func newEquityImportSvc(t *testing.T) (svc *service.TransactionService, uid, aid int64, g *gorm.DB, acmeID int64) {
	t.Helper()
	g = openTestDB(t)
	txRepo := repository.NewTransactionRepository(g)
	accRepo := repository.NewAccountRepository(g)
	catRepo := repository.NewCategoryRepository(g)
	assets := repository.NewAssetRepository(g)
	svc = service.NewTransactionService(txRepo, accRepo, catRepo).
		WithJobRepo(repository.NewIngestionJobRepository(g)).
		WithStatementPositions(g, assets)
	uid = seedTestUser(t, g)
	usd := testutil.LookupUSDAssetID(t, g)
	acc := &model.Account{
		UserID: uid, Name: "equity-" + time.Now().Format("150405.000000000"),
		InstitutionSlug: "fixture", AccountType: "investment", Currency: "USD",
		PrimaryQuoteAssetID: usd, IsActive: true,
	}
	if err := g.Create(acc).Error; err != nil {
		t.Fatalf("seed account: %v", err)
	}
	asset, err := assets.EnsureBySymbolKind(context.Background(), "ACME", "equity", "ACME")
	if err != nil {
		t.Fatalf("ensure ACME: %v", err)
	}
	// Cleanup runs LIFO, so register in reverse order of deletion: source
	// records, observations, positions, transactions, jobs, prices, asset,
	// then the account.
	t.Cleanup(func() { g.Unscoped().Delete(&model.Account{}, acc.ID) })
	t.Cleanup(func() { g.Unscoped().Where("account_id = ?", acc.ID).Delete(&model.HoldingVestingEvidence{}) })
	t.Cleanup(func() { g.Unscoped().Where("account_id = ?", acc.ID).Delete(&model.HoldingVestingAccount{}) })
	t.Cleanup(func() { g.Unscoped().Where("id = ?", asset.ID).Delete(&model.Asset{}) })
	t.Cleanup(func() { g.Where("asset_id = ?", asset.ID).Delete(&model.Price{}) })
	t.Cleanup(func() { g.Unscoped().Where("account_id = ?", acc.ID).Delete(&model.IngestionJob{}) })
	t.Cleanup(func() { g.Unscoped().Where("account_id = ?", acc.ID).Delete(&model.Transaction{}) })
	t.Cleanup(func() { g.Unscoped().Where("account_id = ?", acc.ID).Delete(&model.Position{}) })
	t.Cleanup(func() { g.Unscoped().Where("account_id = ?", acc.ID).Delete(&model.AccountBalanceObservation{}) })
	t.Cleanup(func() { g.Unscoped().Where("account_id = ?", acc.ID).Delete(&model.SourceRecord{}) })
	acmeID = asset.ID
	// Simulate a Plaid account holding 145 ACME and 10 USD with no statement flows:
	// its first snapshot wrote opening_balance anchors.
	seedOpening := func(assetID int64, amount string, at time.Time, desc string) {
		tx := &model.Transaction{
			UserID: uid, AccountID: acc.ID, AssetID: assetID, Kind: model.KindOpeningBalance,
			Amount: decimal.RequireFromString(amount), TransactionDate: at, Source: "system",
			Description: &desc, CausedByObservationID: nil,
		}
		if err := g.Create(tx).Error; err != nil {
			t.Fatalf("seed opening: %v", err)
		}
	}
	seedOpening(acmeID, "145", time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC), "Opening balance")
	seedOpening(usd, "10", time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC), "Opening balance")
	positions := repository.NewPositionRepository(g)
	for _, p := range []model.Position{
		{UserID: uid, AccountID: acc.ID, AssetID: acmeID, Quantity: decimal.NewFromInt(145)},
		{UserID: uid, AccountID: acc.ID, AssetID: usd, Quantity: decimal.NewFromInt(10)},
	} {
		if err := positions.Upsert(context.Background(), &p); err != nil {
			t.Fatalf("seed position: %v", err)
		}
	}
	return svc, uid, acc.ID, g, acmeID
}

func eqSvcStockLabel(pages *ingestion.PDFAnalysis, label string) {
	for pi := range pages.Pages {
		for li := range pages.Pages[pi].Lines {
			line := &pages.Pages[pi].Lines[li]
			if !strings.Contains(line.Text, "Stock: ACME") {
				continue
			}
			words := []ingestion.PDFWord{}
			x := eqSvcCols[0]
			for _, tok := range strings.Fields("Stock: " + label) {
				words = append(words, ingestion.PDFWord{XMin: x, XMax: x + float64(len(tok))*4.5, YMin: 40, YMax: 50, Text: tok})
				x += float64(len(tok))*4.5 + 2
			}
			line.Words = words
			line.Text = "Stock: " + label
		}
	}
}

func eqSvcDoc(pages *ingestion.PDFAnalysis, tag string) ingestion.Document {
	return ingestion.Document{
		Filename: "equity-" + tag + ".pdf", MIME: "application/pdf",
		Data: []byte("%PDF-1.4 synthetic equity " + tag), PDF: pages,
	}
}

func TestEquityStatementMatchesAccountHoldingByName(t *testing.T) {
	svc, uid, aid, g, acmeID := newEquityImportSvc(t)
	// The account's Plaid holding keeps ticker ACME; its name is the company
	// name the statement prints instead of the ticker.
	if err := g.Model(&model.Asset{}).Where("id = ?", acmeID).Update("display_name", "Example Holdings").Error; err != nil {
		t.Fatal(err)
	}
	pages := eqSvcStatement(false)
	eqSvcStockLabel(pages, "Example Holdings - NYSE")
	raw, problem := ingestion.ReadEquityStatement(pages)
	if problem != nil || len(raw.Positions) != 1 || raw.Positions[0].Symbol != "EXAMPLE-HOLDINGS" {
		t.Fatalf("raw local extraction = %+v problem=%v, want fallback symbol EXAMPLE-HOLDINGS", raw, problem)
	}
	view := eqSvcLocalJob(t, svc, uid, aid, eqSvcDoc(pages, "company-name"), false)
	if len(view.Preview.Assets) != 1 {
		t.Fatalf("asset previews = %+v, want one", view.Preview.Assets)
	}
	a := view.Preview.Assets[0]
	if a.Source != "EXAMPLE-HOLDINGS" || a.Symbol != "ACME" || a.Name != "Example Holdings" || !a.InAccount || a.NeedsConfirmation || a.AssetStatus != service.AssetExisting {
		t.Errorf("asset preview = %+v, want ACME matched in account", a)
	}
	if len(view.Preview.Positions) != 1 || view.Preview.Positions[0].Symbol != "ACME" || view.Preview.Positions[0].AssetStatus != service.AssetExisting {
		t.Errorf("position preview = %+v, want existing ACME", view.Preview.Positions)
	}
	for _, r := range view.Preview.Rows {
		if r.Symbol == "EXAMPLE-HOLDINGS" {
			t.Errorf("row kept raw company symbol: %+v", r)
		}
		if r.Symbol != "" && r.Symbol != "ACME" {
			t.Errorf("row symbol = %q, want ACME", r.Symbol)
		}
	}
	res := eqSvcCommit(t, svc, uid, view)
	if res.InsertedCount != 5 {
		t.Fatalf("commit inserted %d, want 5", res.InsertedCount)
	}
	if got := eqSvcFold(t, g, uid, aid, acmeID); !got.Equal(decimal.NewFromInt(145)) {
		t.Errorf("ACME fold = %s, want 145", got)
	}
	var extra int64
	if err := g.Model(&model.Asset{}).Where("symbol = ?", "EXAMPLE-HOLDINGS").Count(&extra).Error; err != nil || extra != 0 {
		t.Errorf("created %d duplicate EXAMPLE assets, err %v", extra, err)
	}
	var quoteID int64
	if err := g.Model(&model.Account{}).Where("id = ?", aid).Pluck("primary_quote_asset_id", &quoteID).Error; err != nil {
		t.Fatal(err)
	}
	var flowAssets []int64
	if err := g.Model(&model.Transaction{}).Where("account_id = ? AND kind = ?", aid, model.KindFlow).Pluck("asset_id", &flowAssets).Error; err != nil {
		t.Fatal(err)
	}
	for _, id := range flowAssets {
		if id != acmeID && id != quoteID {
			t.Errorf("flow booked to unexpected asset %d (ACME %d, cash %d)", id, acmeID, quoteID)
		}
	}
	var equityEntries int64
	if err := g.Model(&model.Transaction{}).Where("account_id = ? AND asset_id = ? AND kind <> ?", aid, acmeID, model.KindOpeningBalance).Count(&equityEntries).Error; err != nil || equityEntries != 2 {
		t.Errorf("equity entries on ACME = %d, err %v, want 2 (release, ESPP)", equityEntries, err)
	}
	// A repeat import of the same PDF is still the same document and adds 0.
	again := eqSvcLocalJob(t, svc, uid, aid, eqSvcDoc(pages, "company-name"), true)
	if again.Preview.NewCount != 0 {
		t.Errorf("repeat preview new = %d, want 0; rows=%+v", again.Preview.NewCount, again.Preview.Rows)
	}
}

func TestEquityStatementAssetNeedsConfirmation(t *testing.T) {
	svc, uid, aid, g, acmeID := newEquityImportSvc(t)
	pages := eqSvcStatement(false)
	eqSvcStockLabel(pages, "Example Holdings - NYSE")
	view := eqSvcLocalJob(t, svc, uid, aid, eqSvcDoc(pages, "unmatched"), false)
	if len(view.Preview.Assets) != 1 {
		t.Fatalf("asset previews = %+v, want one", view.Preview.Assets)
	}
	a := view.Preview.Assets[0]
	if a.Source != "EXAMPLE-HOLDINGS" || a.Symbol != "" || a.AssetStatus != service.AssetNew || a.InAccount || !a.NeedsConfirmation {
		t.Errorf("unmatched asset preview = %+v, want confirmation for EXAMPLE-HOLDINGS", a)
	}
	if len(view.Preview.AccountAssets) == 0 || view.Preview.AccountAssets[0].Symbol != "ACME" {
		t.Errorf("account asset choices = %+v, want ACME offered", view.Preview.AccountAssets)
	}
	// The owner changes the symbol to the ticker the account already holds.
	review := service.ImportReview{Symbols: map[string]string{"EXAMPLE-HOLDINGS": "ACME"}, Complete: true}
	revised := eqSvcRevisePreview(t, svc, uid, view, review)
	if len(revised.Assets) != 1 || revised.Assets[0].Symbol != "ACME" || !revised.Assets[0].InAccount || revised.Assets[0].NeedsConfirmation {
		t.Fatalf("revised assets = %+v, want ACME matched", revised.Assets)
	}
	if len(revised.Positions) != 1 || revised.Positions[0].Symbol != "ACME" {
		t.Fatalf("revised positions = %+v, want ACME", revised.Positions)
	}
	review.Version = revised.Version
	res, err := svc.Reviewing(review).CommitJob(context.Background(), uid, view.ID, nil)
	if err != nil {
		t.Fatalf("commit chosen symbol: %v", err)
	}
	if res.InsertedCount != 5 {
		t.Fatalf("commit inserted %d, want 5", res.InsertedCount)
	}
	if got := eqSvcFold(t, g, uid, aid, acmeID); !got.Equal(decimal.NewFromInt(145)) {
		t.Errorf("ACME fold = %s, want 145", got)
	}
	var extra int64
	if err := g.Model(&model.Asset{}).Where("symbol = ?", "EXAMPLE-HOLDINGS").Count(&extra).Error; err != nil || extra != 0 {
		t.Errorf("created %d EXAMPLE assets, err %v", extra, err)
	}
}

// A company name is not a ticker: "North Energy" must never land on another
// company whose ticker is NORTH.
func TestEquityStatementCompanyNameIsNotATicker(t *testing.T) {
	for _, tc := range []struct {
		label, heldName string
		want            service.ImportAssetPreview
	}{
		{"North Energy - NYSE", "North Energy Inc.", service.ImportAssetPreview{Source: "NORTH-ENERGY", Symbol: "NE", Name: "North Energy", AssetStatus: service.AssetExisting, InAccount: true}},
		{"North Energy - NYSE", "NE", service.ImportAssetPreview{Source: "NORTH-ENERGY", Symbol: "", Name: "North Energy", AssetStatus: service.AssetNew, NeedsConfirmation: true}},
		{"North Energy - NYSE", "North Energy Holdings", service.ImportAssetPreview{Source: "NORTH-ENERGY", Symbol: "", Name: "North Energy", AssetStatus: service.AssetNew, NeedsConfirmation: true}},
		{"North Energy (NE) - NYSE", "NE", service.ImportAssetPreview{Source: "NE", Symbol: "NE", Name: "North Energy", AssetStatus: service.AssetExisting, InAccount: true}},
		{"North Telecom (NE) - NYSE", "NE", service.ImportAssetPreview{Source: "NE", Symbol: "NE", Name: "North Telecom", AssetStatus: service.AssetExisting, InAccount: true}},
		// One word can be the ticker NORTH or the company North Inc.
		{"North - NYSE", "North Inc.", service.ImportAssetPreview{Source: "NORTH", Symbol: "NORTH", Name: "North", AssetStatus: service.AssetExisting, InAccount: true, NeedsConfirmation: true}},
	} {
		t.Run(tc.label+" held as "+tc.heldName, func(t *testing.T) {
			svc, uid, aid, g, neID := newEquityImportSvc(t)
			if err := g.Model(&model.Asset{}).Where("id = ?", neID).Updates(map[string]any{"symbol": "NE", "display_name": tc.heldName}).Error; err != nil {
				t.Fatal(err)
			}
			north, err := repository.NewAssetRepository(g).EnsureBySymbolKind(context.Background(), "NORTH", "equity", "North Telecom")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { g.Unscoped().Delete(&model.Asset{}, north.ID) })
			t.Cleanup(func() { g.Unscoped().Where("asset_id = ?", north.ID).Delete(&model.Position{}) })
			if err := repository.NewPositionRepository(g).Upsert(context.Background(), &model.Position{UserID: uid, AccountID: aid, AssetID: north.ID, Quantity: decimal.NewFromInt(7)}); err != nil {
				t.Fatal(err)
			}
			pages := eqSvcStatement(false)
			eqSvcStockLabel(pages, tc.label)
			view := eqSvcLocalJob(t, svc, uid, aid, eqSvcDoc(pages, "north"), false)
			if len(view.Preview.Assets) != 1 || view.Preview.Assets[0] != tc.want {
				t.Fatalf("assets = %+v, want %+v", view.Preview.Assets, tc.want)
			}
			if len(view.Preview.AccountAssets) != 2 {
				t.Errorf("choices = %+v, want both holdings", view.Preview.AccountAssets)
			}
			if tc.want.NeedsConfirmation {
				_, err := svc.Reviewing(service.ImportReview{Version: view.Preview.Version, Complete: true}).CommitJob(context.Background(), uid, view.ID, nil)
				if !errors.Is(err, service.ErrAssetUnconfirmed) {
					t.Errorf("import without a ticker: err = %v, want ErrAssetUnconfirmed", err)
				}
			} else {
				if got := view.Preview.Positions[0].Symbol; got != tc.want.Symbol {
					t.Errorf("holding goes to %s, want %s", got, tc.want.Symbol)
				}
				for _, r := range view.Preview.Rows {
					if r.Symbol != "" && r.Symbol != tc.want.Symbol {
						t.Errorf("row goes to %s, want %s", r.Symbol, tc.want.Symbol)
					}
				}
			}
			// Any match can be changed before the import.
			revised := eqSvcRevisePreview(t, svc, uid, view, service.ImportReview{Symbols: map[string]string{tc.want.Source: "NE"}, Complete: true})
			if a := revised.Assets[0]; a.Symbol != "NE" || !a.InAccount || a.NeedsConfirmation || revised.Positions[0].Symbol != "NE" {
				t.Errorf("after choosing NE: %+v, holding %+v", a, revised.Positions[0])
			}
		})
	}
}

// The asset the owner picked stays with the entries it was picked for: when the
// same file is read again and when a later statement repeats them. Undo asks
// again, as the first time.
func TestEquityStatementRereadKeepsChosenAsset(t *testing.T) {
	svc, uid, aid, g, acmeID := newEquityImportSvc(t)
	const source = "EXAMPLE-HOLDINGS"
	statement := func(later bool) *ingestion.PDFAnalysis {
		pages := eqSvcStatement(later)
		eqSvcStockLabel(pages, "Example Holdings - NYSE")
		return pages
	}
	confirm := func(view *service.ImportJobView, review service.ImportReview) *service.ImportResult {
		t.Helper()
		review.Complete = true
		review.Version = eqSvcRevisePreview(t, svc, uid, view, review).Version
		res, err := svc.Reviewing(review).CommitJob(context.Background(), uid, view.ID, nil)
		if err != nil {
			t.Fatalf("commit: %v", err)
		}
		return res
	}
	check := func(when string) {
		t.Helper()
		if got := eqSvcFold(t, g, uid, aid, acmeID); !got.Equal(decimal.NewFromInt(145)) {
			t.Errorf("%s: ACME = %s, want 145", when, got)
		}
		var extra int64
		if err := g.Model(&model.Asset{}).Where("symbol = ?", source).Count(&extra).Error; err != nil || extra != 0 {
			t.Errorf("%s: %d assets named %s, err %v", when, extra, source, err)
		}
	}

	first := eqSvcLocalJob(t, svc, uid, aid, eqSvcDoc(statement(false), "chosen"), false)
	if res := confirm(first, service.ImportReview{Symbols: map[string]string{source: "ACME"}}); res.InsertedCount != 5 {
		t.Fatalf("first import added %d, want 5", res.InsertedCount)
	}
	check("first import")

	again := eqSvcLocalJob(t, svc, uid, aid, eqSvcDoc(statement(false), "chosen"), true)
	if a := again.Preview.Assets[0]; a.Symbol != "ACME" || !a.Settled || a.NeedsConfirmation {
		t.Errorf("read again: asset = %+v, want ACME settled", a)
	}
	if again.Preview.NewCount != 0 || again.Preview.ErrorCount != 0 || again.Preview.Positions[0].Symbol != "ACME" {
		t.Errorf("read again: new=%d errors=%d holding=%s, want 0/0/ACME; rows=%+v", again.Preview.NewCount, again.Preview.ErrorCount, again.Preview.Positions[0].Symbol, again.Preview.Rows)
	}
	// Booked rows and the closing holding cannot part ways.
	if res := confirm(again, service.ImportReview{Symbols: map[string]string{source: source}}); res.InsertedCount != 0 || res.ErrorCount != 0 {
		t.Errorf("read again: added=%d errors=%d, want 0/0", res.InsertedCount, res.ErrorCount)
	}
	check("read again")

	later := eqSvcLocalJob(t, svc, uid, aid, eqSvcDoc(statement(true), "chosen-later"), false)
	if later.Preview.NewCount != 1 || later.Preview.DuplicateCount != 5 || later.Preview.Assets[0].Symbol != "ACME" {
		t.Errorf("later statement: new=%d dup=%d asset=%+v, want 1/5/ACME", later.Preview.NewCount, later.Preview.DuplicateCount, later.Preview.Assets[0])
	}
	confirm(later, service.ImportReview{})
	check("later statement")

	for _, id := range []int64{later.ID, again.ID, first.ID} {
		eqSvcUndo(t, svc, uid, id)
	}
	check("undo")
	fresh := eqSvcLocalJob(t, svc, uid, aid, eqSvcDoc(statement(false), "chosen"), false)
	if a := fresh.Preview.Assets[0]; a != first.Preview.Assets[0] {
		t.Errorf("after undo: asset = %+v, want the first question %+v", a, first.Preview.Assets[0])
	}
	if res := confirm(fresh, service.ImportReview{Symbols: map[string]string{source: "ACME"}}); res.InsertedCount != 5 {
		t.Errorf("import after undo added %d, want 5", res.InsertedCount)
	}
	check("import after undo")
}

// eqSvcReleases is a statement of one plan that names North Energy without a
// ticker. Each year it has a release of 10 shares on 15 July and, on that day, a
// dividend of $10 that is withheld in full.
func eqSvcReleases(from, to int) *ingestion.PDFAnalysis {
	header := []eqSvcLine{
		{text: "Example Holder Account Summary"},
		{text: fmt.Sprintf("Summary Period: 01-Jan-%d to 31-Dec-%d", from, to)},
		{text: "Account Number: XX-123456-78"},
		{text: "Company: North Energy"},
		{text: "All currencies are in US Dollars unless specified."},
		{text: "Summary of Long Share Holding Account"},
	}
	shares := func(year int) string { return fmt.Sprintf("%d.000000", 10*(year-2023)) }
	activity := append([]eqSvcLine{{text: "Activity"}}, eqSvcHeader()...)
	activity = append(activity,
		eqSvcRow(map[int]string{0: "Stock: North Energy - NYSE"}),
		eqSvcRow(map[int]string{0: fmt.Sprintf("01-Jan-%d", from), 1: "Opening Value", 3: "$0.00", 4: shares(from), 5: "$50.00", 6: "$500.00", 7: "$500.00"}),
	)
	for year := from; year <= to; year++ {
		activity = append(activity,
			eqSvcRow(map[int]string{0: fmt.Sprintf("15-Jul-%d", year), 1: "Dividend (Cash)", 2: "Participant", 3: "$10.00"}),
			eqSvcRow(map[int]string{0: fmt.Sprintf("15-Jul-%d", year), 1: "IRS Nonresident Alien Withholding", 2: "Participant", 3: "$-10.00"}),
			eqSvcRow(map[int]string{0: fmt.Sprintf("15-Jul-%d", year), 1: fmt.Sprintf("Release (RB%d)", year), 2: "Participant", 4: "10.000000", 7: "$600.00"}))
	}
	activity = append(activity,
		eqSvcRow(map[int]string{0: fmt.Sprintf("31-Dec-%d", to), 1: "Closing Value", 3: "$0.00", 4: shares(to + 1), 5: "$70.00", 6: "$700.00", 7: "$700.00"}),
	)
	return &ingestion.PDFAnalysis{Pages: eqSvcPages(header, activity)}
}

// The first statement can arrive before the account has the holding. The owner
// gives the ticker, so the holding that a sync adds later is the same asset, and
// overlapping statements never split it.
func TestEquityStatementOverlapAfterSyncKeepsOneHolding(t *testing.T) {
	svc, uid, aid, g, _ := newEquityImportSvc(t)
	ctx := context.Background()
	const source = "NORTH-ENERGY"
	clear := func() {
		for _, m := range []any{&model.SourceRecord{}, &model.AccountBalanceObservation{}, &model.Position{}, &model.Transaction{}} {
			g.Unscoped().Where("account_id = ?", aid).Delete(m)
		}
		g.Unscoped().Where("symbol IN ?", []string{source, "NE"}).Delete(&model.Asset{})
	}
	t.Cleanup(clear)
	clear() // a new account without holdings

	type entry struct {
		Symbol string
		N      int64
	}
	check := func(when, wantShares string, wantReleases int64) {
		t.Helper()
		var held []struct {
			Symbol   string
			Quantity decimal.Decimal
		}
		if err := g.Raw(`SELECT a.symbol, p.quantity FROM positions p JOIN assets a ON a.id = p.asset_id
			WHERE p.account_id = ? AND a.kind <> 'fiat' AND p.quantity <> 0 AND p.deleted_at IS NULL`, aid).Scan(&held).Error; err != nil {
			t.Fatal(err)
		}
		if len(held) != 1 || held[0].Symbol != "NE" || !held[0].Quantity.Equal(decimal.RequireFromString(wantShares)) {
			t.Errorf("%s: holdings = %+v, want one NE with %s", when, held, wantShares)
		}
		var booked []entry
		if err := g.Raw(`SELECT a.symbol, count(*) AS n FROM transactions t JOIN assets a ON a.id = t.asset_id
			WHERE t.account_id = ? AND t.kind = 'flow' AND a.kind <> 'fiat' AND t.deleted_at IS NULL GROUP BY a.symbol`, aid).Scan(&booked).Error; err != nil {
			t.Fatal(err)
		}
		if len(booked) != 1 || booked[0] != (entry{"NE", wantReleases}) {
			t.Errorf("%s: releases = %+v, want %d on NE", when, booked, wantReleases)
		}
	}

	early := eqSvcLocalJob(t, svc, uid, aid, eqSvcDoc(eqSvcReleases(2023, 2023), "2023"), false)
	if a := early.Preview.Assets[0]; a.Symbol != "" || !a.NeedsConfirmation {
		t.Fatalf("no holding yet: asset = %+v, want a question for the ticker", a)
	}
	if _, err := svc.Reviewing(service.ImportReview{Version: early.Preview.Version, Complete: true}).CommitJob(ctx, uid, early.ID, nil); !errors.Is(err, service.ErrAssetUnconfirmed) {
		t.Fatalf("import without a ticker: err = %v, want ErrAssetUnconfirmed", err)
	}
	var made int64
	if err := g.Model(&model.Asset{}).Where("symbol = ?", source).Count(&made).Error; err != nil || made != 0 {
		t.Fatalf("refused import made %d assets, err %v", made, err)
	}
	review := service.ImportReview{Symbols: map[string]string{source: "ne"}, Complete: true}
	chosen := eqSvcRevisePreview(t, svc, uid, early, review)
	if a := chosen.Assets[0]; a.Symbol != "NE" || a.NeedsConfirmation {
		t.Fatalf("after giving the ticker: %+v, want NE", a)
	}
	review.Version = chosen.Version
	if res, err := svc.Reviewing(review).CommitJob(ctx, uid, early.ID, nil); err != nil || res.InsertedCount != 3 {
		t.Fatalf("first import: %+v err=%v, want 3 rows", res, err)
	}
	check("first import", "10", 1)

	// The sync finds the asset by its ticker and reports today's 20 shares.
	ne, err := repository.NewAssetRepository(g).EnsureBySymbolKind(ctx, "NE", "equity", "North Energy Inc.")
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)
	if _, err := service.ReconcilePosition(ctx, repository.NewTransactionRepository(g), repository.NewBalanceObservationRepository(g), uid, aid, ne.ID, decimal.NewFromInt(20), at, "plaid", at); err != nil {
		t.Fatal(err)
	}
	if err := service.RefreshBalance(ctx, g, uid, aid, ne.ID); err != nil {
		t.Fatal(err)
	}

	overlap := eqSvcLocalJob(t, svc, uid, aid, eqSvcDoc(eqSvcReleases(2023, 2024), "overlap"), false)
	if a := overlap.Preview.Assets[0]; a.Symbol != "NE" || !a.InAccount || a.NeedsConfirmation || overlap.Preview.DuplicateCount != 3 {
		t.Errorf("overlap: asset = %+v dup=%d, want NE and 3; rows=%+v", a, overlap.Preview.DuplicateCount, overlap.Preview.Rows)
	}
	if res := eqSvcCommit(t, svc, uid, overlap); res.InsertedCount != 3 {
		t.Errorf("overlap added %d, want 3; rows=%+v", res.InsertedCount, res.Rows)
	}
	check("overlap", "20", 2)

	again := eqSvcLocalJob(t, svc, uid, aid, eqSvcDoc(eqSvcReleases(2023, 2024), "overlap"), true)
	if res := eqSvcCommit(t, svc, uid, again); res.InsertedCount != 0 || res.ErrorCount != 0 {
		t.Errorf("read again: added=%d errors=%d, want 0/0", res.InsertedCount, res.ErrorCount)
	}
	check("read again", "20", 2)

	// A period that repeats nothing goes to the same holding, and can be changed.
	next := eqSvcLocalJob(t, svc, uid, aid, eqSvcDoc(eqSvcReleases(2025, 2025), "2025"), false)
	if a := next.Preview.Assets[0]; a.Symbol != "NE" || !a.InAccount || a.Settled || a.NeedsConfirmation {
		t.Errorf("another period: asset = %+v, want NE open to change", a)
	}
}

func eqSvcFold(t *testing.T, g *gorm.DB, uid, aid, asset int64) decimal.Decimal {
	t.Helper()
	q, err := repository.NewTransactionRepository(g).FoldQuantity(context.Background(), uid, aid, asset)
	if err != nil {
		t.Fatalf("fold: %v", err)
	}
	return q
}

func eqSvcPositionRow(t *testing.T, g *gorm.DB, aid, asset int64) decimal.Decimal {
	t.Helper()
	var p model.Position
	if err := g.Where("account_id = ? AND asset_id = ? AND deleted_at IS NULL", aid, asset).Take(&p).Error; err != nil {
		t.Fatalf("position row: %v", err)
	}
	return p.Quantity
}

func eqSvcLocalJob(t *testing.T, svc *service.TransactionService, uid, aid int64, doc ingestion.Document, allowDuplicate bool) *service.ImportJobView {
	t.Helper()
	view, ok, err := svc.StartLocalStatementExtraction(context.Background(), uid, aid, doc, allowDuplicate, false)
	if err != nil || !ok || view == nil || view.Preview == nil {
		t.Fatalf("local extraction ok=%v err=%v view=%+v", ok, err, view)
	}
	return view
}

func eqSvcCommit(t *testing.T, svc *service.TransactionService, uid int64, view *service.ImportJobView) *service.ImportResult {
	t.Helper()
	ctx := context.Background()
	// Existing opening evidence older than the account's current opening asks
	// the owner to confirm the whole period, as any statement import does.
	revised, err := svc.Reviewing(service.ImportReview{Version: view.Preview.Version, Complete: true, Preview: true}).CommitJob(ctx, uid, view.ID, nil)
	if err != nil {
		t.Fatalf("confirm local preview: %v", err)
	}
	res, err := svc.Reviewing(service.ImportReview{Version: revised.Version, Complete: true}).CommitJob(ctx, uid, view.ID, nil)
	if err != nil {
		t.Fatalf("commit local preview: %v", err)
	}
	return res
}

func eqSvcUndo(t *testing.T, svc *service.TransactionService, uid, jobID int64) {
	t.Helper()
	ctx := context.Background()
	look, err := svc.Reviewing(service.ImportReview{Preview: true}).UndoImport(ctx, uid, jobID)
	if err != nil {
		t.Fatalf("undo preview %d: %v", jobID, err)
	}
	if _, err := svc.Reviewing(service.ImportReview{Version: look.Version}).UndoImport(ctx, uid, jobID); err != nil {
		t.Fatalf("undo %d: %v", jobID, err)
	}
}

func eqSvcRevisePreview(t *testing.T, svc *service.TransactionService, uid int64, view *service.ImportJobView, review service.ImportReview) *service.ImportResult {
	t.Helper()
	review.Preview = true
	review.Version = view.Preview.Version
	res, err := svc.Reviewing(review).CommitJob(context.Background(), uid, view.ID, nil)
	if err != nil {
		t.Fatalf("revise local preview: %v", err)
	}
	return res
}

func eqSvcAddLines(page *ingestion.PDFPage, texts ...string) {
	y := 40.0
	if len(page.Lines) > 0 {
		y = page.Lines[len(page.Lines)-1].Y + 12
	}
	for _, text := range texts {
		var words []ingestion.PDFWord
		x := 36.0
		for _, w := range strings.Fields(text) {
			words = append(words, ingestion.PDFWord{XMin: x, XMax: x + float64(len(w))*4.5, YMin: y, YMax: y + 10, Text: w})
			x += float64(len(w))*4.5 + 2
		}
		page.Lines = append(page.Lines, ingestion.PDFLine{Y: y, X: 36, Text: text, Words: words})
		page.Text += "\n" + text
		y += 12
	}
}

func eqSvcWithVesting(pages *ingestion.PDFAnalysis, outstanding string, options bool) *ingestion.PDFAnalysis {
	lines := []string{
		"Summary of Share Units (RSU)",
		"Grant Name Market Price At Time Of Total Share Units Share Units Distributed Share Units Forfeited Share Units Outstanding",
		"Grant Accumulated",
		"2031-1-RSU-1 $10.00 200 50 0 " + outstanding,
		"200 50 0 " + outstanding,
	}
	if options {
		lines = append(lines,
			"Summary of Non-Qualified Options",
			"Grant Name Grant Price Options Granted Options Exercised Options Outstanding",
			"2031-1 $40.00 1,000 900 100",
		)
	}
	eqSvcAddLines(&pages.Pages[0], lines...)
	return pages
}

// eqSvcFlatVestingStatement prints one holding of 145 vested shares and the
// given outstanding units, with no share movements in the period.
func eqSvcFlatVestingStatement(outstanding string) *ingestion.PDFAnalysis {
	header := []eqSvcLine{
		{text: "Example Holder Account Summary"},
		{text: "Summary Period: 01-Jan-2025 to 30-Sep-2025"},
		{text: "Account Number: XX-123456-78"},
		{text: "Company: ACME"},
		{text: "All currencies are in US Dollars unless specified."},
		{text: "Summary of Long Share Holding Account"},
	}
	activity := append([]eqSvcLine{{text: "Activity"}}, eqSvcHeader()...)
	activity = append(activity,
		eqSvcRow(map[int]string{0: "Stock: Cash - USD"}),
		eqSvcRow(map[int]string{0: "01-Jan-2025", 1: "Opening Value", 3: "$0.00", 7: "$0.00"}),
		eqSvcRow(map[int]string{0: "30-Sep-2025", 1: "Closing Value", 3: "$0.00", 7: "$0.00"}),
		eqSvcRow(map[int]string{0: "Stock: ACME - NYSE"}),
		eqSvcRow(map[int]string{0: "01-Jan-2025", 1: "Opening Value", 3: "$0.00", 4: "145.000000", 5: "$60.00", 6: "$8,700.00", 7: "$8,700.00"}),
		eqSvcRow(map[int]string{0: "10-Mar-2025", 1: "Dividend (Cash)", 2: "Participant", 3: "$10.00"}),
		eqSvcRow(map[int]string{0: "10-Mar-2025", 1: "IRS Nonresident Alien Withholding", 2: "Participant", 3: "$-10.00"}),
		eqSvcRow(map[int]string{0: "30-Sep-2025", 1: "Closing Value", 3: "$0.00", 4: "145.000000", 5: "$60.00", 6: "$8,700.00", 7: "$8,700.00"}),
	)
	pages := &ingestion.PDFAnalysis{Pages: eqSvcPages(header, activity)}
	return eqSvcWithVesting(pages, outstanding, false)
}

func eqSvcStatementEvidence(t *testing.T, g *gorm.DB, aid int64) []model.HoldingVestingEvidence {
	t.Helper()
	var rows []model.HoldingVestingEvidence
	if err := g.Where("account_id = ? AND source = ?", aid, model.VestingSourceStatement).Order("as_of, id").Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	return rows
}

func eqSvcDetail(t *testing.T, g *gorm.DB) (*service.AccountService, *service.DashboardService, int64) {
	t.Helper()
	accounts := repository.NewAccountRepository(g)
	assets := repository.NewAssetRepository(g)
	current := repository.NewCurrentPositionRepository(g)
	val := valuation.NewService(current, repository.NewPriceRepository(g), assets, accounts)
	detail := service.NewAccountService(g, accounts, assets, current).WithValuation(val)
	dash := service.NewDashboardService(repository.NewDashboardRepository(g), val)
	return detail, dash, testutil.LookupUSDAssetID(t, g)
}

func TestEquityStatementImport(t *testing.T) {
	svc, uid, aid, g, acmeID := newEquityImportSvc(t)
	usdID := testutil.LookupUSDAssetID(t, g)
	ctx := context.Background()

	firstStudio := eqSvcStatement(false)
	first := eqSvcLocalJob(t, svc, uid, aid, eqSvcDoc(firstStudio, "first"), false)
	if first.Status != "extracted" || first.Preview == nil {
		t.Fatalf("first local job = %+v", first)
	}
	if len(first.Preview.Positions) != 1 || first.Preview.Positions[0].Symbol != "ACME" {
		t.Fatalf("preview positions = %+v", first.Preview.Positions)
	}
	revised, err := svc.Reviewing(service.ImportReview{Version: first.Preview.Version, Complete: true, Preview: true}).CommitJob(ctx, uid, first.ID, nil)
	if err != nil {
		t.Fatalf("revise preview: %v", err)
	}
	if revised.NewCount != 5 {
		t.Fatalf("confirmed preview new = %d, want 5; rows=%+v", revised.NewCount, revised.Rows)
	}
	res := eqSvcCommit(t, svc, uid, first)
	if res.InsertedCount != 5 {
		t.Fatalf("first commit inserted %d, want 5", res.InsertedCount)
	}
	// The Plaid holding of 145 does not double: the opening moves down by the
	// retired shares and the ledger fold stays 145 after the 30 + 5 transfer-ins.
	if got := eqSvcFold(t, g, uid, aid, acmeID); !got.Equal(decimal.NewFromInt(145)) {
		t.Errorf("ACME fold after import = %s, want 145", got)
	}
	if got := eqSvcPositionRow(t, g, aid, acmeID); !got.Equal(decimal.NewFromInt(145)) {
		t.Errorf("ACME position after import = %s, want 145", got)
	}
	if got := eqSvcFold(t, g, uid, aid, usdID); !got.Equal(decimal.NewFromInt(10)) {
		t.Errorf("USD fold after import = %s, want 10", got)
	}
	if got := eqSvcPositionRow(t, g, aid, acmeID); !got.Equal(decimal.NewFromInt(145)) {
		t.Errorf("position doubled to %s", got)
	}
	var flows int64
	if err := g.Model(&model.Transaction{}).Where("account_id = ? AND kind = ?", aid, model.KindFlow).Count(&flows).Error; err != nil || flows != 5 {
		t.Errorf("flow rows = %d, err %v, want 5", flows, err)
	}

	// Importing the same file again adds no rows (with duplicate confirmation).
	again := eqSvcLocalJob(t, svc, uid, aid, eqSvcDoc(eqSvcStatement(false), "first"), true)
	if again.Preview.NewCount != 0 || again.Preview.InsertedCount != 0 {
		t.Errorf("repeat preview new=%d, want 0; rows=%+v", again.Preview.NewCount, again.Preview.Rows)
	}
	againRes := eqSvcCommit(t, svc, uid, again)
	if againRes.InsertedCount != 0 {
		t.Errorf("repeat commit inserted %d, want 0", againRes.InsertedCount)
	}
	if got := eqSvcFold(t, g, uid, aid, acmeID); !got.Equal(decimal.NewFromInt(145)) {
		t.Errorf("ACME fold after repeat = %s, want 145", got)
	}

	// Overlapping period: only the new Interest row is added.
	overlap := eqSvcLocalJob(t, svc, uid, aid, eqSvcDoc(eqSvcStatement(true), "overlap"), false)
	if overlap.Preview.NewCount != 1 || overlap.Preview.DuplicateCount != 5 {
		t.Errorf("overlap preview new=%d dup=%d, want 1/5; rows=%+v", overlap.Preview.NewCount, overlap.Preview.DuplicateCount, overlap.Preview.Rows)
	}
	overlapRes := eqSvcCommit(t, svc, uid, overlap)
	if overlapRes.InsertedCount != 1 {
		t.Errorf("overlap commit inserted %d, want 1", overlapRes.InsertedCount)
	}
	if got := eqSvcFold(t, g, uid, aid, usdID); !got.Equal(decimal.NewFromInt(30)) {
		t.Errorf("USD fold after overlap = %s, want 30", got)
	}

	// Undo the imports newest first: the account returns to its pre-import
	// Plaid holding with no flow rows.
	eqSvcUndo(t, svc, uid, again.ID)
	eqSvcUndo(t, svc, uid, overlap.ID)
	if got := eqSvcFold(t, g, uid, aid, usdID); !got.Equal(decimal.NewFromInt(10)) {
		t.Errorf("USD fold after undo overlap = %s, want 10", got)
	}
	eqSvcUndo(t, svc, uid, first.ID)
	if got := eqSvcFold(t, g, uid, aid, acmeID); !got.Equal(decimal.NewFromInt(145)) {
		t.Errorf("ACME fold after undo = %s, want 145", got)
	}
	if err := g.Model(&model.Transaction{}).Where("account_id = ? AND kind = ?", aid, model.KindFlow).Count(&flows).Error; err != nil || flows != 0 {
		t.Errorf("flow rows after undo = %d, err %v, want 0", flows, err)
	}
}

func TestEquityStatementFallsBack(t *testing.T) {
	svc, uid, aid, g, _ := newEquityImportSvc(t)
	ctx := context.Background()
	now := time.Now()

	// One changed share quantity makes the section fail its opening + activity =
	// closing check. Once the owner chose AI for it, the local reader steps
	// aside: no local extraction, no error, and nothing written.
	broken := eqSvcStatement(false)
	for i := range broken.Pages[1].Lines {
		line := &broken.Pages[1].Lines[i]
		if strings.Contains(line.Text, "Release (RB12345678)") {
			for j := range line.Words {
				if line.Words[j].Text == "30.000000" {
					line.Words[j].Text = "31.000000"
				}
			}
		}
	}
	doc := eqSvcDoc(broken, "broken")
	if view, ok, err := svc.StartLocalStatementExtraction(ctx, uid, aid, doc, false, true); ok || err != nil || view != nil {
		t.Fatalf("broken section local path ok=%v err=%v view=%+v, want the AI path", ok, err, view)
	}
	var jobs int64
	if err := g.Model(&model.IngestionJob{}).Where("account_id = ?", aid).Count(&jobs).Error; err != nil || jobs != 0 {
		t.Errorf("fallback created %d jobs before AI, want 0", jobs)
	}
	var rows int64
	if err := g.Model(&model.Transaction{}).Where("account_id = ? AND kind = ?", aid, model.KindFlow).Count(&rows).Error; err != nil || rows != 0 {
		t.Errorf("fallback wrote %d flow rows before AI, want 0", rows)
	}

	// So it does for a Statement of Account without Activity tables.
	statement := eqSvcPages([]eqSvcLine{
		{text: "Example Holder Statement of Account"},
		{text: "Statement Period: 01-Mar-2031 to 31-Aug-2031"},
		{text: "Account Number: CS-123456-01"},
		{text: "Company: Example Corp."},
		{text: "Summary of Share Units (RSU)"},
		{text: "Share Units (RSU) 150 50 0 100"},
	})
	if view, ok, err := svc.StartLocalStatementExtraction(ctx, uid, aid, eqSvcDoc(&ingestion.PDFAnalysis{Pages: statement}, "other"), false, true); ok || err != nil || view != nil {
		t.Fatalf("other layout local path ok=%v err=%v view=%+v, want the AI path", ok, err, view)
	}

	// The existing AI path still runs with its fake extractor and stages the
	// preview without writing anything until commit.
	aiDoc := ingestion.Document{Filename: "stmt.pdf", MIME: "application/pdf", Data: []byte("%PDF-1.4 synthetic ai")}
	job, created, err := svc.StartStatementExtraction(ctx, uid, aid, 0, aiDoc, &now, "cfg-v1", false)
	if err != nil || !created || job.Status != "processing" {
		t.Fatalf("AI job start: job=%+v created=%v err=%v", job, created, err)
	}
	ext := &ingestion.Extraction{Source: "pdf", Rows: []ingestion.ParsedRow{
		ingestion.NewRow(1, "2026-05-15", "-4.50", "Coffee", 0.95),
	}}
	ex := &fakeExtractor{ext: ext}
	if _, err := svc.CompleteExtraction(ctx, uid, job.ID, aiDoc, ex); err != nil {
		t.Fatalf("AI complete: %v", err)
	}
	if ex.calls != 1 {
		t.Errorf("AI extractor calls = %d, want 1", ex.calls)
	}
	if err := g.Model(&model.Transaction{}).Where("account_id = ? AND kind = ?", aid, model.KindFlow).Count(&rows).Error; err != nil || rows != 0 {
		t.Errorf("AI preview wrote %d flow rows, want 0", rows)
	}
	staged, err := svc.GetImportJob(ctx, uid, job.ID)
	if err != nil || staged.Preview == nil || staged.Preview.NewCount != 1 {
		t.Fatalf("staged AI preview = %+v, %v", staged, err)
	}

	// A foreign user still cannot stage a local statement into an account they
	// do not own.
	other := seedTestUser(t, g)
	if _, _, err := svc.StartLocalStatementExtraction(ctx, other, aid, eqSvcDoc(eqSvcStatement(false), "foreign"), false, false); !errors.Is(err, service.ErrAccountNotFound) {
		t.Errorf("foreign local import err = %v, want ErrAccountNotFound", err)
	}
}

func eqSvcPrice(t *testing.T, g *gorm.DB, assetID, quoteID int64, day time.Time, price string) {
	t.Helper()
	if err := g.Create(&model.Price{AssetID: assetID, QuoteAssetID: quoteID, AsOf: day, Price: decimal.RequireFromString(price), Source: "manual"}).Error; err != nil {
		t.Fatalf("seed price %s %s: %v", day.Format(time.DateOnly), price, err)
	}
}

func eqSvcNewDashboard(t *testing.T, g *gorm.DB, uid int64) *service.DashboardService {
	t.Helper()
	return service.NewDashboardService(
		repository.NewDashboardRepository(g),
		valuation.NewService(
			repository.NewPositionRepository(g),
			repository.NewPriceRepository(g),
			repository.NewAssetRepository(g),
			repository.NewAccountRepository(g),
		),
	)
}

func eqSvcHoldingGain(t *testing.T, svc *service.DashboardService, uid, assetID int64, from, to time.Time) (decimal.Decimal, decimal.Decimal) {
	t.Helper()
	r, err := svc.Portfolio(context.Background(), repository.PersonalBook(uid), service.PortfolioQuery{
		Span: service.Span{From: from, To: to},
	})
	if err != nil {
		t.Fatalf("Portfolio %s..%s: %v", from.Format(time.DateOnly), to.Format(time.DateOnly), err)
	}
	for _, h := range r.Holdings {
		if h.AssetID == assetID {
			return h.Gain.Total, r.Gain.Total
		}
	}
	t.Fatalf("holding %d not in portfolio: %+v", assetID, r.Holdings)
	return decimal.Zero, decimal.Zero
}

func TestEquityStatementImport_TransferInNotIncome(t *testing.T) {
	svc, uid, aid, g, acmeID := newEquityImportSvc(t)
	usdID := testutil.LookupUSDAssetID(t, g)
	day := func(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }
	// Prices: release (15-Jul) and ESPP (30-Jun) days match the day before;
	// each rises the next day.
	for _, p := range []struct {
		day   time.Time
		price string
	}{
		{day(2025, 6, 29), "50"}, {day(2025, 6, 30), "50"}, {day(2025, 7, 1), "55"},
		{day(2025, 7, 14), "60"}, {day(2025, 7, 15), "60"}, {day(2025, 7, 16), "70"},
	} {
		eqSvcPrice(t, g, acmeID, usdID, p.day, p.price)
	}
	view := eqSvcLocalJob(t, svc, uid, aid, eqSvcDoc(eqSvcStatement(false), "income"), false)
	eqSvcCommit(t, svc, uid, view)

	dash := eqSvcNewDashboard(t, g, uid)
	// On release day a transfer-in at market value earns nothing.
	if gain, total := eqSvcHoldingGain(t, dash, uid, acmeID, day(2025, 7, 15), day(2025, 7, 16)); !gain.IsZero() || !total.IsZero() {
		t.Errorf("release day gain = %s total=%s, want 0", gain, total)
	}
	// The next day's price rise is a gain.
	if gain, _ := eqSvcHoldingGain(t, dash, uid, acmeID, day(2025, 7, 16), day(2025, 7, 17)); !gain.IsPositive() {
		t.Errorf("day after release gain = %s, want positive", gain)
	}
	// ESPP purchase on payroll is also a transfer-in, not income that day.
	if gain, total := eqSvcHoldingGain(t, dash, uid, acmeID, day(2025, 6, 30), day(2025, 7, 1)); !gain.IsZero() || !total.IsZero() {
		t.Errorf("ESPP day gain = %s total=%s, want 0", gain, total)
	}
	if gain, _ := eqSvcHoldingGain(t, dash, uid, acmeID, day(2025, 7, 1), day(2025, 7, 2)); !gain.IsPositive() {
		t.Errorf("day after ESPP gain = %s, want positive", gain)
	}
	// Nor does the cash flow report see income, and nothing waits for a category.
	steps, err := dash.CashFlow(t.Context(), repository.PersonalBook(uid), service.Span{From: day(2025, 6, 30), To: day(2025, 7, 16), Every: "day"})
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range steps {
		if step.Inflow != "0" || step.Outflow != "0" {
			t.Errorf("cash flow = %+v, want none", step)
		}
	}
	var entries []model.Transaction
	if err := g.Where("account_id = ? AND asset_id = ? AND kind = ?", aid, acmeID, model.KindFlow).Find(&entries).Error; err != nil {
		t.Fatal(err)
	}
	if len(entries) == 0 {
		t.Fatal("no share entries")
	}
	for _, entry := range entries {
		if entry.Unsettled() {
			t.Errorf("%s waits for a category", *entry.Description)
		}
	}
}

func TestEquityStatementUpgradeSupersedesAIPreview(t *testing.T) {
	svc, uid, aid, g, acmeID := newEquityImportSvc(t)
	ctx := context.Background()
	doc := eqSvcDoc(eqSvcStatement(false), "upgrade-same-pdf")
	now := time.Now()

	// Before the upgrade the AI extractor read this PDF and left a preview
	// with a rejected row; the owner never confirmed it.
	job, created, err := svc.StartStatementExtraction(ctx, uid, aid, 0, doc, &now, "cfg-v1", false)
	if err != nil || !created {
		t.Fatalf("old AI start: created=%v err=%v", created, err)
	}
	bad := ingestion.ParsedRow{
		Line: 2, Date: time.Date(2025, 3, 10, 0, 0, 0, 0, time.UTC),
		Amount: decimal.RequireFromString("4.50"), Description: "Bad row", Err: "Specify buy, sell, transfer, reward or position for asset units",
	}
	ai := &fakeExtractor{ext: &ingestion.Extraction{Source: "pdf", Rows: []ingestion.ParsedRow{
		ingestion.NewRow(1, "2025-03-10", "100.00", "Dividend (Cash)", 0.9), bad,
	}}}
	if _, err := svc.CompleteExtraction(ctx, uid, job.ID, doc, ai); err != nil {
		t.Fatalf("old AI complete: %v", err)
	}
	if ai.calls != 1 {
		t.Fatalf("old AI calls = %d, want 1", ai.calls)
	}

	// After the upgrade the same PDF is read locally, not resumed as the old
	// AI preview, and no model is called.
	local := eqSvcLocalJob(t, svc, uid, aid, doc, false)
	if local.ID == job.ID {
		t.Fatalf("local upload resumed the old AI job %d instead of reading locally", job.ID)
	}
	if local.Status != "extracted" || local.Preview == nil || local.Preview.ErrorCount != 0 {
		t.Fatalf("local preview = %+v", local.Preview)
	}
	revised := eqSvcRevisePreview(t, svc, uid, local, service.ImportReview{Complete: true})
	if revised.NewCount != 5 || revised.ErrorCount != 0 || len(revised.Rows) != 9 {
		t.Fatalf("revised local preview = %+v", revised)
	}
	if ai.calls != 1 {
		t.Errorf("model calls after local re-upload = %d, want still 1", ai.calls)
	}
	old, err := svc.GetImportJob(ctx, uid, job.ID)
	if err != nil || old.Status != "failed" || old.ErrorCode != "superseded" || old.Preview != nil {
		t.Fatalf("old AI preview after replacement = %+v, err=%v", old, err)
	}
	active, err := svc.ListActiveImportJobs(ctx, uid, aid)
	if err != nil || len(active) != 1 || active[0].ID != local.ID {
		t.Fatalf("active jobs = %+v, err=%v, want only local %d", active, err, local.ID)
	}
	res := eqSvcCommit(t, svc, uid, local)
	if res.InsertedCount != 5 {
		t.Errorf("local commit inserted %d, want 5", res.InsertedCount)
	}
	if got := eqSvcFold(t, g, uid, aid, acmeID); !got.Equal(decimal.NewFromInt(145)) {
		t.Errorf("ACME fold = %s, want 145", got)
	}
}

func eqSvcRowSignature(rows []service.ImportRowResult) []string {
	var out []string
	for _, r := range rows {
		if r.Status != service.ImportNew {
			continue
		}
		out = append(out, fmt.Sprintf("%s|%s|%s|%s|%s|%s", r.Date.Format("2006-01-02"), r.Activity, r.Symbol, r.Amount, r.Description, r.Status))
	}
	return out
}

func TestEquityStatementImport_UndoReimportAfterPlaidSync(t *testing.T) {
	for _, syncWhen := range []string{"before undo", "after undo"} {
		t.Run(syncWhen, func(t *testing.T) {
			svc, uid, aid, g, acmeID := newEquityImportSvc(t)
			usdID := testutil.LookupUSDAssetID(t, g)
			ctx := context.Background()
			pages := eqSvcStatement(false)

			first := eqSvcLocalJob(t, svc, uid, aid, eqSvcDoc(pages, "undo-reimport"), false)
			firstRes := eqSvcCommit(t, svc, uid, first)
			if firstRes.InsertedCount != 5 {
				t.Fatalf("first inserted %d, want 5", firstRes.InsertedCount)
			}
			wantRows := eqSvcRowSignature(firstRes.Rows)

			plaidSync := func() {
				at := time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)
				txRepo := repository.NewTransactionRepository(g)
				obsRepo := repository.NewBalanceObservationRepository(g)
				posRepo := repository.NewPositionRepository(g)
				for _, report := range []struct {
					asset int64
					qty   decimal.Decimal
				}{{acmeID, decimal.NewFromInt(145)}, {usdID, decimal.NewFromInt(10)}} {
					rec, err := service.ReconcilePosition(ctx, txRepo, obsRepo, uid, aid, report.asset, report.qty, at, "plaid", at)
					if err != nil {
						t.Fatalf("plaid reconcile %d: %v", report.asset, err)
					}
					if rec != nil {
						t.Fatalf("plaid sync added an opening transaction for asset %d after import: %+v", report.asset, rec)
					}
					fold, err := txRepo.FoldQuantity(ctx, uid, aid, report.asset)
					if err != nil {
						t.Fatal(err)
					}
					if err := posRepo.Upsert(ctx, &model.Position{UserID: uid, AccountID: aid, AssetID: report.asset, Quantity: fold}); err != nil {
						t.Fatalf("plaid position update: %v", err)
					}
				}
			}

			if syncWhen == "before undo" {
				plaidSync()
				if got := eqSvcFold(t, g, uid, aid, acmeID); !got.Equal(decimal.NewFromInt(145)) {
					t.Fatalf("ACME fold after sync before undo = %s, want 145", got)
				}
			}
			eqSvcUndo(t, svc, uid, first.ID)
			if got := eqSvcFold(t, g, uid, aid, acmeID); !got.Equal(decimal.NewFromInt(145)) {
				t.Fatalf("ACME fold after undo = %s, want 145", got)
			}
			if syncWhen == "after undo" {
				plaidSync()
			}
			// The Plaid sync may have refreshed the position row; re-importing
			// the same PDF must give the same rows and not double the holding.
			again := eqSvcLocalJob(t, svc, uid, aid, eqSvcDoc(pages, "undo-reimport"), false)
			revised := eqSvcRevisePreview(t, svc, uid, again, service.ImportReview{Complete: true})
			if revised.NewCount != 5 || revised.DuplicateCount != 0 || revised.ErrorCount != 0 {
				t.Fatalf("re-import preview new=%d dup=%d err=%d, want 5/0/0; rows=%+v", revised.NewCount, revised.DuplicateCount, revised.ErrorCount, revised.Rows)
			}
			againRes := eqSvcCommit(t, svc, uid, again)
			if againRes.InsertedCount != 5 {
				t.Fatalf("re-import inserted %d, want 5", againRes.InsertedCount)
			}
			if got := eqSvcRowSignature(againRes.Rows); strings.Join(got, "\n") != strings.Join(wantRows, "\n") {
				t.Errorf("re-import rows differ from first:\n got %v\nwant %v", got, wantRows)
			}
			if got := eqSvcFold(t, g, uid, aid, acmeID); !got.Equal(decimal.NewFromInt(145)) {
				t.Errorf("ACME fold after re-import = %s, want 145 (not doubled)", got)
			}
			if got := eqSvcPositionRow(t, g, aid, acmeID); !got.Equal(decimal.NewFromInt(145)) {
				t.Errorf("ACME position after re-import = %s, want 145", got)
			}
			if got := eqSvcFold(t, g, uid, aid, usdID); !got.Equal(decimal.NewFromInt(10)) {
				t.Errorf("USD fold after re-import = %s, want 10", got)
			}
		})
	}
}

func TestStatementVestingEvidence(t *testing.T) {
	ctx := context.Background()

	t.Run("outstanding is separate unvested and not net worth", func(t *testing.T) {
		svc, uid, aid, g, acmeID := newEquityImportSvc(t)
		detail, dash, usdID := eqSvcDetail(t, g)
		for _, day := range []time.Time{
			time.Date(2025, 9, 29, 0, 0, 0, 0, time.UTC),
			time.Date(2025, 9, 30, 0, 0, 0, 0, time.UTC),
			time.Date(2025, 10, 1, 0, 0, 0, 0, time.UTC),
		} {
			eqSvcPrice(t, g, acmeID, usdID, day, "10")
		}
		pages := eqSvcWithVesting(eqSvcStatement(false), "15", true)
		view := eqSvcLocalJob(t, svc, uid, aid, eqSvcDoc(pages, "vesting"), false)
		if len(view.Preview.Positions) != 1 || view.Preview.Positions[0].UnvestedQuantity == nil ||
			!view.Preview.Positions[0].UnvestedQuantity.Equal(decimal.RequireFromString("15")) {
			t.Fatalf("preview holding unvested = %+v", view.Preview.Positions)
		}
		foundOptions := false
		for _, issue := range view.Preview.Statement.Issues {
			if issue.Code == "options_excluded" {
				foundOptions = true
			}
		}
		if !foundOptions {
			t.Errorf("preview statement issues = %+v, want options notice", view.Preview.Statement.Issues)
		}
		res := eqSvcCommit(t, svc, uid, view)
		if res.InsertedCount != 5 {
			t.Fatalf("commit inserted %d, want 5", res.InsertedCount)
		}
		evidence := eqSvcStatementEvidence(t, g, aid)
		if len(evidence) != 1 {
			t.Fatalf("statement evidence = %+v, want one", evidence)
		}
		ev := evidence[0]
		if ev.AssetID != acmeID || !ev.AsOf.Equal(time.Date(2025, 9, 30, 0, 0, 0, 0, time.UTC)) ||
			ev.VestedQuantity == nil || !ev.VestedQuantity.Equal(decimal.RequireFromString("145")) ||
			ev.UnvestedQuantity == nil || !ev.UnvestedQuantity.Equal(decimal.RequireFromString("15")) ||
			ev.Quantity == nil || !ev.Quantity.Equal(decimal.RequireFromString("160")) || ev.State != model.VestingComplete {
			t.Errorf("evidence = %+v", ev)
		}
		owner, err := detail.OwnerDetail(ctx, uid, aid)
		if err != nil {
			t.Fatal(err)
		}
		if owner.Balance.String() != "1460" || !owner.BalanceComplete || owner.VestingPartial {
			t.Errorf("owner balance = %s complete=%t partial=%t, want 1460 complete (145 ACME + 10 cash)", owner.Balance, owner.BalanceComplete, owner.VestingPartial)
		}
		var pos service.AccountPosition
		for _, p := range *owner.Positions {
			if p.AssetID == acmeID {
				pos = p
			}
		}
		if pos.AssetID == 0 || pos.Quantity.String() != "145" || pos.VestedQuantity == nil || pos.VestedQuantity.String() != "145" ||
			pos.UnvestedQuantity == nil || pos.UnvestedQuantity.String() != "15" || pos.VestingState != model.VestingComplete {
			t.Errorf("position vesting = %+v", pos)
		}
		var source *service.HoldingSource
		for i := range owner.HoldingSources {
			if owner.HoldingSources[i].TargetID != nil && *owner.HoldingSources[i].TargetID == acmeID {
				source = &owner.HoldingSources[i]
			}
		}
		if source == nil || source.VestingState != model.VestingComplete || source.VestedQuantity == nil || source.VestedQuantity.String() != "145" ||
			source.UnvestedQuantity == nil || source.UnvestedQuantity.String() != "15" {
			t.Errorf("holding source vesting = %+v", source)
		}
		summary, err := dash.Summarize(ctx, repository.PersonalBook(uid), service.PeriodCurrentMonth)
		if err != nil {
			t.Fatal(err)
		}
		if summary.NetWorth != "1460" || !summary.NetWorthComplete {
			t.Errorf("net worth = %s complete=%t, want 1460 complete", summary.NetWorth, summary.NetWorthComplete)
		}
		report, err := dash.Portfolio(ctx, repository.PersonalBook(uid), service.PortfolioQuery{
			Span: service.Span{From: time.Date(2025, 9, 30, 0, 0, 0, 0, time.UTC), To: time.Date(2025, 10, 1, 0, 0, 0, 0, time.UTC), Every: service.EveryDay},
		})
		if err != nil {
			t.Fatal(err)
		}
		var held *service.PortfolioHolding
		for i := range report.Holdings {
			if report.Holdings[i].AssetID == acmeID {
				held = &report.Holdings[i]
			}
		}
		if report.End.String() != "1460" || held == nil || held.VestedQuantity == nil ||
			held.VestedQuantity.String() != "145" || held.UnvestedQuantity == nil ||
			held.UnvestedQuantity.String() != "15" || held.Value == nil || held.Value.String() != "1450" {
			t.Errorf("portfolio = end %s holdings %+v", report.End, report.Holdings)
		}
		nw, err := dash.NetWorth(ctx, repository.PersonalBook(uid), service.Span{
			From: time.Date(2025, 9, 29, 0, 0, 0, 0, time.UTC), To: time.Date(2025, 10, 2, 0, 0, 0, 0, time.UTC), Every: service.EveryDay,
		})
		if err != nil {
			t.Fatal(err)
		}
		points := map[string]service.NetWorthPoint{}
		for _, pt := range nw {
			points[pt.Date] = pt
		}
		for _, date := range []string{"2025-09-30", "2025-10-01"} {
			if pt, ok := points[date]; !ok || pt.Total != "1460" || !pt.Complete {
				t.Errorf("net worth %s = %+v (present=%t, all=%+v), want 1460 complete", date, pt, ok, points)
			}
		}

		// A later bank report without vesting fields does not replace the
		// statement split with unknown.
		missing := &model.HoldingVestingEvidence{
			UserID: uid, AccountID: aid, AssetID: acmeID, AsOf: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
			Source: "plaid", Quantity: decPtr("160"), UnknownQuantity: decPtr("160"),
			State: model.VestingUnknown, Reason: "Vesting details missing from this report",
		}
		if err := g.Create(missing).Error; err != nil {
			t.Fatal(err)
		}
		owner, err = detail.OwnerDetail(ctx, uid, aid)
		if err != nil {
			t.Fatal(err)
		}
		pos = service.AccountPosition{}
		for _, p := range *owner.Positions {
			if p.AssetID == acmeID {
				pos = p
			}
		}
		if owner.Balance.String() != "1460" || owner.VestingPartial || pos.VestingState != model.VestingComplete ||
			pos.VestedQuantity == nil || pos.VestedQuantity.String() != "145" || pos.UnvestedQuantity == nil || pos.UnvestedQuantity.String() != "15" {
			t.Errorf("after missing plaid report: balance %s partial=%t position %+v", owner.Balance, owner.VestingPartial, pos)
		}
	})

	t.Run("no table writes no evidence and normal accounts stay unchanged", func(t *testing.T) {
		svc, uid, aid, g, acmeID := newEquityImportSvc(t)
		detail, dash, usdID := eqSvcDetail(t, g)
		eqSvcPrice(t, g, acmeID, usdID, time.Date(2025, 12, 31, 0, 0, 0, 0, time.UTC), "10")
		view := eqSvcLocalJob(t, svc, uid, aid, eqSvcDoc(eqSvcStatement(false), "no-vesting"), false)
		eqSvcCommit(t, svc, uid, view)
		if got := eqSvcStatementEvidence(t, g, aid); len(got) != 0 {
			t.Errorf("statement without table wrote evidence: %+v", got)
		}
		owner, err := detail.OwnerDetail(ctx, uid, aid)
		if err != nil {
			t.Fatal(err)
		}
		var pos service.AccountPosition
		for _, p := range *owner.Positions {
			if p.AssetID == acmeID {
				pos = p
			}
		}
		if pos.AssetID == 0 || pos.VestingState != "" || pos.UnvestedQuantity != nil || owner.Balance.String() != "1460" || !owner.BalanceComplete {
			t.Errorf("ordinary import changed: balance %s complete=%t position %+v", owner.Balance, owner.BalanceComplete, pos)
		}
		summary, err := dash.Summarize(ctx, repository.PersonalBook(uid), service.PeriodCurrentMonth)
		if err != nil {
			t.Fatal(err)
		}
		if summary.NetWorth != "1460" {
			t.Errorf("ordinary net worth = %s, want 1460", summary.NetWorth)
		}
	})

	t.Run("reimport after a batch-one import adds evidence with zero rows", func(t *testing.T) {
		svc, uid, aid, g, _ := newEquityImportSvc(t)
		pages := eqSvcWithVesting(eqSvcStatement(false), "15", false)
		first := eqSvcCommit(t, svc, uid, eqSvcLocalJob(t, svc, uid, aid, eqSvcDoc(pages, "legacy"), false))
		if first.InsertedCount != 5 {
			t.Fatalf("first import inserted %d, want 5", first.InsertedCount)
		}
		// Simulate a batch-one import: same completed rows, no vesting row.
		if err := g.Where("account_id = ? AND source = ?", aid, model.VestingSourceStatement).Delete(&model.HoldingVestingEvidence{}).Error; err != nil {
			t.Fatal(err)
		}
		if got := eqSvcStatementEvidence(t, g, aid); len(got) != 0 {
			t.Fatalf("legacy simulation still has evidence: %+v", got)
		}
		again := eqSvcLocalJob(t, svc, uid, aid, eqSvcDoc(pages, "legacy"), true)
		if again.Preview.NewCount != 0 {
			t.Fatalf("reimport preview new = %d, want 0", again.Preview.NewCount)
		}
		res := eqSvcCommit(t, svc, uid, again)
		if res.InsertedCount != 0 {
			t.Errorf("reimport inserted %d, want 0", res.InsertedCount)
		}
		got := eqSvcStatementEvidence(t, g, aid)
		if len(got) != 1 || got[0].UnvestedQuantity == nil || got[0].UnvestedQuantity.String() != "15" {
			t.Errorf("reimport evidence = %+v, want unvested 15", got)
		}
	})

	t.Run("undo removes evidence and reimport matches the first", func(t *testing.T) {
		svc, uid, aid, g, _ := newEquityImportSvc(t)
		detail, _, _ := eqSvcDetail(t, g)
		pages := eqSvcWithVesting(eqSvcStatement(false), "15", false)
		first := eqSvcLocalJob(t, svc, uid, aid, eqSvcDoc(pages, "undo-vesting"), false)
		firstRes := eqSvcCommit(t, svc, uid, first)
		if len(eqSvcStatementEvidence(t, g, aid)) != 1 {
			t.Fatal("first import wrote no statement evidence")
		}
		var receipt string
		if err := g.Raw(`SELECT reconciliation::text FROM ingestion_jobs WHERE id = ?`, first.ID).Scan(&receipt).Error; err != nil {
			t.Fatal(err)
		}
		if strings.Contains(receipt, `"vesting"`) {
			t.Errorf("import receipt format changed: %s", receipt)
		}
		eqSvcUndo(t, svc, uid, first.ID)
		if got := eqSvcStatementEvidence(t, g, aid); len(got) != 0 {
			t.Fatalf("undo left evidence: %+v", got)
		}
		owner, err := detail.OwnerDetail(ctx, uid, aid)
		if err != nil {
			t.Fatal(err)
		}
		if owner.VestingPartial || (*owner.Positions)[0].VestingState != "" || (*owner.Positions)[0].UnvestedQuantity != nil {
			t.Errorf("after undo vesting stayed: %+v", (*owner.Positions)[0])
		}
		second := eqSvcLocalJob(t, svc, uid, aid, eqSvcDoc(pages, "undo-vesting"), false)
		secondRes := eqSvcCommit(t, svc, uid, second)
		if secondRes.InsertedCount != 5 || fmt.Sprint(eqSvcRowSignature(secondRes.Rows)) != fmt.Sprint(eqSvcRowSignature(firstRes.Rows)) {
			t.Errorf("reimport rows = %+v, want %+v", secondRes.Rows, firstRes.Rows)
		}
		got := eqSvcStatementEvidence(t, g, aid)
		if len(got) != 1 || got[0].VestedQuantity == nil || got[0].VestedQuantity.String() != "145" ||
			got[0].UnvestedQuantity == nil || got[0].UnvestedQuantity.String() != "15" {
			t.Errorf("reimport evidence = %+v", got)
		}
	})

	t.Run("undo keeps evidence another standing import shares until the last goes", func(t *testing.T) {
		svc, uid, aid, g, _ := newEquityImportSvc(t)
		detail, _, _ := eqSvcDetail(t, g)
		pages := eqSvcWithVesting(eqSvcStatement(false), "15", false)
		first := eqSvcLocalJob(t, svc, uid, aid, eqSvcDoc(pages, "shared-evidence"), false)
		eqSvcCommit(t, svc, uid, first)
		second := eqSvcLocalJob(t, svc, uid, aid, eqSvcDoc(pages, "shared-evidence"), true)
		if res := eqSvcCommit(t, svc, uid, second); res.InsertedCount != 0 {
			t.Fatalf("duplicate import inserted %d, want 0", res.InsertedCount)
		}
		eqSvcUndo(t, svc, uid, second.ID)
		got := eqSvcStatementEvidence(t, g, aid)
		if len(got) != 1 || got[0].UnvestedQuantity == nil || got[0].UnvestedQuantity.String() != "15" {
			t.Fatalf("evidence after undoing the duplicate = %+v, want the first import's row", got)
		}
		owner, err := detail.OwnerDetail(ctx, uid, aid)
		if err != nil {
			t.Fatal(err)
		}
		if (*owner.Positions)[0].UnvestedQuantity == nil || (*owner.Positions)[0].UnvestedQuantity.String() != "15" {
			t.Errorf("holding after undoing the duplicate = %+v, want unvested 15", (*owner.Positions)[0])
		}
		eqSvcUndo(t, svc, uid, first.ID)
		if got := eqSvcStatementEvidence(t, g, aid); len(got) != 0 {
			t.Fatalf("evidence after undoing the last import = %+v, want none", got)
		}
	})

	t.Run("newer period wins and undoing it falls back to the earlier period", func(t *testing.T) {
		svc, uid, aid, g, _ := newEquityImportSvc(t)
		detail, _, _ := eqSvcDetail(t, g)
		firstPages := eqSvcWithVesting(eqSvcStatement(false), "15", false)
		first := eqSvcLocalJob(t, svc, uid, aid, eqSvcDoc(firstPages, "period-1"), false)
		eqSvcCommit(t, svc, uid, first)
		laterPages := eqSvcWithVesting(eqSvcStatement(true), "25", false)
		later := eqSvcLocalJob(t, svc, uid, aid, eqSvcDoc(laterPages, "period-2"), false)
		if res := eqSvcCommit(t, svc, uid, later); res.InsertedCount != 1 {
			t.Fatalf("later period inserted %d, want 1", res.InsertedCount)
		}
		if got := eqSvcStatementEvidence(t, g, aid); len(got) != 2 {
			t.Fatalf("evidence after two periods = %+v, want two", got)
		}
		owner, err := detail.OwnerDetail(ctx, uid, aid)
		if err != nil {
			t.Fatal(err)
		}
		if (*owner.Positions)[0].UnvestedQuantity == nil || (*owner.Positions)[0].UnvestedQuantity.String() != "25" {
			t.Errorf("newer period unvested = %+v, want 25", (*owner.Positions)[0])
		}
		eqSvcUndo(t, svc, uid, later.ID)
		owner, err = detail.OwnerDetail(ctx, uid, aid)
		if err != nil {
			t.Fatal(err)
		}
		if got := eqSvcStatementEvidence(t, g, aid); len(got) != 1 || got[0].AsOf.Month() != time.September {
			t.Fatalf("evidence after undoing later = %+v, want September only", got)
		}
		if (*owner.Positions)[0].UnvestedQuantity == nil || (*owner.Positions)[0].UnvestedQuantity.String() != "15" {
			t.Errorf("after undoing later unvested = %+v, want 15", (*owner.Positions)[0])
		}
	})

	t.Run("same numbers on two periods keep both dates and undo only removes its own", func(t *testing.T) {
		svc, uid, aid, g, acmeID := newEquityImportSvc(t)
		laterPages := eqSvcWithVesting(eqSvcStatement(true), "15", false)
		later := eqSvcLocalJob(t, svc, uid, aid, eqSvcDoc(laterPages, "same-later"), false)
		if res := eqSvcCommit(t, svc, uid, later); res.InsertedCount != 6 {
			t.Fatalf("later import inserted %d, want 6", res.InsertedCount)
		}
		earlierPages := eqSvcWithVesting(eqSvcStatement(false), "15", false)
		earlier := eqSvcLocalJob(t, svc, uid, aid, eqSvcDoc(earlierPages, "same-earlier"), false)
		eqSvcCommit(t, svc, uid, earlier)
		got := eqSvcStatementEvidence(t, g, aid)
		if len(got) != 2 || !got[0].AsOf.Equal(time.Date(2025, 9, 30, 0, 0, 0, 0, time.UTC)) ||
			!got[1].AsOf.Equal(time.Date(2025, 12, 31, 0, 0, 0, 0, time.UTC)) {
			t.Fatalf("evidence after two periods with the same numbers = %+v, want both period ends", got)
		}
		for _, ev := range got {
			if ev.VestedQuantity == nil || ev.VestedQuantity.String() != "145" ||
				ev.UnvestedQuantity == nil || ev.UnvestedQuantity.String() != "15" {
				t.Errorf("evidence = %+v, want the repeated split for each period", ev)
			}
		}
		timeline, err := repository.LoadVestingTimeline(ctx, g, repository.Accounts(aid))
		if err != nil {
			t.Fatal(err)
		}
		between := timeline.Split(decimal.NewFromInt(145), aid, acmeID, false, time.Date(2025, 10, 15, 0, 0, 0, 0, time.UTC), false)
		if !between.Tracked || between.State != model.VestingComplete || between.CountedQuantity.String() != "145" ||
			between.UnvestedQuantity.String() != "15" {
			t.Errorf("split between the two periods = %+v, want the earlier statement applied", between)
		}
		eqSvcUndo(t, svc, uid, earlier.ID)
		got = eqSvcStatementEvidence(t, g, aid)
		if len(got) != 1 || !got[0].AsOf.Equal(time.Date(2025, 12, 31, 0, 0, 0, 0, time.UTC)) {
			t.Fatalf("evidence after undoing the earlier period = %+v, want only the later period", got)
		}
		eqSvcUndo(t, svc, uid, later.ID)
		if got := eqSvcStatementEvidence(t, g, aid); len(got) != 0 {
			t.Fatalf("evidence after undoing both periods = %+v, want none", got)
		}
	})

	t.Run("preview explains an account total larger by outstanding units", func(t *testing.T) {
		svc, uid, aid, g, acmeID := newEquityImportSvc(t)
		detail, _, usdID := eqSvcDetail(t, g)
		eqSvcPrice(t, g, acmeID, usdID, time.Date(2025, 12, 31, 0, 0, 0, 0, time.UTC), "10")
		if err := g.Model(&model.Transaction{}).Where("account_id = ? AND asset_id = ? AND kind = ?", aid, acmeID, model.KindOpeningBalance).Update("amount", decimal.RequireFromString("160")).Error; err != nil {
			t.Fatal(err)
		}
		if err := g.Model(&model.Position{}).Where("account_id = ? AND asset_id = ?", aid, acmeID).Update("quantity", decimal.RequireFromString("160")).Error; err != nil {
			t.Fatal(err)
		}
		pages := eqSvcFlatVestingStatement("15")
		view := eqSvcLocalJob(t, svc, uid, aid, eqSvcDoc(pages, "explained"), false)
		if len(view.Preview.Positions) != 1 {
			t.Fatalf("positions = %+v", view.Preview.Positions)
		}
		pv := view.Preview.Positions[0]
		if !pv.UnvestedExplained || pv.UnvestedQuantity == nil || pv.UnvestedQuantity.String() != "15" {
			t.Errorf("preview position = %+v, want unvested explained 15", pv)
		}
		eqSvcCommit(t, svc, uid, view)
		ev := eqSvcStatementEvidence(t, g, aid)
		if len(ev) != 1 || ev[0].Quantity == nil || ev[0].Quantity.String() != "160" ||
			ev[0].VestedQuantity == nil || ev[0].VestedQuantity.String() != "145" ||
			ev[0].UnvestedQuantity == nil || ev[0].UnvestedQuantity.String() != "15" {
			t.Fatalf("evidence = %+v", ev)
		}
		owner, err := detail.OwnerDetail(ctx, uid, aid)
		if err != nil {
			t.Fatal(err)
		}
		pos := (*owner.Positions)[0]
		if owner.Balance.String() != "1450" || pos.VestingState != model.VestingComplete ||
			pos.VestedQuantity == nil || pos.VestedQuantity.String() != "145" || pos.UnvestedQuantity == nil || pos.UnvestedQuantity.String() != "15" {
			t.Errorf("owner after explained preview = balance %s position %+v", owner.Balance, pos)
		}
	})

	t.Run("mismatched total falls back and names the statement date and numbers", func(t *testing.T) {
		svc, uid, aid, g, acmeID := newEquityImportSvc(t)
		detail, _, usdID := eqSvcDetail(t, g)
		eqSvcPrice(t, g, acmeID, usdID, time.Date(2025, 12, 31, 0, 0, 0, 0, time.UTC), "10")
		view := eqSvcLocalJob(t, svc, uid, aid, eqSvcDoc(eqSvcFlatVestingStatement("15"), "mismatch"), false)
		eqSvcCommit(t, svc, uid, view)
		// Change the holding total to one that matches neither 145 nor 160.
		if err := g.Model(&model.Position{}).Where("account_id = ? AND asset_id = ?", aid, acmeID).Update("quantity", decimal.RequireFromString("140")).Error; err != nil {
			t.Fatal(err)
		}
		owner, err := detail.OwnerDetail(ctx, uid, aid)
		if err != nil {
			t.Fatal(err)
		}
		pos := (*owner.Positions)[0]
		if owner.Balance.String() != "1400" || pos.VestedQuantity == nil || pos.VestedQuantity.String() != "140" {
			t.Errorf("mismatch valuation = balance %s position %+v, want 1400 counted", owner.Balance, pos)
		}
		for _, want := range []string{"2025-09-30", "145", "15"} {
			if !strings.Contains(pos.VestingReason, want) {
				t.Errorf("mismatch reason %q missing %q", pos.VestingReason, want)
			}
		}
	})
}

// A recognized statement that does not add up is kept as a failure that says
// where it stopped. Nothing is sent until the owner chooses AI for it.
func TestEquityStatementFailureWaitsForTheOwner(t *testing.T) {
	svc, uid, aid, g, _ := newEquityImportSvc(t)
	ctx := context.Background()
	pages := eqSvcStatement(false)
	for li := range pages.Pages[1].Lines {
		for wi := range pages.Pages[1].Lines[li].Words {
			if w := &pages.Pages[1].Lines[li].Words[wi]; w.Text == "30.000000" {
				w.Text = "31.000000"
			}
		}
	}
	doc := eqSvcDoc(pages, "does-not-add-up")
	view, ok, err := svc.StartLocalStatementExtraction(ctx, uid, aid, doc, false, false)
	if err != nil || !ok || view.Status != "failed" || view.ErrorCode != "equity_shares" || view.DispatchState != "not_sent" {
		t.Fatalf("view = %+v ok=%v err=%v", view, ok, err)
	}
	if !strings.Contains(view.ErrorMessage, "section 2 of its Activity table (page 2)") || strings.Contains(view.ErrorMessage, "ACME") {
		t.Errorf("message = %q", view.ErrorMessage)
	}
	if again, ok, err := svc.StartLocalStatementExtraction(ctx, uid, aid, doc, false, true); again != nil || ok || err != nil {
		t.Errorf("after choosing AI: view = %+v ok=%v err=%v, want the AI path", again, ok, err)
	}

	failed := func() []service.ImportJobView {
		t.Helper()
		list, err := svc.ListFailedImports(ctx, uid, aid)
		if err != nil {
			t.Fatal(err)
		}
		return list
	}
	if list := failed(); len(list) != 1 || list[0].ID != view.ID || !list[0].Attention {
		t.Fatalf("failed = %+v", list)
	}
	// Putting the notice away keeps the reason in the history.
	if _, err := svc.DiscardImportJob(ctx, uid, view.ID); err != nil {
		t.Fatal(err)
	}
	if list := failed(); len(list) != 1 || list[0].Attention || list[0].ErrorCode != "equity_shares" {
		t.Errorf("after dismissing: %+v", list)
	}

	// Another attempt at the same file also answers the notice.
	second, _, err := svc.StartLocalStatementExtraction(ctx, uid, aid, doc, false, false)
	if err != nil || second.ID == view.ID {
		t.Fatalf("second = %+v err=%v", second, err)
	}
	now := time.Now()
	ai, created, err := svc.StartStatementExtraction(ctx, uid, aid, 0, doc, &now, "v1", false)
	if err != nil || !created {
		t.Fatalf("AI attempt created=%v err=%v", created, err)
	}
	if list := failed(); len(list) != 2 || list[0].Attention || list[1].Attention {
		t.Errorf("after another attempt: %+v", list)
	}
	// A restart fails the running attempt, and that is new again.
	if err := svc.RecordImportProgress(ctx, uid, ai.ID, 2, 9); err != nil {
		t.Fatal(err)
	}
	running, err := svc.GetImportJob(ctx, uid, ai.ID)
	if err != nil || running.Statement == nil || running.Statement.ProcessedPages != 2 || running.Statement.PageCount != 9 {
		t.Fatalf("running = %+v err=%v", running, err)
	}
	if _, err := service.RecoverInterruptedImports(ctx, repository.NewIngestionJobRepository(g), now); err != nil {
		t.Fatal(err)
	}
	if list := failed(); len(list) != 3 || list[0].ErrorCode != "interrupted" || !list[0].Attention {
		t.Errorf("after a restart: %+v", list)
	}
	if err := g.Exec("UPDATE ingestion_jobs SET updated_at = ? WHERE id = ?", now.AddDate(0, 0, -8), ai.ID).Error; err != nil {
		t.Fatal(err)
	}
	if list := failed(); len(list) != 3 || list[0].Attention {
		t.Errorf("a week later: %+v", list)
	}
	if _, err := svc.ListFailedImports(ctx, seedTestUser(t, g), aid); err == nil {
		t.Error("another user could list the failures")
	}
}

// A statement whose only lines are its opening and closing values still sets
// what the account held, and booking it adds no entry.
func TestEquityStatementWithoutActivity(t *testing.T) {
	svc, uid, aid, g, acmeID := newEquityImportSvc(t)
	lines := append([]eqSvcLine{{text: "Example Holder Account Summary"}}, eqSvcHeader()...)
	lines = append(lines,
		eqSvcRow(map[int]string{0: "Stock: ACME - NYSE"}),
		eqSvcRow(map[int]string{0: "01-Jan-2025", 1: "Opening Value", 3: "$0.00", 4: "145.000000", 5: "$50.00", 7: "$7,250.00"}),
		eqSvcRow(map[int]string{0: "31-Dec-2025", 1: "Closing Value", 3: "$0.00", 4: "145.000000", 5: "$60.00", 7: "$8,700.00"}),
	)
	view := eqSvcLocalJob(t, svc, uid, aid, eqSvcDoc(&ingestion.PDFAnalysis{Pages: eqSvcPages(lines)}, "quiet"), false)
	if res := eqSvcCommit(t, svc, uid, view); res.InsertedCount != 0 || res.ErrorCount != 0 {
		t.Errorf("result = %+v", res)
	}
	if got := eqSvcFold(t, g, uid, aid, acmeID); !got.Equal(decimal.NewFromInt(145)) {
		t.Errorf("ACME fold = %s, want 145", got)
	}
}

// eqTotalsStatement prints the given activity of ACME in one plan for each
// group, from 1 January to 31 December 2026.
func eqTotalsStatement(opening int64, plans ...[]eqMove) *ingestion.PDFAnalysis {
	header := []eqSvcLine{
		{text: "Example Holder Account Summary"},
		{text: "Summary Period: 01-Jan-2026 to 31-Dec-2026"},
		{text: "Account Number: XX-123456-78"},
		{text: "Company: ACME"},
		{text: "All currencies are in US Dollars unless specified."},
		{text: "Summary of Long Share Holding Account"},
	}
	activity := append([]eqSvcLine{{text: "Activity"}}, eqSvcHeader()...)
	for i, moves := range plans {
		held := decimal.Zero
		if i == 0 {
			held = decimal.NewFromInt(opening)
		}
		activity = append(activity,
			eqSvcRow(map[int]string{0: "Stock: ACME - NYSE"}),
			eqSvcRow(map[int]string{0: "01-Jan-2026", 1: "Opening Value", 3: "$0.00", 4: held.StringFixed(6), 5: "$50.00", 6: "$" + held.Mul(decimal.NewFromInt(50)).StringFixed(2), 7: "$" + held.Mul(decimal.NewFromInt(50)).StringFixed(2)}))
		for _, m := range moves {
			activity = append(activity, eqSvcRow(map[int]string{0: m.day, 1: m.name, 2: "Participant", 4: decimal.NewFromInt(m.shares).StringFixed(6)}))
			held = held.Add(decimal.NewFromInt(m.shares))
		}
		value := "$" + held.Mul(decimal.NewFromInt(50)).StringFixed(2)
		activity = append(activity, eqSvcRow(map[int]string{0: "31-Dec-2026", 1: "Closing Value", 3: "$0.00", 4: held.StringFixed(6), 5: "$50.00", 6: value, 7: value}))
	}
	return &ingestion.PDFAnalysis{Pages: eqSvcPages(header, activity)}
}

type eqMove struct {
	day, name string
	shares    int64
}
