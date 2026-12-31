package ai

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

func dec(t *testing.T, s string) decimal.Decimal {
	t.Helper()
	d, err := decimal.NewFromString(s)
	if err != nil {
		t.Fatalf("bad decimal %q: %v", s, err)
	}
	return d
}

const lotsStatement = `{"statement":{"account_type":"brokerage","currency":"USD","page_count":1},
	"pages":[{"page":1,"kind":"holdings","rows_count":0,"complete":true}],
	"summary":{"opening":"0.00","closing":"0.00"},"statement_date":"2026-06-30",
	"positions":[
		{"symbol":"ACME","name":"Acme Robotics Inc","asset_kind":"equity","quantity":"10.125","price":"100.00","value":"1012.50","as_of":"2026-06-30","opening":"10.125","lot":"Lot A","confidence":0.98},
		{"symbol":"ACME","name":"Acme Robotics Inc","asset_kind":"equity","quantity":"20.25","price":"100.00","value":"2025.00","as_of":"2026-06-30","opening":"20.25","lot":"Lot B","confidence":0.98},
		{"symbol":"ACME","name":"Acme Robotics Inc","asset_kind":"equity","quantity":"3.5","price":"100.00","value":"350.00","as_of":"2026-06-30","opening":"3.5","lot":"Lot C","confidence":0.98}
	]}`

func issuesOfCode(ext *ingestion.Extraction, code string) []ingestion.StatementIssue {
	var out []ingestion.StatementIssue
	for _, i := range ext.Statement.Issues {
		if i.Code == code {
			out = append(out, i)
		}
	}
	return out
}

// Acceptance 1: a holding printed in several lots is copied lot by lot and the
// code adds quantity, value and opening into one holding.
func TestStatementPositions_LotsAddUp(t *testing.T) {
	ext := readAnswer(t, lotsStatement)
	if len(ext.Positions) != 1 {
		t.Fatalf("positions = %+v, want one holding for ACME", ext.Positions)
	}
	p := ext.Positions[0]
	if p.Symbol != "ACME" || !p.Valid() || !p.Quantity.Equal(dec(t, "33.875")) {
		t.Errorf("position = %+v, want ACME quantity 33.875", p)
	}
	if p.Value == nil || !p.Value.Equal(dec(t, "3387.50")) {
		t.Errorf("value = %v, want 3387.50", p.Value)
	}
	if p.Opening == nil || !p.Opening.Equal(dec(t, "33.875")) {
		t.Errorf("opening = %v, want 33.875", p.Opening)
	}
	if issues := issuesOfCode(ext, "positions_total"); len(issues) != 0 {
		t.Errorf("unexpected total issues: %+v", issues)
	}
}

// Acceptance 2: a printed total is copied and checked against the sum of lots.
func TestStatementPositions_PrintedTotalCheck(t *testing.T) {
	withTotal := func(total string) string {
		return strings.Replace(lotsStatement, `"positions":[`,
			`"position_totals":[{"symbol":"ACME","quantity":"`+total+`"}],"positions":[`, 1)
	}
	t.Run("matches", func(t *testing.T) {
		ext := readAnswer(t, withTotal("33.875"))
		if len(ext.Positions) != 1 || !ext.Positions[0].Quantity.Equal(dec(t, "33.875")) {
			t.Fatalf("positions = %+v", ext.Positions)
		}
		if issues := issuesOfCode(ext, "positions_total"); len(issues) != 0 {
			t.Errorf("matching printed total produced issues %+v", issues)
		}
		if len(ext.Statement.Issues) != 0 {
			t.Errorf("issues = %+v, want none", ext.Statement.Issues)
		}
	})
	t.Run("differs", func(t *testing.T) {
		ext := readAnswer(t, withTotal("34.875"))
		issues := issuesOfCode(ext, "positions_total")
		if len(issues) != 1 {
			t.Fatalf("issues = %+v, want one positions_total", ext.Statement.Issues)
		}
		msg := issues[0].Message
		for _, want := range []string{"34.875", "33.875", "1"} {
			if !strings.Contains(msg, want) {
				t.Errorf("message %q lacks %q", msg, want)
			}
		}
		if ext.Positions[0].Quantity.String() != "33.875" {
			t.Errorf("position quantity = %s, want summed 33.875 kept", ext.Positions[0].Quantity)
		}
	})
	t.Run("no printed total", func(t *testing.T) {
		ext := readAnswer(t, lotsStatement)
		if issues := issuesOfCode(ext, "positions_total"); len(issues) != 0 {
			t.Errorf("missing printed total produced issues %+v", issues)
		}
	})
}

