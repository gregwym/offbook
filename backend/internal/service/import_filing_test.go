package service_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
	"github.com/gregwym/offbook/backend/internal/testutil"
	"github.com/gregwym/offbook/backend/internal/testutil/statementfile"
)

func newCardImportSvc(t *testing.T, accountType string) (*service.TransactionService, int64, int64, *gorm.DB) {
	t.Helper()
	svc, uid, _, g := newImportSvc(t)
	usd := testutil.LookupUSDAssetID(t, g)
	acct := &model.Account{
		UserID:              uid,
		Name:                "card-credit-" + time.Now().Format("150405.000000000"),
		InstitutionSlug:     "fixture",
		AccountType:         accountType,
		Currency:            "USD",
		PrimaryQuoteAssetID: usd,
		IsActive:            true,
	}
	if err := g.Create(acct).Error; err != nil {
		t.Fatalf("seed %s account: %v", accountType, err)
	}
	t.Cleanup(func() { g.Unscoped().Delete(&model.Account{}, acct.ID) })
	t.Cleanup(func() { g.Unscoped().Where("account_id = ?", acct.ID).Delete(&model.Transaction{}) })
	t.Cleanup(func() {
		g.Where("account_id = ?", acct.ID).Delete(&model.Position{})
		g.Unscoped().Where("account_id = ?", acct.ID).Delete(&model.IngestionJob{})
		g.Unscoped().Where("account_id = ?", acct.ID).Delete(&model.SourceRecord{})
	})
	t.Cleanup(func() {
		g.Unscoped().Where("user_id = ?", uid).Delete(&model.IngestionJob{})
		g.Unscoped().Where("user_id = ?", uid).Delete(&model.SourceRecord{})
	})
	svc.WithStatementPositions(g, repository.NewAssetRepository(g))
	return svc, uid, acct.ID, g
}

func rowCredit(t *testing.T, res *service.ImportResult, line int) service.ImportRowResult {
	t.Helper()
	for _, r := range res.Rows {
		if r.Line == line {
			return r
		}
	}
	t.Fatalf("row line %d not in %+v", line, res.Rows)
	return service.ImportRowResult{}
}

