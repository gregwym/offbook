package ai

import (
	"cmp"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/gregwym/offbook/backend/internal/service/ingestion"
	"github.com/gregwym/offbook/backend/internal/testutil/planstatement"
)

// readInvented reads an invented statement in parts. change alters the rows
// that the model answers.
func readInvented(t *testing.T, s *planstatement.Statement, change func([]planstatement.Row) []planstatement.Row) *ingestion.Extraction {
	t.Helper()
	srv := httptest.NewServer(&planstatement.Model{Statement: s, Reader: func(first, last int) string {
		if change == nil {
			return s.Answer(first, last)
		}
		changed := *s
		changed.Rows = map[int][]planstatement.Row{}
		for page, rows := range s.Rows {
			changed.Rows[page] = change(slices.Clone(rows))
		}
		return changed.Answer(first, last)
	}})
	t.Cleanup(srv.Close)
	ext, err := NewOpenAIExtractor(OpenAIConfig{BaseURL: srv.URL}, "invented", nil, true).Extract(t.Context(), s.Document())
	if err != nil {
		t.Fatal(err)
	}
	return ext
}

func TestReadStatement_EveryAssetAddsUp(t *testing.T) {
	for _, tc := range []struct {
		name  string
		s     *planstatement.Statement
		rows  int
		named string // the security that has no ticker
	}{
		{"a stock plan", planstatement.New(planstatement.Northwind), 98, ""},
		{"a stock plan that prints only the name", planstatement.New(planstatement.Halden), 98, "Halden Marine Holdings plc"},
		{"a brokerage account", planstatement.Brokerage(), 41, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ext := readInvented(t, tc.s, nil)
			if len(ext.Rows) != tc.rows || len(ext.Statement.Issues) != 0 {
				t.Errorf("%d rows with issues %+v, want %d and none", len(ext.Rows), ext.Statement.Issues, tc.rows)
			}
			for _, r := range ext.Rows {
				if !r.Valid() || r.Security != "" && r.Security != tc.named || r.Symbol != "" && tc.named != "" && r.Security == "" {
					t.Errorf("line %d = %+v", r.Line, r)
				}
			}
			checks := ingestion.CheckAssets(ext)
			if len(checks) != len(tc.s.Positions)+1 {
				t.Errorf("%d checks, want each of %d assets and the cash", len(checks), len(tc.s.Positions))
			}
			for _, c := range checks {
				if c.State != ingestion.AssetMatched {
					t.Errorf("%s is %s: %+v", cmp.Or(c.Asset, "cash"), c.State, c)
				}
			}
		})
	}
}

// A row that was missed, read twice or read wrongly shows as a difference of
// its asset. The rows stay as they were read.
func TestReadStatement_DifferenceIsNamed(t *testing.T) {
	without := func(text, activity string) func([]planstatement.Row) []planstatement.Row {
		return func(rows []planstatement.Row) []planstatement.Row {
			return slices.DeleteFunc(rows, func(r planstatement.Row) bool {
				description, _ := r["description"].(string)
				return strings.Contains(description, text) && (activity == "" || r["activity"] == activity)
			})
		}
	}
	for _, tc := range []struct {
		name   string
		change func([]planstatement.Row) []planstatement.Row
		rows   int
		want   string
	}{
		{"withheld units left out", without("Shares Withheld for Taxes RB41001000", ""), 97, "a difference of -25"},
		// The units of this release add up to nothing, but its money was paid out.
		{"a release that was sold at once left out", without("RB41001777", ""), 95, "The balance goes from 0 to 0, a change of 0, but the rows add up to -3482.35."},
		{"a release read twice", func(rows []planstatement.Row) []planstatement.Row {
			for _, r := range rows {
				if r["description"] == "Shares Released RB41001000" {
					return append(rows, r)
				}
			}
			return rows
		}, 99, "a difference of -64"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ext := readInvented(t, planstatement.New(planstatement.Northwind), tc.change)
			if len(ext.Rows) != tc.rows {
				t.Errorf("%d rows, want %d", len(ext.Rows), tc.rows)
			}
			if !slices.ContainsFunc(ext.Statement.Issues, func(i ingestion.StatementIssue) bool {
				return i.Code == "unbalanced" && strings.Contains(i.Message, tc.want)
			}) {
				t.Errorf("issues = %+v, want %q", ext.Statement.Issues, tc.want)
			}
		})
	}
}