// Overlay: two grants printed under the same plan name with the same size and
// figures are two lots of one holding.
func TestStatementPositions_SamePlanNameLotsAddUp(t *testing.T) {
	raw := `{"statement":{"account_type":"brokerage","currency":"USD","page_count":1},
		"pages":[{"page":1,"kind":"holdings","rows_count":0,"complete":true}],
		"summary":{"opening":"0.00","closing":"0.00"},"statement_date":"2026-06-30",
		"position_totals":[{"symbol":"ACME","quantity":"50"}],
		"positions":[
			{"symbol":"ACME","name":"Acme Robotics Inc","asset_kind":"equity","quantity":"25","price":"40.00","value":"1000.00","as_of":"2026-06-30","opening":"25","lot":"RSU Plan","confidence":0.98},
			{"symbol":"ACME","name":"Acme Robotics Inc","asset_kind":"equity","quantity":"25","price":"40.00","value":"1000.00","as_of":"2026-06-30","opening":"25","lot":"RSU Plan","confidence":0.98}
		]}`
	ext := readAnswer(t, raw)
	if len(ext.Positions) != 1 || !ext.Positions[0].Quantity.Equal(dec(t, "50")) {
		t.Fatalf("positions = %+v, want one ACME holding of 50", ext.Positions)
	}
	p := ext.Positions[0]
	if p.Value == nil || !p.Value.Equal(dec(t, "2000")) || p.Opening == nil || !p.Opening.Equal(dec(t, "50")) {
		t.Errorf("position = %+v, want value 2000 and opening 50", p)
	}
	if issues := issuesOfCode(ext, "positions_total"); len(issues) != 0 {
		t.Errorf("issues = %+v, want printed total 50 accepted", issues)
	}
}

// Acceptance 3: a split copies the printed before/after units, and the code
// subtracts them; a printed change is copied as it is.
func TestStatementRows_SplitUnits(t *testing.T) {
	row := func(extra string) string {
		return `{"statement":{"account_type":"brokerage","page_count":1},
			"pages":[{"page":1,"kind":"transactions","rows_count":1,"complete":true}],
			"rows":[{"date":"2026-06-15","activity":"split","symbol":"XYZ","asset_kind":"equity","quantity":"","description":"Stock Split","page":1,` + extra + `}]}`
	}
	for _, tc := range []struct{ name, extra, want string }{
		{"before and after", `"split_before":"10","split_after":"40"`, "30"},
		{"printed change used", `"quantity":"30"`, "30"},
		{"printed change wins", `"quantity":"30","split_before":"10","split_after":"40"`, "30"},
		{"reverse split", `"split_before":"40","split_after":"10"`, "-30"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ext := readAnswer(t, row(tc.extra))
			if len(ext.Rows) != 1 {
				t.Fatalf("rows = %+v", ext.Rows)
			}
			r := ext.Rows[0]
			if !r.Valid() || r.Activity != "split" || !r.Amount.Equal(dec(t, tc.want)) {
				t.Errorf("row = %+v, want valid split amount %s", r, tc.want)
			}
		})
	}
}

