package service_test

import (
	"cmp"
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

// eqStatement is a fictional stock plan statement as the AI reads it. A line is
// day | activity | shares | cash | security, and a table runs from its opening
// to its closing.
type eqStatement struct {
	lines    []string
	unvested string
}

func eqSvcRow(cells ...string) string { return strings.Join(cells, "|") }

// read lists the moves as rows, and the ends of the tables as the holding and
// the cash of the statement.
func (s *eqStatement) read(t *testing.T) *ingestion.Extraction {
	t.Helper()
	meta := &ingestion.StatementMetadata{AccountType: "brokerage", Currency: "USD", PageCount: 1}
	ext := &ingestion.Extraction{Source: "pdf", Statement: meta}
	for _, line := range s.lines {
		f := strings.Split(line, "|")
		at, err := time.Parse("02-Jan-2006", f[0])
		if err != nil {
			t.Fatal(err)
		}
		day := at.Format(time.DateOnly)
		label, _, _ := strings.Cut(f[4], " - ")
		name, ticker, _ := strings.Cut(strings.TrimSuffix(label, ")"), " (")
		symbol, security := ingestion.PrintedSecurity(cmp.Or(ticker, name), "equity")
		activity, _, _ := strings.Cut(f[1], " ")
		opening, closing := activity == "Opening", activity == "Closing"
		if (opening || closing) && label == "Cash" {
			if opening {
				meta.Summary.Opening, meta.PeriodStart = f[3], day
			} else {
				meta.Summary.Closing, meta.PeriodEnd = f[3], day
			}
			continue
		}
		if opening || closing {
			if meta.PeriodStart = cmp.Or(meta.PeriodStart, day); len(ext.Positions) == 0 {
				p := ingestion.NewPosition(1, symbol, name, "equity", "0", "", "", day, at, 1)
				p.Security, p.Opening = security, &decimal.Decimal{}
				ext.Positions = append(ext.Positions, p)
			}
			p, units := &ext.Positions[0], decimal.RequireFromString(f[2])
			if opening {
				p.Opening = new(p.Opening.Add(units))
			} else {
				p.Quantity, p.AsOf, meta.PeriodEnd = p.Quantity.Add(units), at, day
			}
			continue
		}
		row := ingestion.NewRow(len(ext.Rows)+1, day, f[3], f[1], 1)
		row.Page = 1
		if f[2] == "" {
			ext.Rows = append(ext.Rows, ingestion.WithActivity(row, activity, "", "", "", f[3], f[1]))
			continue
		}
		row = ingestion.WithActivity(row, "transfer", symbol, "equity", f[2], "", f[1])
		row.Security = security
		ext.Rows = append(ext.Rows, row)
	}
	if s.unvested != "" {
		for _, p := range ext.Positions {
			ext.Vesting = append(ext.Vesting, ingestion.ParsedVesting{Symbol: p.Symbol, Name: p.Name, VestedQuantity: p.Quantity, UnvestedQuantity: decimal.RequireFromString(s.unvested), AsOf: p.AsOf})
		}
	}
	if _, notices := ingestion.CheckTotals(ext); len(notices) > 0 {
		t.Fatalf("the statement does not add up: %+v", notices)
	}
	return ext
}

// eqSvcStatement is a two-plan fictional statement for 2025. With interest it
// adds one new cash row (a statement overlapping the first one).
func eqSvcStatement(withInterest bool) *eqStatement {
	end, cash := "30-Sep-2025", "10.00"
	var interest []string
	if withInterest {
		end, cash = "31-Dec-2025", "30.00"
		interest = []string{eqSvcRow("15-Dec-2025", "Interest", "", "20.00", "Cash - USD")}
	}
	lines := []string{
		eqSvcRow("01-Jan-2025", "Opening Value", "", "10.00", "Cash - USD"),
		eqSvcRow("10-Mar-2025", "Dividend (Cash) ACME", "", "100.00", "ACME - NYSE"),
		eqSvcRow("10-Mar-2025", "IRS Nonresident Alien Withholding", "", "-10.00", "ACME - NYSE"),
		eqSvcRow("11-Mar-2025", "Transfer out", "", "-90.00", "Cash - USD"),
	}
	lines = append(append(lines, interest...),
		eqSvcRow(end, "Closing Value", "", cash, "Cash - USD"),
		eqSvcRow("01-Jan-2025", "Opening Value", "90.000000", "0.00", "ACME - NYSE"),
		eqSvcRow("15-Jul-2025", "Release (RB12345678)", "30.000000", "", "ACME - NYSE"),
		eqSvcRow(end, "Closing Value", "120.000000", "0.00", "ACME - NYSE"),
		eqSvcRow("01-Jan-2025", "Opening Value", "20.000000", "0.00", "ACME - NYSE"),
		eqSvcRow("30-Jun-2025", "ESPP Purchase", "5.000000", "", "ACME - NYSE"),
		eqSvcRow(end, "Closing Value", "25.000000", "0.00", "ACME - NYSE"),
	)
	return &eqStatement{lines: lines}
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

func eqSvcStockLabel(s *eqStatement, label string) {
	for i := range s.lines {
		s.lines[i] = strings.ReplaceAll(s.lines[i], "ACME - NYSE", label)
	}
}

type eqDoc struct {
	ingestion.Document
	ext *ingestion.Extraction
}

func eqSvcDoc(t *testing.T, s *eqStatement, tag string) eqDoc {
	t.Helper()
	return eqDoc{ingestion.Document{Filename: "equity-" + tag + ".pdf", MIME: "application/pdf", Data: []byte("%PDF-1.4 synthetic equity " + tag)}, s.read(t)}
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
	view := eqSvcJob(t, svc, uid, aid, eqSvcDoc(t, pages, "company-name"), false)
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
	again := eqSvcJob(t, svc, uid, aid, eqSvcDoc(t, pages, "company-name"), true)
	if again.Preview.NewCount != 0 {
		t.Errorf("repeat preview new = %d, want 0; rows=%+v", again.Preview.NewCount, again.Preview.Rows)
	}
}

func TestEquityStatementAssetNeedsConfirmation(t *testing.T) {
	svc, uid, aid, g, acmeID := newEquityImportSvc(t)
	pages := eqSvcStatement(false)
	eqSvcStockLabel(pages, "Example Holdings - NYSE")
	view := eqSvcJob(t, svc, uid, aid, eqSvcDoc(t, pages, "unmatched"), false)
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
		// Every word that is printed starts the name of this one holding.
		{"North Energy - NYSE", "North Energy Holdings", service.ImportAssetPreview{Source: "NORTH-ENERGY", Symbol: "NE", Name: "North Energy", AssetStatus: service.AssetExisting, InAccount: true}},
		{"North Energy - NYSE", "North Hill Energy Holdings", service.ImportAssetPreview{Source: "NORTH-ENERGY", Symbol: "", Name: "North Energy", AssetStatus: service.AssetNew, NeedsConfirmation: true}},
		{"North Energy - NYSE", "North Energyworks Holdings", service.ImportAssetPreview{Source: "NORTH-ENERGY", Symbol: "", Name: "North Energy", AssetStatus: service.AssetNew, NeedsConfirmation: true}},
		{"North Energy (NE) - NYSE", "NE", service.ImportAssetPreview{Source: "NE", Symbol: "NE", Name: "North Energy", AssetStatus: service.AssetExisting, InAccount: true}},
		{"North Telecom (NE) - NYSE", "NE", service.ImportAssetPreview{Source: "NE", Symbol: "NE", Name: "North Telecom", AssetStatus: service.AssetExisting, InAccount: true}},
		// The other holding is North Telecom. The one of the printed name goes first.
		{"North - NYSE", "North Inc.", service.ImportAssetPreview{Source: "NORTH", Symbol: "NE", Name: "North", AssetStatus: service.AssetExisting, InAccount: true}},
		{"North - NYSE", "NE", service.ImportAssetPreview{Source: "NORTH", Symbol: "NORTH", Name: "North", AssetStatus: service.AssetExisting, InAccount: true}},
		{"North - NYSE", "North Energy Holdings", service.ImportAssetPreview{Source: "NORTH", Symbol: "", Name: "North", AssetStatus: service.AssetNew, NeedsConfirmation: true}},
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
			view := eqSvcJob(t, svc, uid, aid, eqSvcDoc(t, pages, "north"), false)
			if tc.want.Source == "NE" { // a printed ticker is no question
				if len(view.Preview.Assets) != 0 || view.Preview.Positions[0].Symbol != "NE" {
					t.Errorf("assets = %+v, holding %s, want NE without a question", view.Preview.Assets, view.Preview.Positions[0].Symbol)
				}
				return
			}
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
	statement := func(later bool) *eqStatement {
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

	first := eqSvcJob(t, svc, uid, aid, eqSvcDoc(t, statement(false), "chosen"), false)
	if res := confirm(first, service.ImportReview{Symbols: map[string]string{source: "ACME"}}); res.InsertedCount != 5 {
		t.Fatalf("first import added %d, want 5", res.InsertedCount)
	}
	check("first import")

	again := eqSvcJob(t, svc, uid, aid, eqSvcDoc(t, statement(false), "chosen"), true)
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

	later := eqSvcJob(t, svc, uid, aid, eqSvcDoc(t, statement(true), "chosen-later"), false)
	if later.Preview.NewCount != 1 || later.Preview.DuplicateCount != 5 || later.Preview.Assets[0].Symbol != "ACME" {
		t.Errorf("later statement: new=%d dup=%d asset=%+v, want 1/5/ACME", later.Preview.NewCount, later.Preview.DuplicateCount, later.Preview.Assets[0])
	}
	confirm(later, service.ImportReview{})
	check("later statement")

	for _, id := range []int64{later.ID, again.ID, first.ID} {
		eqSvcUndo(t, svc, uid, id)
	}
	check("undo")
	fresh := eqSvcJob(t, svc, uid, aid, eqSvcDoc(t, statement(false), "chosen"), false)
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
func eqSvcReleases(from, to int) *eqStatement {
	const security = "North Energy - NYSE"
	shares := func(year int) string { return fmt.Sprintf("%d.000000", 10*(year-2023)) }
	lines := []string{eqSvcRow(fmt.Sprintf("01-Jan-%d", from), "Opening Value", shares(from), "0.00", security)}
	for year := from; year <= to; year++ {
		day := fmt.Sprintf("15-Jul-%d", year)
		lines = append(lines,
			eqSvcRow(day, "Dividend (Cash) North Energy", "", "10.00", security),
			eqSvcRow(day, "IRS Nonresident Alien Withholding", "", "-10.00", security),
			eqSvcRow(day, fmt.Sprintf("Release (RB%d)", year), "10.000000", "", security))
	}
	return &eqStatement{lines: append(lines, eqSvcRow(fmt.Sprintf("31-Dec-%d", to), "Closing Value", shares(to+1), "0.00", security))}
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

	early := eqSvcJob(t, svc, uid, aid, eqSvcDoc(t, eqSvcReleases(2023, 2023), "2023"), false)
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

	overlap := eqSvcJob(t, svc, uid, aid, eqSvcDoc(t, eqSvcReleases(2023, 2024), "overlap"), false)
	if a := overlap.Preview.Assets[0]; a.Symbol != "NE" || !a.InAccount || a.NeedsConfirmation || overlap.Preview.DuplicateCount != 3 {
		t.Errorf("overlap: asset = %+v dup=%d, want NE and 3; rows=%+v", a, overlap.Preview.DuplicateCount, overlap.Preview.Rows)
	}
	if res := eqSvcCommit(t, svc, uid, overlap); res.InsertedCount != 3 {
		t.Errorf("overlap added %d, want 3; rows=%+v", res.InsertedCount, res.Rows)
	}
	check("overlap", "20", 2)

	again := eqSvcJob(t, svc, uid, aid, eqSvcDoc(t, eqSvcReleases(2023, 2024), "overlap"), true)
	if res := eqSvcCommit(t, svc, uid, again); res.InsertedCount != 0 || res.ErrorCount != 0 {
		t.Errorf("read again: added=%d errors=%d, want 0/0", res.InsertedCount, res.ErrorCount)
	}
	check("read again", "20", 2)

	// A period that repeats nothing goes to the same holding, and can be changed.
	next := eqSvcJob(t, svc, uid, aid, eqSvcDoc(t, eqSvcReleases(2025, 2025), "2025"), false)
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

func eqSvcJob(t *testing.T, svc *service.TransactionService, uid, aid int64, doc eqDoc, allowDuplicate bool) *service.ImportJobView {
	t.Helper()
	ctx, now := context.Background(), time.Now()
	job, created, err := svc.StartStatementExtraction(ctx, uid, aid, 0, doc.Document, &now, "v1", allowDuplicate)
	if err != nil || !created {
		t.Fatalf("start: created=%v err=%v job=%+v", created, err, job)
	}
	if _, err := svc.CompleteExtraction(ctx, uid, job.ID, doc.Document, &fakeExtractor{ext: doc.ext}); err != nil {
		t.Fatal(err)
	}
	view, err := svc.GetImportJob(ctx, uid, job.ID)
	if err != nil || view.Preview == nil {
		t.Fatalf("preview: %+v err=%v", view, err)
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

func eqSvcWithVesting(s *eqStatement, outstanding string) *eqStatement {
	s.unvested = outstanding
	return s
}

// eqSvcFlatVestingStatement prints one holding of 145 vested shares and the
// given outstanding units, with no share movements in the period.
func eqSvcFlatVestingStatement(outstanding string) *eqStatement {
	return &eqStatement{unvested: outstanding, lines: []string{
		eqSvcRow("01-Jan-2025", "Opening Value", "", "0.00", "Cash - USD"),
		eqSvcRow("30-Sep-2025", "Closing Value", "", "0.00", "Cash - USD"),
		eqSvcRow("01-Jan-2025", "Opening Value", "145.000000", "0.00", "ACME - NYSE"),
		eqSvcRow("10-Mar-2025", "Dividend (Cash) ACME", "", "10.00", "ACME - NYSE"),
		eqSvcRow("10-Mar-2025", "IRS Nonresident Alien Withholding", "", "-10.00", "ACME - NYSE"),
		eqSvcRow("30-Sep-2025", "Closing Value", "145.000000", "0.00", "ACME - NYSE"),
	}}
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
	first := eqSvcJob(t, svc, uid, aid, eqSvcDoc(t, firstStudio, "first"), false)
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
	again := eqSvcJob(t, svc, uid, aid, eqSvcDoc(t, eqSvcStatement(false), "first"), true)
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
	overlap := eqSvcJob(t, svc, uid, aid, eqSvcDoc(t, eqSvcStatement(true), "overlap"), false)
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
	view := eqSvcJob(t, svc, uid, aid, eqSvcDoc(t, eqSvcStatement(false), "income"), false)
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

			first := eqSvcJob(t, svc, uid, aid, eqSvcDoc(t, pages, "undo-reimport"), false)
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
			again := eqSvcJob(t, svc, uid, aid, eqSvcDoc(t, pages, "undo-reimport"), false)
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
		pages := eqSvcWithVesting(eqSvcStatement(false), "15")
		view := eqSvcJob(t, svc, uid, aid, eqSvcDoc(t, pages, "vesting"), false)
		if len(view.Preview.Positions) != 1 || view.Preview.Positions[0].UnvestedQuantity == nil ||
			!view.Preview.Positions[0].UnvestedQuantity.Equal(decimal.RequireFromString("15")) {
			t.Fatalf("preview holding unvested = %+v", view.Preview.Positions)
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
		view := eqSvcJob(t, svc, uid, aid, eqSvcDoc(t, eqSvcStatement(false), "no-vesting"), false)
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
		pages := eqSvcWithVesting(eqSvcStatement(false), "15")
		first := eqSvcCommit(t, svc, uid, eqSvcJob(t, svc, uid, aid, eqSvcDoc(t, pages, "legacy"), false))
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
		again := eqSvcJob(t, svc, uid, aid, eqSvcDoc(t, pages, "legacy"), true)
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
		pages := eqSvcWithVesting(eqSvcStatement(false), "15")
		first := eqSvcJob(t, svc, uid, aid, eqSvcDoc(t, pages, "undo-vesting"), false)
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
		second := eqSvcJob(t, svc, uid, aid, eqSvcDoc(t, pages, "undo-vesting"), false)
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
		pages := eqSvcWithVesting(eqSvcStatement(false), "15")
		first := eqSvcJob(t, svc, uid, aid, eqSvcDoc(t, pages, "shared-evidence"), false)
		eqSvcCommit(t, svc, uid, first)
		second := eqSvcJob(t, svc, uid, aid, eqSvcDoc(t, pages, "shared-evidence"), true)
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
		firstPages := eqSvcWithVesting(eqSvcStatement(false), "15")
		first := eqSvcJob(t, svc, uid, aid, eqSvcDoc(t, firstPages, "period-1"), false)
		eqSvcCommit(t, svc, uid, first)
		laterPages := eqSvcWithVesting(eqSvcStatement(true), "25")
		later := eqSvcJob(t, svc, uid, aid, eqSvcDoc(t, laterPages, "period-2"), false)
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
		laterPages := eqSvcWithVesting(eqSvcStatement(true), "15")
		later := eqSvcJob(t, svc, uid, aid, eqSvcDoc(t, laterPages, "same-later"), false)
		if res := eqSvcCommit(t, svc, uid, later); res.InsertedCount != 6 {
			t.Fatalf("later import inserted %d, want 6", res.InsertedCount)
		}
		earlierPages := eqSvcWithVesting(eqSvcStatement(false), "15")
		earlier := eqSvcJob(t, svc, uid, aid, eqSvcDoc(t, earlierPages, "same-earlier"), false)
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
		view := eqSvcJob(t, svc, uid, aid, eqSvcDoc(t, pages, "explained"), false)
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
		view := eqSvcJob(t, svc, uid, aid, eqSvcDoc(t, eqSvcFlatVestingStatement("15"), "mismatch"), false)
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

// A reading that failed stays in view only until the owner dismisses it, tries
// the same file again, or a week passes. Its row stays in the database.
func TestFailedImportsWaitForTheOwner(t *testing.T) {
	svc, uid, aid, g, _ := newEquityImportSvc(t)
	ctx, now := context.Background(), time.Now()
	doc := eqSvcDoc(t, eqSvcStatement(false), "fails").Document
	attempt := func() *service.ImportJobView {
		t.Helper()
		view, created, err := svc.StartStatementExtraction(ctx, uid, aid, 0, doc, &now, "v1", false)
		if err != nil || !created {
			t.Fatalf("attempt: created=%v err=%v", created, err)
		}
		return view
	}
	view := attempt()
	if err := svc.FailImportJob(ctx, uid, view.ID, "incomplete", "The reply was cut off.", ""); err != nil {
		t.Fatal(err)
	}

	failed := func() []service.ImportJobView {
		t.Helper()
		list, err := svc.ListFailedImports(ctx, uid, aid)
		if err != nil {
			t.Fatal(err)
		}
		return list
	}
	if list := failed(); len(list) != 1 || list[0].ID != view.ID || list[0].ErrorCode != "incomplete" {
		t.Fatalf("failed = %+v", list)
	}
	// Putting the notice away takes it out of the list and keeps the reason.
	if _, err := svc.DiscardImportJob(ctx, uid, view.ID); err != nil {
		t.Fatal(err)
	}
	if list := failed(); len(list) != 0 {
		t.Errorf("after dismissing: %+v, want none listed", list)
	}
	var kept model.IngestionJob
	if err := g.First(&kept, view.ID).Error; err != nil || kept.ErrorCode == nil || *kept.ErrorCode != "incomplete" || kept.DiscardedAt == nil {
		t.Fatalf("dismissed row = %+v, err = %v, want kept with its reason", kept, err)
	}

	// Another attempt at the same file is the only failure listed now.
	second := attempt()
	if err := svc.FailImportJob(ctx, uid, second.ID, "incomplete", "The reply was cut off.", ""); err != nil {
		t.Fatal(err)
	}
	if list := failed(); len(list) != 1 || list[0].ID != second.ID {
		t.Errorf("after another failure: %+v, want only the newest", list)
	}
	// Starting another reading answers the notice too.
	ai := attempt()
	if list := failed(); len(list) != 0 {
		t.Errorf("after the retry started: %+v, want none listed", list)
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
	if list := failed(); len(list) != 1 || list[0].ID != ai.ID || list[0].ErrorCode != "interrupted" {
		t.Errorf("after a restart: %+v", list)
	}
	if err := g.Exec("UPDATE ingestion_jobs SET updated_at = ? WHERE id = ?", now.AddDate(0, 0, -8), ai.ID).Error; err != nil {
		t.Fatal(err)
	}
	if list := failed(); len(list) != 0 {
		t.Errorf("a week later: %+v, want none listed", list)
	}
	if _, err := svc.ListFailedImports(ctx, seedTestUser(t, g), aid); err == nil {
		t.Error("another user could list the failures")
	}
}

// A statement whose only lines are its opening and closing values still sets
// what the account held, and booking it adds no entry.
func TestEquityStatementWithoutActivity(t *testing.T) {
	svc, uid, aid, g, acmeID := newEquityImportSvc(t)
	quiet := &eqStatement{lines: []string{
		eqSvcRow("01-Jan-2025", "Opening Value", "145.000000", "0.00", "ACME - NYSE"),
		eqSvcRow("31-Dec-2025", "Closing Value", "145.000000", "0.00", "ACME - NYSE"),
	}}
	view := eqSvcJob(t, svc, uid, aid, eqSvcDoc(t, quiet, "quiet"), false)
	if res := eqSvcCommit(t, svc, uid, view); res.InsertedCount != 0 || res.ErrorCount != 0 {
		t.Errorf("result = %+v", res)
	}
	if got := eqSvcFold(t, g, uid, aid, acmeID); !got.Equal(decimal.NewFromInt(145)) {
		t.Errorf("ACME fold = %s, want 145", got)
	}
}

// eqTotalsStatement prints the given activity of ACME in one plan for each
// group, from 1 January to 31 December 2026.
func eqTotalsStatement(opening int64, plans ...[]eqMove) *eqStatement {
	s := &eqStatement{}
	for i, moves := range plans {
		held := decimal.Zero
		if i == 0 {
			held = decimal.NewFromInt(opening)
		}
		s.lines = append(s.lines, eqSvcRow("01-Jan-2026", "Opening Value", held.String(), "0.00", "ACME - NYSE"))
		for _, m := range moves {
			s.lines = append(s.lines, eqSvcRow(m.day, m.name, decimal.NewFromInt(m.shares).String(), "", "ACME - NYSE"))
			held = held.Add(decimal.NewFromInt(m.shares))
		}
		s.lines = append(s.lines, eqSvcRow("31-Dec-2026", "Closing Value", held.String(), "0.00", "ACME - NYSE"))
	}
	return s
}

type eqMove struct {
	day, name string
	shares    int64
}

// A period that closes with other units than the bank reported later corrects
// no opening by itself. Holdings that are printed by name only are of the
// account when it has one of that name.
func TestStatementThatTheLedgerDoesNotExplain(t *testing.T) {
	svc, uid, aid, g, acmeID := newEquityImportSvc(t)
	if err := g.Model(&model.Asset{}).Where("id = ?", acmeID).Update("display_name", "Acme Holdings Inc.").Error; err != nil {
		t.Fatal(err)
	}
	// The bank's first snapshot is what the ledger opens with.
	snapshot := &model.AccountBalanceObservation{UserID: uid, AccountID: aid, AssetID: acmeID, AsOf: time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC), ObservedQuantity: decimal.NewFromInt(145), Source: "plaid"}
	if err := g.Create(snapshot).Error; err != nil {
		t.Fatal(err)
	}
	if err := g.Model(&model.Transaction{}).Where("account_id = ? AND asset_id = ?", aid, acmeID).Update("caused_by_observation_id", snapshot.ID).Error; err != nil {
		t.Fatal(err)
	}
	statement := &eqStatement{lines: []string{
		eqSvcRow("01-Jan-2025", "Opening Value", "0", "0.00", "ACME - NYSE"),
		eqSvcRow("15-Jul-2025", "Release (RB12345678)", "30", "", "ACME - NYSE"),
		eqSvcRow("30-Sep-2025", "Closing Value", "30", "0.00", "ACME - NYSE"),
	}}
	doc := eqSvcDoc(t, statement, "unexplained")
	at := time.Date(2025, 9, 30, 0, 0, 0, 0, time.UTC)
	for _, name := range []string{"Acme Holdings", "Unknown Holdings"} {
		symbol, security := ingestion.PrintedSecurity(name, "equity")
		p := ingestion.NewPosition(2, symbol, name, "equity", "30", "", "", "", at, 1)
		p.Security = security
		doc.ext.Positions = append(doc.ext.Positions, p)
	}
	view := eqSvcJob(t, svc, uid, aid, doc, false)
	// The account holds 145 later. The opening gives up the 30, as it does for
	// a statement that prints no opening.
	if row := view.Preview.Rows[0]; row.Status != service.ImportNew || !row.Early || view.Preview.ReviewCount != 0 || len(view.Preview.Assets) != 0 {
		t.Errorf("row = %+v, assets %+v", row, view.Preview.Assets)
	}
	if got := view.Preview.Positions; got[1].Symbol != "ACME" || got[1].Error != "" || !strings.Contains(got[2].Error, "prints no ticker for Unknown Holdings") {
		t.Errorf("holdings = %+v", got)
	}
	if _, err := svc.Reviewing(service.ImportReview{Version: view.Preview.Version}).CommitJob(context.Background(), uid, view.ID, nil); err != nil {
		t.Fatal(err)
	}
	if got := eqSvcFold(t, g, uid, aid, acmeID); !got.Equal(decimal.NewFromInt(145)) {
		t.Errorf("ACME = %s, want 145", got)
	}
}