func readAnswer(t *testing.T, answer string) *ingestion.Extraction {
	t.Helper()
	var parsed documentExtraction
	if err := json.Unmarshal([]byte(answer), &parsed); err != nil {
		t.Fatal(err)
	}
	ext, err := buildExtraction(&parsed, "pdf", ingestion.Document{}, "native_pdf")
	if err != nil {
		t.Fatal(err)
	}
	return ext
}

func TestReadStatement_RowsTakeTheTickerOfTheHoldings(t *testing.T) {
	ext := readAnswer(t, `{"statement":{"account_type":"brokerage","currency":"USD","page_count":1},"statement_date":"2026-06-30",
		"pages":[{"page":1,"kind":"transactions","rows_count":5,"complete":true}],
		"positions":[{"symbol":"NWRB","name":"Northwind Robotics Inc","asset_kind":"equity","quantity":"1,016","opening":"1,000","unvested":"30"},
			{"symbol":"Halden Marine Holdings","name":"Halden Marine Holdings","asset_kind":"equity","quantity":"5"}],
		"rows":[
			{"date":"2026-03-10","activity":"transfer","symbol":"Northwind Robotics","quantity":"10","reference":"G-1","page":1},
			{"date":"2026-03-10","activity":"transfer","symbol":"nwrb","quantity":"10","reference":"G-1","page":1},
			{"date":"2026-03-10","activity":"transfer","symbol":"NWRB","quantity":"-4","reference":"R-2","page":1},
			{"date":"2026-03-11","activity":"transfer","symbol":"Halden Marine Holdings","quantity":"5","reference":"R-3","page":1},
			{"date":"2026-03-12","activity":"dividend","symbol":"Halden Marine Holdings","amount":"3.50","description":"Dividend","page":1}]}`)
	type row struct{ symbol, security, kind, reference, description string }
	var got []row
	for _, r := range ext.Rows {
		got = append(got, row{r.Symbol, r.Security, r.AssetKind, r.Reference, r.Description})
	}
	want := []row{
		// Two like rows with one reference may be one event listed twice.
		{"NWRB", "", "equity", "G-1", ""}, {"NWRB", "", "equity", "G-1", ""}, {"NWRB", "", "equity", "R-2", ""},
		{"HALDEN-MARINE-HOLDINGS", "Halden Marine Holdings", "equity", "R-3", ""},
		{"", "", "", "", "Dividend Halden Marine Holdings"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("rows = %+v\nwant %+v", got, want)
	}
	if len(ext.Vesting) != 1 || ext.Vesting[0].Symbol != "NWRB" || ext.Vesting[0].UnvestedQuantity.String() != "30" {
		t.Errorf("not vested = %+v", ext.Vesting)
	}
	var states []string
	for _, c := range ingestion.CheckAssets(ext) {
		states = append(states, cmp.Or(c.Asset, "cash")+" "+c.State)
	}
	if want := []string{"NWRB matched", "Halden Marine Holdings unchecked", "cash unchecked"}; !slices.Equal(states, want) {
		t.Errorf("checks = %v, want %v", states, want)
	}
}

// A number that several entries share, such as that of a grant, is no
// transaction ID.
func TestReadStatement_SharedReferenceIsNoTransactionID(t *testing.T) {
	ext := readAnswer(t, `{"rows":[
		{"date":"2026-03-10","activity":"transfer","symbol":"NWRB","asset_kind":"equity","quantity":"10","reference":"G-1"},
		{"date":"2026-06-10","activity":"transfer","symbol":"NWRB","asset_kind":"equity","quantity":"10","reference":"G-1"},
		{"date":"2026-06-10","amount":"-5","description":"Fee","reference":"F-1"}]}`)
	if got := []string{ext.Rows[0].Reference, ext.Rows[1].Reference, ext.Rows[2].Reference}; !slices.Equal(got, []string{"", "", "F-1"}) {
		t.Errorf("references = %q", got)
	}
}

func TestReadStatement_IncompletePageSaysWhatWasRead(t *testing.T) {
	ext := readAnswer(t, `{"statement":{"account_type":"brokerage","page_count":2},
		"pages":[{"page":1,"kind":"transactions","rows_count":3,"complete":false},{"page":2,"complete":true}],
		"rows":[{"date":"2026-03-10","amount":"-5","description":"Fee","page":1},{"date":"2026-03-11","amount":"-6","description":"Fee","page":1},{"date":"smudged","amount":"-7","description":"Fee","page":1}]}`)
	if want := "Page 1 could not be read completely: 2 of its rows were read and 1 skipped."; !slices.ContainsFunc(ext.Statement.Issues, func(i ingestion.StatementIssue) bool { return i.Message == want }) {
		t.Errorf("issues = %+v, want %q", ext.Statement.Issues, want)
	}
}