// Acceptance 4: a trade whose gross amount and fees are printed apart is added
// up by the code; a printed net amount is used as printed.
func TestStatementRows_TradeMoney(t *testing.T) {
	raw := func(rows string) string {
		return `{"statement":{"account_type":"brokerage","currency":"USD","page_count":1},
			"pages":[{"page":1,"kind":"transactions","rows_count":3,"complete":true}],
			"rows":[` + rows + `]}`
	}
	fee := `"trade_amount":"1000.00","trade_fees":["1.25"]`
	for _, tc := range []struct {
		name, row, want string
	}{
		{"sell gross and fee", `{"date":"2026-06-10","activity":"sell","symbol":"SOLD","asset_kind":"equity","quantity":"-10","description":"Sell SOLD","page":1,` + fee + `}`, "998.75"},
		{"buy gross and fee", `{"date":"2026-06-11","activity":"buy","symbol":"BUYT","asset_kind":"equity","quantity":"10","description":"Buy BUYT","page":1,` + fee + `}`, "-1001.25"},
		{"sell two printed fees", `{"date":"2026-06-10","activity":"sell","symbol":"SOLD","asset_kind":"equity","quantity":"-10","description":"Sell SOLD","page":1,"trade_amount":"1000.00","trade_fees":["1.00","0.25"],"trade_taxes":[]}`, "998.75"},
		{"sell fee and tax", `{"date":"2026-06-10","activity":"sell","symbol":"SOLD","asset_kind":"equity","quantity":"-10","description":"Sell SOLD","page":1,"trade_amount":"1000.00","trade_fees":["1.00"],"trade_taxes":["0.25"]}`, "998.75"},
		{"printed net used", `{"date":"2026-06-10","activity":"sell","symbol":"SOLD","asset_kind":"equity","quantity":"-10","amount":"997.00","description":"Sell SOLD","page":1,` + fee + `}`, "997.00"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ext := readAnswer(t, raw(tc.row))
			if len(ext.Rows) != 1 {
				t.Fatalf("rows = %+v", ext.Rows)
			}
			r := ext.Rows[0]
			if !r.Valid() || r.Cash == nil || !r.Cash.Equal(dec(t, tc.want)) {
				t.Errorf("row = %+v cash=%v, want valid cash %s", r, r.Cash, tc.want)
			}
		})
	}
}

// Acceptance 5: escrow and mortgage insurance printed apart are copied apart
// and added into escrow for the terms and each payment; one alone stays that one.
func TestLoanAnswers_EscrowAndPMISum(t *testing.T) {
	answer := func(escrow, pmi, payEscrow, payPMI string) string {
		loan := `"principal_and_interest":"2000.00","effective_on":"2026-09-01"`
		if escrow != "" {
			loan += `,"escrow":"` + escrow + `"`
		}
		if pmi != "" {
			loan += `,"mortgage_insurance":"` + pmi + `"`
		}
		pay := `"date":"2026-08-15","total":"2845.30","principal":"1000.00","interest":"1500.00"`
		if payEscrow != "" {
			pay += `,"escrow":"` + payEscrow + `"`
		}
		if payPMI != "" {
			pay += `,"mortgage_insurance":"` + payPMI + `"`
		}
		return `{"statement":{"account_type":"loan","currency":"USD","page_count":1},
			"pages":[{"page":1,"kind":"transactions","rows_count":1,"complete":true}],
			"rows":[{"date":"2026-08-15","amount":"1000.00","description":"Payment Received","page":1}],
			"closing_balance":"-399000.00","statement_date":"2026-08-31",
			"loan":{` + loan + `,"payments":[{` + pay + `}]}}`
	}
	for _, tc := range []struct {
		name, escrow, pmi, payEscrow, payPMI, wantEscrow string
	}{
		{"both printed apart", "300.10", "45.20", "300.10", "45.20", "345.30"},
		{"only escrow", "300.10", "", "300.10", "", "300.10"},
		{"only mortgage insurance", "", "45.20", "", "45.20", "45.20"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ext := readAnswer(t, answer(tc.escrow, tc.pmi, tc.payEscrow, tc.payPMI))
			if ext.Loan == nil {
				t.Fatalf("no loan")
			}
			want := dec(t, tc.wantEscrow)
			if ext.Loan.Escrow == nil || !ext.Loan.Escrow.Equal(want) {
				t.Errorf("term escrow = %v, want %s", ext.Loan.Escrow, tc.wantEscrow)
			}
			if len(ext.Loan.Payments) != 1 {
				t.Fatalf("payments = %+v", ext.Loan.Payments)
			}
			p := ext.Loan.Payments[0]
			if p.Escrow == nil || !p.Escrow.Equal(want) {
				t.Errorf("payment escrow = %v, want %s", p.Escrow, tc.wantEscrow)
			}
			if p.Principal == nil || !p.Principal.Equal(dec(t, "1000.00")) {
				t.Errorf("payment principal = %v, want unchanged 1000.00", p.Principal)
			}
		})
	}
}

