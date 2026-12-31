package service_test

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ai"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// Acceptance 4: a reading saved before the change, with a source mismatch and
// proven totals, opens Ready and is not read again.
func TestProvenRows_OldStoredMismatchIsReadyWithoutRereading(t *testing.T) {
	svc, uid, acct, g := newAtomicImportSvc(t)
	if err := g.Model(&model.Account{}).Where("id = ?", acct).Update("last_four", "1234").Error; err != nil {
		t.Fatal(err)
	}
	ext := &ingestion.Extraction{
		Source: "pdf",
		Rows: []ingestion.ParsedRow{
			ingestion.NewRow(1, "2026-05-05", "-10.00", "Coffee", 1),
			ingestion.NewRow(2, "2026-05-10", "20.00", "Refund", 1),
		},
		Statement: &ingestion.StatementMetadata{
			AccountType: "checking", AccountLastFour: "1234", Currency: "USD",
			PeriodStart: "2026-05-01", PeriodEnd: "2026-05-31", ClosingDate: "2026-05-31",
			PageCount: 1, ProcessedPages: 1, Pages: []ingestion.StatementPage{{Page: 1, Complete: true}},
			Summary: ingestion.StatementSummary{Opening: "100.00", Net: "10.00", Closing: "110.00"},
			Issues: []ingestion.StatementIssue{
				{Code: "source_mismatch", Message: "Line 1: amount was not found on a source line.", Page: 1},
			},
		},
	}
	bal := decimal.RequireFromString("110")
	at := time.Date(2026, 5, 31, 0, 0, 0, 0, time.UTC)
	ext.ClosingBalance, ext.ClosingBalanceAt = &bal, &at
	now := time.Now().UTC()
	doc := ingestion.Document{Filename: "old.pdf", MIME: "application/pdf", Data: []byte("%PDF-1.4 old stored")}
	job, _, err := svc.StartStatementExtraction(t.Context(), uid, acct, 0, doc, &now, "cfg", false)
	if err != nil {
		t.Fatal(err)
	}
	reader := &fakeExtractor{ext: ext}
	if _, err := svc.CompleteExtraction(t.Context(), uid, job.ID, doc, reader); err != nil {
		t.Fatal(err)
	}
	active, err := svc.ListActiveImportJobs(t.Context(), uid, acct)
	if err != nil || len(active) != 1 || active[0].Summary == nil {
		t.Fatalf("active = %+v err=%v", active, err)
	}
	if active[0].Summary.State != service.ImportStateReady || active[0].Summary.Reason != "" {
		t.Fatalf("stored mismatch summary = %+v, want ready", active[0].Summary)
	}
	opened, err := svc.GetImportJob(t.Context(), uid, job.ID)
	if err != nil || opened.Summary == nil || opened.Summary.State != service.ImportStateReady {
		t.Fatalf("opened = %+v err=%v, want ready", opened, err)
	}
	if reader.calls != 1 {
		t.Fatalf("model extractor called %d times, want only the first reading", reader.calls)
	}
	if opened.Statement == nil || !slices.ContainsFunc(opened.Statement.Issues, func(i ingestion.StatementIssue) bool { return i.Code == "source_mismatch" }) {
		t.Fatalf("old statement lost its stored notice: %+v", opened.Statement)
	}
}