// A card statement is filed like any other entry: a rule first, then what the
// owner chose for the merchant before. The import names money in that nothing
// explains, and a choice made there is the owner's.
func TestImportFiling_CardCredits(t *testing.T) {
	svc, uid, acct, g := newCardImportSvc(t, "credit_card")
	ctx := t.Context()
	shopping, groceries, transfer := categorySlugID(t, g, "shopping"), categorySlugID(t, g, "groceries"), categorySlugID(t, g, "transfer")
	mkTxn(t, g, uid, acct, withDescription("Mystery credit"), withManualCategory(shopping), func(tx *model.Transaction) { tx.Amount = decimal.NewFromInt(12) })
	rule := model.CategorizationRule{UserID: uid, Pattern: "Shop refund", MatchType: "contains", CategoryID: &groceries, AddTags: model.Tags{"refund"}, IsActive: true}
	keepsCategory := model.CategorizationRule{UserID: uid, Pattern: "Coffee", MatchType: "contains", AddTags: model.Tags{"cafe"}, IsActive: true}
	for _, r := range []*model.CategorizationRule{&rule, &keepsCategory} {
		if err := g.Create(r).Error; err != nil {
			t.Fatal(err)
		}
	}
	csv := "Date,Description,Amount\n2026-05-15,Coffee,-4.50\n2026-05-15,Shop refund,20\n2026-05-16,Shop refund,21\n" +
		"2026-05-15,Mystery credit,10\n2026-05-15,Payment received,500\n2026-05-15,Cashback,5\n2026-05-15,Cashback,5\n"
	doc := csvDoc("card.csv", csv)

	preview, err := statementfile.Import(ctx, svc, service.ImportReview{}, uid, acct, doc, mustExtract(t, csv), false, nil)
	if err != nil || preview.NewCount != 7 {
		t.Fatalf("preview = %+v, %v", preview, err)
	}
	if purchase := rowCredit(t, preview, 2).CardCredit; purchase != nil {
		t.Fatalf("purchase is shown as money in: %+v", purchase)
	}
	keys := map[string]bool{}
	for line, want := range map[int]int64{3: groceries, 4: groceries, 5: shopping, 6: 0, 7: 0, 8: 0} {
		info := rowCredit(t, preview, line).CardCredit
		if info == nil || info.NeedsCategory != (want == 0) || (want != 0) != (info.CategoryID != nil) || want != 0 && *info.CategoryID != want {
			t.Fatalf("line %d = %+v, want category %d", line, info, want)
		}
		keys[info.RowKey] = true
	}
	if len(keys) != 6 {
		t.Fatalf("rows share a key: %v", keys)
	}

	choices := map[string]int64{
		rowCredit(t, preview, 4).CardCredit.RowKey: shopping,
		rowCredit(t, preview, 6).CardCredit.RowKey: transfer,
		rowCredit(t, preview, 7).CardCredit.RowKey: shopping,
	}
	chosen, err := statementfile.Import(ctx, svc, service.ImportReview{}, uid, acct, doc, mustExtract(t, csv), false, choices)
	if err != nil || chosen.Version != preview.Version {
		t.Fatalf("preview with choices = %+v, %v", chosen, err)
	}
	if info := rowCredit(t, chosen, 6).CardCredit; info.NeedsCategory || info.CategoryName != "Transfer" || !strings.Contains(info.Detail, "not counted as income or spending") {
		t.Fatalf("chosen repayment = %+v", info)
	}
	if n := liveTxnCount(t, g, acct); n != 1 {
		t.Fatalf("a preview wrote rows: %d", n)
	}
	saved, err := statementfile.Import(ctx, svc, service.ImportReview{Version: preview.Version}, uid, acct, doc, mustExtract(t, csv), true, choices)
	if err != nil || saved.InsertedCount != 7 {
		t.Fatalf("import = %+v, %v", saved, err)
	}

	var rows []model.Transaction
	if err := g.Where("account_id = ? AND import_job_id IS NOT NULL AND kind = ?", acct, model.KindFlow).Order("id").Find(&rows).Error; err != nil || len(rows) != 7 {
		t.Fatalf("rows = %d, %v", len(rows), err)
	}
	for i, want := range []struct {
		category int64
		method   string
		tags     int
	}{
		{0, "", 1},
		{groceries, "rule", 1},
		{shopping, "manual", 1},
		{shopping, "history", 0},
		{transfer, "manual", 0},
		{shopping, "manual", 0},
		{0, "", 0},
	} {
		got := rows[i]
		category, method := int64(0), ""
		if got.CategoryID != nil {
			category, method = *got.CategoryID, *got.CategorizationMethod
		}
		if category != want.category || method != want.method || len(got.Tags) != want.tags || (got.CategorizationRuleID != nil) != (method == "rule") {
			t.Errorf("row %d %s: category=%d method=%q tags=%v rule=%v, want %+v", i, *got.Description, category, method, got.Tags, got.CategorizationRuleID, want)
		}
	}

	// What the import filed goes when the import is undone. What the owner did
	// to an entry afterwards keeps it.
	if _, err := svc.BulkEdit(ctx, uid, []int64{rows[6].ID}, service.BulkEditInput{ClearCategory: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.BulkEdit(ctx, uid, []int64{rows[1].ID}, service.BulkEditInput{Hidden: new(true)}); err != nil {
		t.Fatal(err)
	}
	undo, err := svc.Reviewing(service.ImportReview{Preview: true}).UndoImport(ctx, uid, *saved.JobID)
	if err != nil {
		t.Fatal(err)
	}
	if undo, err = svc.Reviewing(service.ImportReview{Version: undo.Version}).UndoImport(ctx, uid, *saved.JobID); err != nil || undo.RowsUndone != 5 || undo.Preserved != 2 {
		t.Fatalf("undo = %+v, %v", undo, err)
	}
}

// Only money in on a credit card is ambiguous. A loan repayment reduces what
// is owed, so it is filed as a transfer without asking.
func TestImportFiling_CreditsOnOtherAccounts(t *testing.T) {
	csv := "Date,Description,Amount\n2026-05-15,Payment received,500\n"
	for kind, explained := range map[string]bool{"checking": false, "credit_card": true, "loan": false} {
		t.Run(kind, func(t *testing.T) {
			svc, uid, acct, _ := newCardImportSvc(t, kind)
			preview, err := statementfile.Import(t.Context(), svc, service.ImportReview{}, uid, acct, csvDoc("plain.csv", csv), mustExtract(t, csv), false, nil)
			if err != nil {
				t.Fatal(err)
			}
			if got := preview.Rows[0].CardCredit; (got != nil) != explained {
				t.Fatalf("money in = %+v, want explained %t", got, explained)
			}
		})
	}
}

// What a file says a line is files it the way a bank's own kind would, whatever
// the line is called. The owner's rules still come first. So do earlier choices,
// except for money that moved: see TestImportFiling_MovedMoneyWithAnEarnedName.
// Money in on a credit card still waits for the owner.
func TestImportFiling_StatedActivity(t *testing.T) {
	const csv = "Date,Description,Activity,Symbol,Quantity,Amount\n" +
		"2026-05-15,Example Growth ETF,Dividend,XYZ,,41.17\n" +
		"2026-05-15,Example Bond ETF,Cash Dividend,XYZ,,7.10\n" +
		"2026-05-15,Cash sweep,Interest,,,3.20\n" +
		"2026-05-15,Advisory,Fee,,,-9\n" +
		"2026-05-15,Example Coin,Reward,ZZCOIN,0.5,\n" +
		"2026-05-15,Example Growth ETF,Dividend,XYZ,,-1.17\n" +
		"2026-05-15,Outgoing,Withdrawal,,,-50\n" +
		"2026-05-15,Ruled ETF,Dividend,XYZ,,2\n" +
		"2026-05-15,Chosen ETF,Dividend,,,4\n" +
		"2026-05-15,Dividend sweep,Deposit,,,60\n" +
		"2026-05-15,Moved out,Transfer,,,-70\n" +
		"2026-05-15,New account,Reward,,,80\n" +
		"2026-05-15,Odd word,Miscellaneous,,,-6\n"
	kinds := map[int]string{2: "dividend", 3: "dividend", 4: "interest", 5: "fee", 6: "reward", 7: "dividend", 8: "withdrawal", 9: "dividend", 10: "dividend", 11: "deposit", 12: "transfer", 13: "reward", 14: "miscellaneous"}
	for account, want := range map[string]map[string]string{
		"investment": {
			"Example Growth ETF (XYZ) 41.17": "dividends", "Example Bond ETF (XYZ) 7.1": "dividends", "Cash sweep 3.2": "interest",
			"Advisory -9": "fees-and-charges", "Example Coin 0.5": "rewards", "Example Growth ETF (XYZ) -1.17": "", "Outgoing -50": "transfer",
			"Ruled ETF (XYZ) 2": "groceries", "Chosen ETF 4": "shopping",
			"Dividend sweep 60": "transfer", "Moved out -70": "transfer", "New account 80": "rewards", "Odd word -6": "",
		},
		// A bank uses the same words for pay and for cash that is spent.
		"checking": {
			"Example Growth ETF (XYZ) 41.17": "dividends", "Example Bond ETF (XYZ) 7.1": "dividends", "Cash sweep 3.2": "interest",
			"Advisory -9": "fees-and-charges", "Example Growth ETF (XYZ) -1.17": "", "Outgoing -50": "",
			"Ruled ETF (XYZ) 2": "groceries", "Chosen ETF 4": "shopping",
			"Dividend sweep 60": "", "Moved out -70": "", "New account 80": "rewards", "Odd word -6": "",
		},
		"credit_card": {
			"Example Growth ETF (XYZ) 41.17": "", "Example Bond ETF (XYZ) 7.1": "", "Cash sweep 3.2": "",
			"Advisory -9": "fees-and-charges", "Example Growth ETF (XYZ) -1.17": "", "Outgoing -50": "",
			"Ruled ETF (XYZ) 2": "groceries", "Chosen ETF 4": "shopping",
			"Dividend sweep 60": "", "Moved out -70": "", "New account 80": "", "Odd word -6": "",
		},
	} {
		t.Run(account, func(t *testing.T) {
			svc, uid, acct, g := newCardImportSvc(t, account)
			t.Cleanup(func() { g.Unscoped().Where("symbol = ?", "ZZCOIN").Delete(&model.Asset{}) })
			groceries, shopping := categorySlugID(t, g, "groceries"), categorySlugID(t, g, "shopping")
			mkTxn(t, g, uid, acct, withDescription("Chosen ETF"), withManualCategory(shopping), func(tx *model.Transaction) { tx.Amount = decimal.NewFromInt(12) })
			if err := g.Create(&model.CategorizationRule{UserID: uid, Pattern: "Ruled ETF", MatchType: "contains", CategoryID: &groceries, IsActive: true}).Error; err != nil {
				t.Fatal(err)
			}
			body := csv
			if account != "investment" {
				body = strings.Replace(csv, "2026-05-15,Example Coin,Reward,ZZCOIN,0.5,\n", "", 1)
			}
			preview, err := statementfile.Import(t.Context(), svc, service.ImportReview{}, uid, acct, csvDoc("stated.csv", body), mustExtract(t, body), false, nil)
			if err != nil {
				t.Fatal(err)
			}
			if account == "investment" {
				for line, kind := range kinds {
					if got := rowCredit(t, preview, line); got.Activity != kind {
						t.Errorf("line %d is %q in the preview, want %q", line, got.Activity, kind)
					}
				}
			}
			for _, row := range preview.Rows {
				want := ""
				if account == "investment" && row.Description == "Odd word" {
					want = "Miscellaneous"
				}
				if row.StatedActivity != want {
					t.Errorf("%s shows the file's own word %q, want %q", row.Description, row.StatedActivity, want)
				}
			}
			saved, err := statementfile.Import(t.Context(), svc, service.ImportReview{Version: preview.Version}, uid, acct, csvDoc("stated.csv", body), mustExtract(t, body), true, nil)
			if err != nil || saved.InsertedCount != len(want) {
				t.Fatalf("import = %+v, %v", saved, err)
			}
			var rows []model.Transaction
			if err := g.Preload("Category").Where("account_id = ? AND import_job_id IS NOT NULL AND kind = ?", acct, model.KindFlow).Find(&rows).Error; err != nil {
				t.Fatal(err)
			}
			got := map[string]string{}
			for _, row := range rows {
				slug := ""
				if row.Category != nil {
					slug = row.Category.Slug
				}
				got[*row.Description+" "+row.Amount.String()] = slug
			}
			for name, slug := range want {
				if filed, ok := got[name]; !ok || filed != slug {
					t.Errorf("%s is filed under %q (found %t), want %q", name, filed, ok, slug)
				}
			}
		})
	}
}

// An institution can print interest and a transfer under one name. An earlier
// choice of Interest must not make income of money that the file says was moved.
// A rule is about the name itself, so it still decides.
func TestImportFiling_MovedMoneyWithAnEarnedName(t *testing.T) {
	const body = "Date,Description,Activity,Symbol,Quantity,Amount\n" +
		"2026-05-15,Transfer from Example Bank,Deposit,,,500\n" +
		"2026-05-16,Transfer from Example Bank,Transfer,,,-200\n" +
		"2026-05-17,Transfer from Example Bank,Dividend,,,3\n"
	for name, want := range map[string]map[string]string{
		"earlier choice": {"500": "transfer", "-200": "transfer", "3": "interest"},
		"rule":           {"500": "groceries", "-200": "groceries", "3": "groceries"},
	} {
		t.Run(name, func(t *testing.T) {
			svc, uid, acct, g := newCardImportSvc(t, "investment")
			mkTxn(t, g, uid, acct, withDescription("Transfer from Example Bank"), withManualCategory(categorySlugID(t, g, "interest")), func(tx *model.Transaction) { tx.Amount = decimal.NewFromInt(4) })
			if name == "rule" {
				groceries := categorySlugID(t, g, "groceries")
				if err := g.Create(&model.CategorizationRule{UserID: uid, Pattern: "Example Bank", MatchType: "contains", CategoryID: &groceries, IsActive: true}).Error; err != nil {
					t.Fatal(err)
				}
			}
			preview, err := statementfile.Import(t.Context(), svc, service.ImportReview{}, uid, acct, csvDoc("moved.csv", body), mustExtract(t, body), false, nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := statementfile.Import(t.Context(), svc, service.ImportReview{Version: preview.Version}, uid, acct, csvDoc("moved.csv", body), mustExtract(t, body), true, nil); err != nil {
				t.Fatal(err)
			}
			var rows []model.Transaction
			if err := g.Preload("Category").Where("account_id = ? AND import_job_id IS NOT NULL", acct).Find(&rows).Error; err != nil || len(rows) != len(want) {
				t.Fatalf("rows = %d, %v", len(rows), err)
			}
			for _, row := range rows {
				if row.Category == nil || row.Category.Slug != want[row.Amount.String()] {
					t.Errorf("%s is filed under %+v, want %q", row.Amount, row.Category, want[row.Amount.String()])
				}
			}
		})
	}
}

// A statement read in the background takes the same choices, and equal rows
// stay apart.
func TestImportFiling_StagedStatement(t *testing.T) {
	svc, uid, acct, g := newCardImportSvc(t, "credit_card")
	ctx := t.Context()
	shopping := categorySlugID(t, g, "shopping")
	first, second := ingestion.NewRow(1, "2026-05-15", "20", "Shop refund", 1), ingestion.NewRow(2, "2026-05-15", "20", "Shop refund", .5)
	preview := stagedStatement(t, svc, uid, acct, &ingestion.Extraction{Source: "pdf", Rows: []ingestion.ParsedRow{first, second}}).Preview
	if preview.NewCount != 2 || preview.ReviewCount != 1 || preview.Rows[0].CardCredit.RowKey == preview.Rows[1].CardCredit.RowKey {
		t.Fatalf("preview = %+v", preview)
	}
	choices := map[string]int64{preview.Rows[1].CardCredit.RowKey: shopping}
	if _, err := svc.Reviewing(service.ImportReview{Version: "stale"}).CommitJob(ctx, uid, *preview.JobID, choices); !errors.Is(err, service.ErrDifferenceChanged) {
		t.Fatalf("stale preview err = %v", err)
	}
	if res, err := svc.Reviewing(service.ImportReview{Version: preview.Version}).CommitJob(ctx, uid, *preview.JobID, choices); err != nil || res.InsertedCount != 2 {
		t.Fatalf("import = %+v, %v", res, err)
	}
	var rows []model.Transaction
	if err := g.Where("account_id = ? AND kind = ?", acct, model.KindFlow).Order("id").Find(&rows).Error; err != nil || len(rows) != 2 {
		t.Fatalf("rows = %d, %v", len(rows), err)
	}
	if rows[0].CategoryID != nil || !rows[0].Unsettled() || rows[1].CategoryID == nil || *rows[1].CategoryID != shopping {
		t.Fatalf("categories = %v, %v", rows[0].CategoryID, rows[1].CategoryID)
	}
}

func TestImportFiling_RejectedChoicesWriteNothing(t *testing.T) {
	svc, uid, acct, g := newCardImportSvc(t, "credit_card")
	ctx := context.Background()
	shopping := categorySlugID(t, g, "shopping")
	csvA := "Date,Description,Amount\n2026-05-15,Shop refund,20\n"
	docA := csvDoc("a.csv", csvA)
	prevA, err := statementfile.Import(ctx, svc, service.ImportReview{}, uid, acct, docA, mustExtract(t, csvA), false, nil)
	if err != nil {
		t.Fatalf("preview A: %v", err)
	}
	keyA := rowCredit(t, prevA, 2).CardCredit.RowKey

	// Stale version on commit.
	if _, err := statementfile.Import(ctx, svc, service.ImportReview{Version: "stale"}, uid, acct, docA, mustExtract(t, csvA), true, map[string]int64{keyA: shopping}); !errors.Is(err, service.ErrDifferenceChanged) {
		t.Fatalf("stale version err = %v, want ErrDifferenceChanged", err)
	}
	// Key from a different amount in the same line position.
	csvB := "Date,Description,Amount\n2026-05-15,Shop refund,21\n"
	if _, err := statementfile.Import(ctx, svc, service.ImportReview{Version: prevA.Version}, uid, acct, csvDoc("b.csv", csvB), mustExtract(t, csvB), true, map[string]int64{keyA: shopping}); !errors.Is(err, service.ErrDifferenceChanged) {
		t.Fatalf("mismatched row key err = %v, want ErrDifferenceChanged", err)
	}
	// Unknown key.
	if _, err := statementfile.Import(ctx, svc, service.ImportReview{}, uid, acct, docA, mustExtract(t, csvA), false, map[string]int64{"unknown-row-key": shopping}); !errors.Is(err, service.ErrDifferenceChanged) {
		t.Fatalf("unknown key preview err = %v, want ErrDifferenceChanged", err)
	}
	// A deleted category is not selectable even if the id exists.
	foreignUser := seedTestUser(t, g)
	foreignCat := &model.Category{UserID: &foreignUser, Name: "Foreign", Slug: "foreign-" + time.Now().Format("150405.000000000")}
	if err := g.Create(foreignCat).Error; err != nil {
		t.Fatal(err)
	}
	if err := g.Delete(foreignCat).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := statementfile.Import(ctx, svc, service.ImportReview{Version: prevA.Version}, uid, acct, docA, mustExtract(t, csvA), true, map[string]int64{keyA: foreignCat.ID}); !errors.Is(err, service.ErrInvalidCategory) {
		t.Fatalf("deleted category err = %v, want ErrInvalidCategory", err)
	}
	// Nonexistent category id.
	if _, err := statementfile.Import(ctx, svc, service.ImportReview{}, uid, acct, docA, mustExtract(t, csvA), false, map[string]int64{keyA: -1}); !errors.Is(err, service.ErrInvalidCategory) {
		t.Fatalf("negative category err = %v, want ErrInvalidCategory", err)
	}
	if n := liveTxnCount(t, g, acct); n != 0 {
		t.Fatalf("rejected requests wrote %d rows", n)
	}
	// A selection key on a duplicate row is not a new-row selection.
	if _, err := statementfile.Import(ctx, svc, service.ImportReview{Version: prevA.Version}, uid, acct, docA, mustExtract(t, csvA), true, map[string]int64{keyA: shopping}); err != nil {
		t.Fatalf("valid commit: %v", err)
	}
	repeat, err := statementfile.Import(ctx, svc, service.ImportReview{}, uid, acct, docA, mustExtract(t, csvA), false, nil)
	if err != nil {
		t.Fatalf("repeat preview: %v", err)
	}
	if _, err := statementfile.Import(ctx, svc, service.ImportReview{Version: repeat.Version}, uid, acct, docA, mustExtract(t, csvA), true, map[string]int64{keyA: shopping}); !errors.Is(err, service.ErrDifferenceChanged) {
		t.Fatalf("duplicate row selection err = %v, want ErrDifferenceChanged", err)
	}
	if n := liveTxnCount(t, g, acct); n != 1 {
		t.Fatalf("duplicate row selection wrote a row: %d", n)
	}
}