type positionsPartServer struct {
	pages, rows int
	mu          sync.Mutex
	asked       []string
}

var partPagesRE = regexp.MustCompile(`cover only pages? (\d+)(?: to (\d+))?`)

func (s *positionsPartServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var body struct {
		Messages []struct{ Content json.RawMessage }
	}
	_ = json.Unmarshal(raw, &body)
	var parts []struct{ Text string }
	_ = json.Unmarshal(body.Messages[len(body.Messages)-1].Content, &parts)
	prompt := parts[len(parts)-1].Text
	if strings.Contains(prompt, `"repeats"`) {
		writeOpenAIReply(w, "stop", `{"repeats":[]}`)
		return
	}
	first, last := 1, s.pages
	if m := partPagesRE.FindStringSubmatch(prompt); m != nil {
		first, _ = strconv.Atoi(m[1])
		last = first
		if m[2] != "" {
			last, _ = strconv.Atoi(m[2])
		}
	}
	s.mu.Lock()
	s.asked = append(s.asked, fmt.Sprintf("%d-%d", first, last))
	s.mu.Unlock()
	answer := map[string]any{}
	var pages []map[string]any
	var rows []map[string]any
	for p := first; p <= last; p++ {
		pages = append(pages, map[string]any{"page": p, "kind": "transactions", "rows_count": s.rows, "complete": true})
		for i := 1; i <= s.rows; i++ {
			text := fmt.Sprintf("Shop P%dR%d", p, i)
			rows = append(rows, map[string]any{"date": "2026-05-15", "amount": "-1.00", "description": text, "confidence": 0.9, "page": p, "source_text": text})
		}
	}
	answer["pages"], answer["rows"] = pages, rows
	// The facts part reads the whole document and lists the holding once. A
	// later part also returning what its page prints must not add it again.
	answer["positions"] = []map[string]any{{"symbol": "ACME", "name": "Acme Robotics Inc", "asset_kind": "equity",
		"quantity": "33.875", "price": "100.00", "value": "3387.50", "as_of": "2026-06-30", "opening": "33.875", "confidence": 0.98}}
	if first == 1 {
		answer["statement"] = map[string]any{"institution": "Example Brokerage", "account_type": "brokerage", "currency": "USD", "page_count": s.pages}
		answer["summary"] = map[string]any{"opening": "1000.00", "closing": "940.00"}
		answer["statement_date"] = "2026-06-30"
		answer["position_totals"] = []map[string]any{{"symbol": "ACME", "quantity": "33.875"}}
	}
	text, _ := json.Marshal(answer)
	writeOpenAIReply(w, "stop", string(text))
}

// Overlay: in a statement read in parts, a holding without a lot name printed
// on two pages is read once by the facts part and is not added twice.
func TestStatementPositions_PartsReadOnceWithoutDoubling(t *testing.T) {
	waits := retryWaits
	retryWaits = nil
	t.Cleanup(func() { retryWaits = waits })
	server := &positionsPartServer{pages: 6, rows: 10}
	srv := httptest.NewServer(server)
	t.Cleanup(srv.Close)
	ext, err := reader(NewDocumentExtractor(&service.ResolvedProvider{Provider: "openai", Endpoint: srv.URL, Model: "synthetic"})).Extract(t.Context(), longStatement(6, 10))
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(server.asked)
	if got := strings.Join(server.asked, " "); got != "1-4 5-6" {
		t.Errorf("asked for pages %s, want two parts", got)
	}
	if len(ext.Positions) != 1 {
		t.Fatalf("positions = %+v, want one ACME holding", ext.Positions)
	}
	if p := ext.Positions[0]; !p.Quantity.Equal(dec(t, "33.875")) || p.Value == nil || !p.Value.Equal(dec(t, "3387.50")) || p.Opening == nil || !p.Opening.Equal(dec(t, "33.875")) {
		t.Errorf("position = %+v, want ACME 33.875 once", p)
	}
	if issues := issuesOfCode(ext, "positions_total"); len(issues) != 0 {
		t.Errorf("issues = %+v, want matching total accepted", issues)
	}
}