// Acceptance 5: the model copies the printed account string, the stored job
// keeps only its last four digits, and the selected account still matches.
func TestProvenRows_AccountCopiedAsPrintedStoresLastFourOnly(t *testing.T) {
	svc, uid, acct, g := newAtomicImportSvc(t)
	if err := g.Model(&model.Account{}).Where("id = ?", acct).Update("last_four", "6789").Error; err != nil {
		t.Fatal(err)
	}
	answer := `{"statement":{"institution":"Example Bank","account_type":"checking","account_last4":"123-456789","currency":"USD","period_start":"2026-05-01","period_end":"2026-05-31","closing_date":"2026-05-31","page_count":1},"pages":[{"page":1,"kind":"transactions","rows_count":1,"complete":true}],"rows":[{"date":"2026-05-15","amount":"-4.50","description":"Coffee","confidence":1,"page":1,"source_text":"05/15 Coffee -4.50","source_locator":"p1:line 1"}],"summary":{"opening":"100.00","net":"-4.50","closing":"95.50"},"closing_balance":"95.50","statement_date":"2026-05-31"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{
			"finish_reason": "stop",
			"message":       map[string]any{"role": "assistant", "content": answer},
		}}})
	}))
	defer srv.Close()
	var logs strings.Builder
	oldOut := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(oldOut)
	ex, err := aiNewExtractor(t, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	doc := ingestion.Document{
		Filename: "account.pdf", MIME: "application/pdf", Data: []byte("%PDF-1.4 synthetic account"),
		PDF: &ingestion.PDFAnalysis{Pages: []ingestion.PDFPage{{Number: 1, Text: "05/15 Coffee -4.50\nClosing balance 95.50"}}},
	}
	now := time.Now().UTC()
	job, _, err := svc.StartStatementExtraction(t.Context(), uid, acct, 0, doc, &now, "cfg", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CompleteExtraction(t.Context(), uid, job.ID, doc, ex); err != nil {
		t.Fatal(err)
	}
	view, err := svc.GetImportJob(t.Context(), uid, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if view.Statement == nil || view.Statement.AccountLastFour != "6789" {
		t.Fatalf("statement account = %+v, want 6789", view.Statement)
	}
	if view.Summary == nil || view.Summary.Reason != "" || strings.Contains(view.Summary.Reason, "statement ends in") {
		t.Fatalf("summary = %+v, want no account mismatch", view.Summary)
	}
	var stored []model.IngestionJob
	if err := g.Where("id = ?", job.ID).Find(&stored).Error; err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(stored)
	if strings.Contains(string(raw), "123-456789") {
		t.Fatalf("stored job holds the full printed account: %s", raw)
	}
	if strings.Contains(logs.String(), "123-456789") {
		t.Fatalf("logs hold the full printed account: %s", logs.String())
	}
}

func aiNewExtractor(t *testing.T, endpoint string) (ingestion.Extractor, error) {
	t.Helper()
	return ai.NewDocumentExtractor(&service.ResolvedProvider{Provider: "openai", Endpoint: endpoint, Model: "invented"})
}

// Acceptance 6: three waiting months cover the missing days of each other; a
// discarded middle month makes that stretch show again.
func TestProvenRows_WaitingMonthsCoverGapUntilDiscarded(t *testing.T) {
	b := newStatementBook(t)
	b.add("apr", printedBank("2026-04-01", "2026-04-30", "1000.00", "1000.00",
		"2026-04-05 -10.00 Food", "2026-04-20 10.00 Pay"))
	months := []struct{ name, start, end string }{
		{"jan", "2026-01-01", "2026-01-31"},
		{"feb", "2026-02-01", "2026-02-28"},
		{"mar", "2026-03-01", "2026-03-31"},
	}
	ids := map[string]int64{}
	for _, m := range months {
		ext := printedBank(m.start, m.end, "900.00", "900.00",
			m.start[:8]+"05 -10.00 Food", m.start[:8]+"20 10.00 Pay")
		doc := ingestion.Document{Filename: m.name + ".pdf", MIME: "application/pdf", Data: []byte("%PDF-1.4 waiting " + m.name)}
		view := stagedDocument(t, b.svc, b.uid, b.aid, doc, ext, false)
		ids[m.name] = view.ID
	}
	active, err := b.svc.ListActiveImportJobs(t.Context(), b.uid, b.aid)
	if err != nil || len(active) != 3 {
		t.Fatalf("active = %d err=%v, want 3", len(active), err)
	}
	for _, v := range active {
		if v.Summary == nil || v.Summary.State != service.ImportStateReady {
			t.Fatalf("%s summary = %+v, want ready", v.FileName, v.Summary)
		}
		if len(v.Summary.Differences) == 0 {
			t.Fatalf("%s has no difference to defer: %+v", v.FileName, v.Summary)
		}
		for _, d := range v.Summary.Differences {
			if !d.Deferred {
				t.Errorf("%s difference %+v, want deferred while the other months wait", v.FileName, d)
			}
		}
		opened, err := b.svc.GetImportJob(t.Context(), b.uid, v.ID)
		if err != nil || opened.Preview == nil || opened.Preview.Balance == nil {
			t.Fatalf("open %s: %+v err=%v", v.FileName, opened, err)
		}
		for _, d := range opened.Preview.Balance.Differences {
			if !d.Deferred {
				t.Errorf("%s preview difference %+v, want deferred", v.FileName, d)
			}
		}
		if opened.Summary == nil || opened.Summary.State != service.ImportStateReady {
			t.Errorf("%s stays ready: %+v", v.FileName, opened.Summary)
		}
	}
	if _, err := b.svc.DiscardImportJob(t.Context(), b.uid, ids["feb"]); err != nil {
		t.Fatal(err)
	}
	active, err = b.svc.ListActiveImportJobs(t.Context(), b.uid, b.aid)
	if err != nil || len(active) != 2 {
		t.Fatalf("active after discard = %d err=%v, want 2", len(active), err)
	}
	shown := false
	for _, v := range active {
		for _, d := range v.Summary.Differences {
			if !d.Deferred && d.MissingFrom != nil && d.MissingTo != nil {
				shown = true
				if v.ID == ids["jan"] && d.MissingFrom.Format(time.DateOnly) != "2026-02-01" {
					t.Errorf("gap after discard = %v..%v, want it to start Feb 1", d.MissingFrom, d.MissingTo)
				}
			}
		}
	}
	if !shown {
		t.Errorf("after discarding the middle file no uncovered gap is shown: %+v", active)
	}
}

// Acceptance 7: saving three Ready statements in one pass leaves the same
// balance as saving each on its own.
func TestProvenRows_SaveThreeReadyMatchesOneByOne(t *testing.T) {
	months := []struct{ name, start, end string }{
		{"jan", "2026-01-01", "2026-01-31"},
		{"feb", "2026-02-01", "2026-02-28"},
		{"mar", "2026-03-01", "2026-03-31"},
	}
	stagedAll := func(t *testing.T) (*statementBook, map[string]int64) {
		b := newStatementBook(t)
		ids := map[string]int64{}
		for _, m := range months {
			ext := printedBank(m.start, m.end, "1000.00", "1000.00",
				m.start[:8]+"05 -10.00 Food", m.start[:8]+"20 10.00 Pay")
			doc := ingestion.Document{Filename: m.name + ".pdf", MIME: "application/pdf", Data: []byte("%PDF-1.4 save " + m.name)}
			view := stagedDocument(t, b.svc, b.uid, b.aid, doc, ext, false)
			if view.Summary == nil || view.Summary.State != service.ImportStateReady {
				t.Fatalf("%s summary = %+v, want ready", m.name, view.Summary)
			}
			ids[m.name] = view.ID
		}
		return b, ids
	}
	batch, batchIDs := stagedAll(t)
	for _, m := range months {
		fresh, err := batch.svc.GetImportJob(context.Background(), batch.uid, batchIDs[m.name])
		if err != nil || fresh.Preview == nil {
			t.Fatalf("fresh %s: %+v err=%v", m.name, fresh, err)
		}
		if fresh.Summary == nil || fresh.Summary.State != service.ImportStateReady {
			t.Fatalf("fresh %s summary = %+v, want ready", m.name, fresh.Summary)
		}
		if _, err := batch.svc.Reviewing(service.ImportReview{Version: fresh.Preview.Version}).CommitJob(context.Background(), batch.uid, batchIDs[m.name], nil); err != nil {
			t.Fatalf("commit %s: %v", m.name, err)
		}
	}
	one, oneIDs := stagedAll(t)
	for _, m := range months {
		fresh, err := one.svc.GetImportJob(context.Background(), one.uid, oneIDs[m.name])
		if err != nil || fresh.Preview == nil {
			t.Fatalf("fresh %s: %+v err=%v", m.name, fresh, err)
		}
		if _, err := one.svc.Reviewing(service.ImportReview{Version: fresh.Preview.Version}).CommitJob(context.Background(), one.uid, oneIDs[m.name], nil); err != nil {
			t.Fatalf("commit one %s: %v", m.name, err)
		}
	}
	if !batch.total().Equal(one.total()) || !batch.total().Equal(decimal.RequireFromString("1000")) {
		t.Fatalf("batch balance = %s, one-by-one = %s, want 1000", batch.total(), one.total())
	}
}

// Acceptance 1-3 end to end: the model reads a statement whose three days print
// the date once, and the import list marks it Ready; a wrong amount or a wrong
// date makes it Needs a look with the notice pointing at that row.
func TestProvenRows_DatedOnceStatementReadyAndMutationsNeedLook(t *testing.T) {
	text := strings.Join([]string{
		"Opening balance                     1,000.00",
		"03/01/2026  ATM Withdrawal            -40.00    960.00",
		"            Ref 100100",
		"            Northside Market          -25.50    934.50",
		"            REF: 552210",
		"03/02/2026  Payroll Deposit          +500.00  1,434.50",
		"            Ref 200200",
		"            Electric Company         -120.00  1,314.50",
		"            Ref 300300",
		"            Coffee Shop                -4.50  1,310.00",
		"03/03/2026  Rent Payment             -700.00    610.00",
		"            REF 400400",
		"            Refund Store              +12.00    622.00",
		"            Ref 500500",
		"            Phone Bill                -60.00    562.00",
		"Closing balance                       562.00",
	}, "\n")
	doc := ingestion.Document{
		Filename: "dated-once.pdf", MIME: "application/pdf", Data: []byte("%PDF-1.4 dated once"),
		PDF: &ingestion.PDFAnalysis{Pages: []ingestion.PDFPage{{Number: 1, Text: text}}},
	}
	rows := func(change func([]map[string]any)) []map[string]any {
		list := []map[string]any{
			{"date": "2026-03-01", "amount": "-40.00", "description": "ATM Withdrawal"},
			{"date": "2026-03-01", "amount": "-25.50", "description": "Northside Market"},
			{"date": "2026-03-02", "amount": "500.00", "description": "Payroll Deposit"},
			{"date": "2026-03-02", "amount": "-120.00", "description": "Electric Company"},
			{"date": "2026-03-02", "amount": "-4.50", "description": "Coffee Shop"},
			{"date": "2026-03-03", "amount": "-700.00", "description": "Rent Payment"},
			{"date": "2026-03-03", "amount": "12.00", "description": "Refund Store"},
			{"date": "2026-03-03", "amount": "-60.00", "description": "Phone Bill"},
		}
		for _, r := range list {
			r["confidence"], r["page"] = 1, 1
		}
		if change != nil {
			change(list)
		}
		return list
	}
	for _, tc := range []struct {
		name       string
		change     func([]map[string]any)
		wantState  string
		wantNotice string
	}{
		{"as printed", nil, service.ImportStateReady, ""},
		{"one amount wrong", func(rows []map[string]any) { rows[4]["amount"] = "-45.00" }, service.ImportStateNeedsLook, "source_mismatch"},
		{"one date wrong", func(rows []map[string]any) { rows[4]["date"] = "2026-03-03" }, service.ImportStateNeedsLook, "source_date_mismatch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			answer, err := json.Marshal(map[string]any{
				"statement": map[string]any{
					"institution": "Example Bank", "account_type": "checking", "account_last4": "****6789",
					"currency": "USD", "period_start": "2026-03-01", "period_end": "2026-03-31",
					"closing_date": "2026-03-31", "page_count": 1,
				},
				"pages":           []any{map[string]any{"page": 1, "kind": "transactions", "rows_count": 8, "complete": true}},
				"rows":            rows(tc.change),
				"summary":         map[string]any{"opening": "1000.00", "net": "-438.00", "closing": "562.00"},
				"closing_balance": "562.00", "statement_date": "2026-03-31",
			})
			if err != nil {
				t.Fatal(err)
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{
					"finish_reason": "stop",
					"message":       map[string]any{"role": "assistant", "content": string(answer)},
				}}})
			}))
			defer srv.Close()
			svc, uid, acct, g := newAtomicImportSvc(t)
			if err := g.Model(&model.Account{}).Where("id = ?", acct).Update("last_four", "6789").Error; err != nil {
				t.Fatal(err)
			}
			extractor, err := aiNewExtractor(t, srv.URL)
			if err != nil {
				t.Fatal(err)
			}
			now := time.Now().UTC()
			job, _, err := svc.StartStatementExtraction(t.Context(), uid, acct, 0, doc, &now, "cfg", false)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := svc.CompleteExtraction(t.Context(), uid, job.ID, doc, extractor); err != nil {
				t.Fatal(err)
			}
			view, err := svc.GetImportJob(t.Context(), uid, job.ID)
			if err != nil {
				t.Fatal(err)
			}
			if view.Summary == nil || view.Summary.State != tc.wantState {
				t.Fatalf("summary = %+v, want %s", view.Summary, tc.wantState)
			}
			if tc.wantNotice == "" {
				if view.Summary.Reason != "" || len(view.Statement.Issues) != 0 {
					t.Fatalf("ready statement has issues: summary=%+v issues=%+v", view.Summary, view.Statement.Issues)
				}
				if view.Statement.AccountLastFour != "6789" {
					t.Errorf("account = %q, want 6789", view.Statement.AccountLastFour)
				}
				return
			}
			found := false
			for _, issue := range view.Statement.Issues {
				if issue.Code == tc.wantNotice && strings.Contains(issue.Message, "Line 5") {
					found = true
				}
			}
			if !found {
				t.Errorf("issues = %+v, want %s naming line 5", view.Statement.Issues, tc.wantNotice)
			}
		})
	}
}

// Statements that were read rightly are Ready however they print dates and
// signs: only a line whose day is certain can say that a row's date is wrong,
// and a card prints a payment as negative.
func TestProvenRows_OtherPrintedLayoutsStayReady(t *testing.T) {
	row := func(date, amount, description string) map[string]any {
		return map[string]any{"date": date, "amount": amount, "description": description, "confidence": 1, "page": 1}
	}
	for _, tc := range []struct {
		name, account, opening, closing string
		lines                           []string
		rows                            []any
	}{
		{"dates in continuation lines and descriptions", "checking", "100.00", "75.00", []string{
			"03/01  Card purchase STORE A                     -12.00   88.00",
			"       authorized on 02/27 ref 123",
			"       02/27",
			"       02/27 promotion note",
			"       PURCHASE 02/27 STORE B                     -8.00   80.00",
			"       Card purchase STORE C                      -5.00   75.00",
		}, []any{
			row("2026-03-01", "-12.00", "Card purchase STORE A"),
			row("2026-03-01", "-8.00", "PURCHASE 02/27 STORE B"),
			row("2026-03-01", "-5.00", "Card purchase STORE C"),
		}},
		{"check number before the date", "checking", "100.00", "30.00", []string{
			"03/01  Coffee Shop      -10.00",
			"Checks paid",
			"1023   03/05   50.00",
			"1024   03/09   10.00",
		}, []any{
			row("2026-03-01", "-10.00", "Coffee Shop"),
			row("2026-03-05", "-50.00", "Check 1023"),
			row("2026-03-09", "-10.00", "Check 1024"),
		}},
		{"date on a line of its own", "checking", "100.00", "70.00", []string{
			"03/01  Coffee Shop      -10.00",
			"03/05",
			"Book Store              -15.00",
			"Bakery                   -5.00",
		}, []any{
			row("2026-03-01", "-10.00", "Coffee Shop"),
			row("2026-03-05", "-15.00", "Book Store"),
			row("2026-03-05", "-5.00", "Bakery"),
		}},
		{"amount wrapped below the date", "checking", "100.00", "75.00", []string{
			"03/01  Coffee Shop      -10.00",
			"03/05  Book Store",
			"       Main Street      -15.00",
		}, []any{
			row("2026-03-01", "-10.00", "Coffee Shop"),
			row("2026-03-05", "-15.00", "Book Store Main Street"),
		}},
		{"card payment printed as negative", "credit_card", "1000.00", "512.00", []string{
			"03/01  Payment - thank you     -500.00",
			"03/02  Coffee Shop               12.00",
		}, []any{
			row("2026-03-01", "500.00", "Payment - thank you"),
			row("2026-03-02", "-12.00", "Coffee Shop"),
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			closing := tc.closing
			if tc.account == "credit_card" {
				closing = "-" + closing
			}
			answer, err := json.Marshal(map[string]any{
				"statement": map[string]any{
					"institution": "Example Bank", "account_type": tc.account, "currency": "USD",
					"period_start": "2026-03-01", "period_end": "2026-03-31", "closing_date": "2026-03-31", "page_count": 1,
				},
				"pages":           []any{map[string]any{"page": 1, "kind": "transactions", "rows_count": len(tc.rows), "complete": true}},
				"rows":            tc.rows,
				"summary":         map[string]any{"opening": tc.opening, "closing": tc.closing},
				"closing_balance": closing, "statement_date": "2026-03-31",
			})
			if err != nil {
				t.Fatal(err)
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{
					"finish_reason": "stop",
					"message":       map[string]any{"role": "assistant", "content": string(answer)},
				}}})
			}))
			defer srv.Close()
			doc := ingestion.Document{
				Filename: "layout.pdf", MIME: "application/pdf", Data: []byte("%PDF-1.4 " + tc.name),
				PDF: &ingestion.PDFAnalysis{Pages: []ingestion.PDFPage{{Number: 1, Text: strings.Join(tc.lines, "\n")}}},
			}
			svc, uid, acct, g := newCardImportSvc(t, tc.account)
			// The owner has said what a card payment is, so no question is open.
			transfer := categorySlugID(t, g, "transfer")
			rule := model.CategorizationRule{UserID: uid, Pattern: "Payment - thank you", MatchType: "contains", CategoryID: &transfer, IsActive: true}
			if err := g.Create(&rule).Error; err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { g.Unscoped().Delete(&model.CategorizationRule{}, rule.ID) })
			extractor, err := aiNewExtractor(t, srv.URL)
			if err != nil {
				t.Fatal(err)
			}
			now := time.Now().UTC()
			job, _, err := svc.StartStatementExtraction(t.Context(), uid, acct, 0, doc, &now, "cfg", false)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := svc.CompleteExtraction(t.Context(), uid, job.ID, doc, extractor); err != nil {
				t.Fatal(err)
			}
			view, err := svc.GetImportJob(t.Context(), uid, job.ID)
			if err != nil {
				t.Fatal(err)
			}
			if view.Summary == nil || view.Summary.State != service.ImportStateReady || view.Summary.Reason != "" {
				t.Fatalf("summary = %+v, want ready; issues=%+v", view.Summary, view.Statement.Issues)
			}
			if view.Preview == nil || len(view.Preview.Rows) != len(tc.rows) {
				t.Fatalf("preview = %+v, want %d rows", view.Preview, len(tc.rows))
			}
		})
	}
}