// Overlay: a photo read uses the same rule as a PDF.
func TestStatementPositions_PhotoUsesSameRule(t *testing.T) {
	var parsed documentExtraction
	if err := json.Unmarshal([]byte(lotsStatement), &parsed); err != nil {
		t.Fatal(err)
	}
	ext, err := buildExtraction(&parsed, "photo", ingestion.Document{}, "photo")
	if err != nil {
		t.Fatal(err)
	}
	if len(ext.Positions) != 1 || !ext.Positions[0].Quantity.Equal(dec(t, "33.875")) {
		t.Fatalf("positions = %+v, want one summed ACME holding", ext.Positions)
	}
}

// Acceptance 5: when a raw printed part is missing, the figure stays empty
// instead of being guessed.
func TestStatementRows_MissingRawFigureStaysEmpty(t *testing.T) {
	row := func(fields string) *ingestion.Extraction {
		return readAnswer(t, `{"statement":{"account_type":"brokerage","page_count":1},
			"pages":[{"page":1,"kind":"transactions","rows_count":1,"complete":true}],
			"rows":[{`+fields+`}]}`)
	}
	t.Run("split missing after", func(t *testing.T) {
		ext := row(`"date":"2026-06-15","activity":"split","symbol":"XYZ","split_before":"10","description":"Stock Split","page":1`)
		if len(ext.Rows) != 1 || ext.Rows[0].Valid() || ext.Rows[0].Err == "" {
			t.Errorf("row = %+v, want an error row with no guessed units", ext.Rows)
		}
	})
	t.Run("trade missing trade amount", func(t *testing.T) {
		ext := row(`"date":"2026-06-10","activity":"sell","symbol":"SOLD","quantity":"-10","trade_fees":["1.25"],"description":"Sell SOLD","page":1`)
		if len(ext.Rows) != 1 || ext.Rows[0].Cash != nil {
			t.Errorf("row = %+v, want no guessed money", ext.Rows)
		}
		if !slices.ContainsFunc(ext.Statement.Issues, func(i ingestion.StatementIssue) bool { return i.Code == "sold_without_money" }) {
			t.Errorf("issues = %+v, want the existing units-only handling", ext.Statement.Issues)
		}
	})
}

// Acceptance 6 rule: the prompt no longer asks the model to add, subtract or
// otherwise work out a figure, and keeps self-checks only for missed lines.
func TestStatementPrompt_ModelCopiesOnly(t *testing.T) {
	for _, gone := range []string{
		"sum of all its lots and plans",
		"summed like quantity",
		"its quantity is only the units that it added or took away, never the new total",
		"The amount of a buy or sell is the money after its fees and taxes",
		"including mortgage insurance (PMI) when printed on its own line",
		"Mortgage insurance (PMI) printed on its own line belongs in escrow",
	} {
		if strings.Contains(statementSystemPrompt, gone) {
			t.Errorf("statement prompt still asks the model to work out a figure: %q", gone)
		}
	}
	for _, want := range []string{
		"Never add or sum the lots yourself",
		"split_before",
		"split_after",
		"trade_amount",
		"trade_fees",
		"mortgage_insurance",
		"position_totals",
		"never change or invent a figure",
	} {
		if !strings.Contains(statementSystemPrompt, want) {
			t.Errorf("statement prompt is missing %q", want)
		}
	}
	props := statementFormat()["properties"].(map[string]any)
	pos := props["positions"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)
	for _, field := range []string{"lot"} {
		if _, ok := pos[field]; !ok {
			t.Errorf("positions format lacks %q", field)
		}
	}
	rows := props["rows"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)
	for _, field := range []string{"split_before", "split_after", "trade_amount", "trade_fees", "trade_taxes"} {
		if _, ok := rows[field]; !ok {
			t.Errorf("rows format lacks %q", field)
		}
	}
	loan := props["loan"].(map[string]any)["properties"].(map[string]any)
	if _, ok := loan["mortgage_insurance"]; !ok {
		t.Error("loan format lacks mortgage_insurance")
	}
	pay := loan["payments"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)
	if _, ok := pay["mortgage_insurance"]; !ok {
		t.Error("loan.payments format lacks mortgage_insurance")
	}
	if props["position_totals"] == nil {
		t.Error("format lacks position_totals")
	}
}
