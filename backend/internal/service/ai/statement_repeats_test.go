package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/service/ingestion"
	"github.com/gregwym/offbook/backend/internal/testutil/planstatement"
)

// Without an answer about the rows the reading stays as it is, and says so.
func TestReadStatement_StaysWhenTheRowsWereNotCompared(t *testing.T) {
	const notCompared = "The lines could not be compared with each other. An event that the statement prints in two places may be listed twice."
	for name, answer := range map[string]string{"unreadable": "There are no repeats.", "no list": `{"rows":[]}`, "refused": ""} {
		t.Run(name, func(t *testing.T) {
			model := &planstatement.Model{Statement: planstatement.Scattered(), Comparer: func(string) string {
				if answer == "" {
					panic(http.ErrAbortHandler)
				}
				return answer
			}}
			ext := readFrom(t, model)
			got := notices(ext)
			if len(ext.Rows) != 55 || !slices.Contains(got, notCompared) {
				t.Errorf("%d rows with notices %q, want all 55 and %q", len(ext.Rows), got, notCompared)
			}
			// The payments that are listed twice show in the total of the cash.
			if !slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, "a difference of") }) {
				t.Errorf("notices %q name no difference", got)
			}
		})
	}
}

// The comparison leaves the time that saving needs, so a slow one loses nothing.
func TestReadStatement_ComparisonLeavesTimeToSave(t *testing.T) {
	s := planstatement.Scattered()
	srv := httptest.NewServer(&planstatement.Model{Statement: s})
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithTimeout(t.Context(), savingTime-time.Second)
	defer cancel()
	ext, err := NewOpenAIExtractor(OpenAIConfig{BaseURL: srv.URL}, "invented", nil, true).Extract(ctx, s.Document())
	if err != nil || ctx.Err() != nil {
		t.Fatalf("err = %v, time left: %v", err, ctx.Err())
	}
	if len(ext.Rows) != 55 || !slices.ContainsFunc(ext.Statement.Issues, func(i ingestion.StatementIssue) bool { return i.Code == "repeats_unchecked" }) {
		t.Errorf("%d rows with notices %q, want all 55 and that they were not compared", len(ext.Rows), notices(ext))
	}
}

// The comparison is a request like any other: it is not sent, and the reading
// ends, when the check before it fails.
func TestReadStatement_ChecksBeforeTheComparison(t *testing.T) {
	hidden := errors.New("the account was hidden")
	for _, fails := range []bool{false, true} {
		var asked, compared atomic.Int32
		model := &planstatement.Model{Statement: planstatement.Scattered(), Comparer: func(string) string {
			compared.Add(1)
			return `{"repeats":[]}`
		}}
		srv := httptest.NewServer(model)
		t.Cleanup(srv.Close)
		doc := model.Statement.Document()
		parts := int32(len(statementParts(doc)))
		doc.BeforeSend = func(context.Context) error {
			if asked.Add(1) > parts && fails {
				return hidden
			}
			return nil
		}
		ext, err := NewOpenAIExtractor(OpenAIConfig{BaseURL: srv.URL}, "invented", nil, true).Extract(t.Context(), doc)
		if asked.Load() != parts+1 {
			t.Errorf("fails %t: %d checks, want one for each of %d parts and one more", fails, asked.Load(), parts)
		}
		if fails && (!errors.Is(err, hidden) || ext != nil || compared.Load() != 0) || !fails && (err != nil || compared.Load() != 1) {
			t.Errorf("fails %t: err %v, %d comparisons sent", fails, err, compared.Load())
		}
	}
}

// Saving recognises a line by its number and all it says. The comparison must
// not change either, for the rows that stay and for those that are left out.
func TestReadStatement_ComparisonChangesNoRow(t *testing.T) {
	compared := readFrom(t, &planstatement.Model{Statement: planstatement.Scattered()})
	alone := readFrom(t, &planstatement.Model{Statement: planstatement.Scattered(), Comparer: func(string) string { return "" }})
	if len(compared.Repeats) != 7 || len(alone.Repeats) != 0 {
		t.Fatalf("%d and %d repeats, want 7 and none", len(compared.Repeats), len(alone.Repeats))
	}
	rows := compared.Lines()
	slices.SortFunc(rows, func(a, b ingestion.ParsedRow) int { return a.Line - b.Line })
	got, _ := json.Marshal(rows)
	want, _ := json.Marshal(alone.Rows)
	if string(got) != string(want) {
		t.Errorf("the comparison changed the rows from\n%s\nto\n%s", want, got)
	}
}

// Two sales of one size and price are two events, and so are their payments. A
// model that takes them for one cannot remove a sale, because one page prints
// both. The payments are on two pages, where code cannot tell. The preview then
// names the one that went, and the cash is off by it.
func TestReadStatement_NamesEveryRowThatIsLeftOut(t *testing.T) {
	ext := readFrom(t, &planstatement.Model{Statement: planstatement.Scattered(), Comparer: func(request string) string {
		number := func(description string) string {
			for _, line := range strings.Split(request, "\n") {
				if strings.Contains(line, `"description":"`+description+`"`) {
					return line[len(`{"row":`):strings.Index(line, ",")]
				}
			}
			return "0"
		}
		return fmt.Sprintf(`{"repeats":[{"row":%s,"same_as":%s},{"row":%s,"same_as":%s}]}`, number("Sale 70313"), number("Sale 70312"),
			number("Proceeds of sale 70313 sent to your bank"), number("Proceeds of sale 70312 sent to your bank"))
	}})
	if len(ext.Rows) != 54 {
		t.Errorf("%d rows, want 54", len(ext.Rows))
	}
	got := strings.Join(notices(ext), "\n")
	for _, want := range []string{"1 row repeats an event of another line and is left out: Proceeds of sale 70313 sent to your bank on 2025-06-10, -697.65, page 13 (line ", "The balance goes from 0 to 0, a change of 0, but the rows add up to 2004.36: a difference of -2004.36."} {
		if !strings.Contains(got, want) {
			t.Errorf("notices %s\nwant %q", got, want)
		}
	}
}

func TestConfirmRepeats(t *testing.T) {
	row := func(symbol, amount, cash string, page int, text string) ingestion.ParsedRow {
		r := ingestion.ParsedRow{Symbol: symbol, Amount: decimal.RequireFromString(amount), Page: page, SourceText: text}
		if cash != "" {
			c := decimal.RequireFromString(cash)
			r.Cash = &c
		}
		return r
	}
	wrong := row("NWRB", "10", "", 9, "unreadable")
	wrong.Err = "Check the date"
	rows := []ingestion.ParsedRow{
		1:  row("NWRB", "10", "", 1, "Award G-1"),
		2:  row("NWRB", "10", "", 2, "Details of G-1"),
		3:  row("NWRB", "10", "", 2, "of G-1"),
		4:  row("NWRB", "11", "", 3, "Award G-2"),
		5:  row("HLDN", "10", "", 3, "Award H-1"),
		6:  row("", "10", "", 3, "Deposit"),
		7:  row("NWRB", "-10", "99.50", 4, "Sale"),
		8:  row("NWRB", "-10", "99.5", 5, "Sale"),
		9:  row("NWRB", "-10", "99.40", 5, "Sale"),
		10: row("NWRB", "-10", "", 5, "Sale"),
		11: wrong,
		12: row("NWRB", "10", "", 6, "Summary"),
		13: row("NWRB", "10", "", 0, "Somewhere"),
	}[1:]
	for _, tc := range []struct {
		name  string
		named [][2]int
		want  map[int]int
	}{
		{"nothing", nil, map[int]int{}},
		{"an event on two pages", [][2]int{{2, 1}, {8, 7}}, map[int]int{2: 1, 8: 7}},
		{"the first row goes", [][2]int{{1, 2}}, map[int]int{1: 2}},
		{"three times", [][2]int{{2, 1}, {12, 1}}, map[int]int{2: 1, 12: 1}},
		{"other units, asset, or none", [][2]int{{4, 1}, {5, 1}, {6, 1}}, map[int]int{}},
		{"other money, or none", [][2]int{{9, 7}, {10, 7}}, map[int]int{}},
		{"like figures on one page", [][2]int{{3, 2}}, map[int]int{}},
		{"like figures on one page against one row", [][2]int{{2, 1}, {3, 1}}, map[int]int{2: 1}},
		{"each other", [][2]int{{1, 2}, {2, 1}}, map[int]int{1: 2}},
		{"a row that is gone", [][2]int{{2, 1}, {12, 2}}, map[int]int{2: 1}},
		{"named twice", [][2]int{{12, 1}, {12, 2}}, map[int]int{12: 1}},
		{"itself, or no such row", [][2]int{{1, 1}, {0, 1}, {1, 0}, {14, 1}, {1, 14}, {-1, 1}}, map[int]int{}},
		{"a row without a page", [][2]int{{13, 1}, {1, 13}}, map[int]int{}},
		{"a row in error", [][2]int{{11, 1}, {1, 11}}, map[int]int{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var named []repeatedRow
			for _, n := range tc.named {
				named = append(named, repeatedRow{Row: count(n[0]), SameAs: count(n[1])})
			}
			got := map[int]int{}
			for again, stays := range confirmRepeats(rows, named) {
				got[again+1] = stays + 1
			}
			if !maps.Equal(got, tc.want) {
				t.Errorf("left out = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestReadStatement_SaleWithoutMoney(t *testing.T) {
	ext := readAnswer(t, `{"statement":{"account_type":"brokerage","currency":"USD","page_count":1},
		"pages":[{"page":1,"kind":"transactions","rows_count":6,"complete":true}],
		"rows":[
			{"date":"2026-03-10","activity":"sell","symbol":"NWRB","quantity":"-4","amount":"","description":"Sold for tax","page":1},
			{"date":"2026-03-11","activity":"sell","symbol":"NWRB","quantity":"-5","amount":"0.00","description":"Sold for tax","page":1},
			{"date":"2026-03-12","activity":"sell","symbol":"NWRB","quantity":"-6","amount":"60.00","description":"Sale","page":1},
			{"date":"2026-03-13","activity":"sell","symbol":"NWRB","quantity":"7","amount":"","description":"Sale","page":1},
			{"date":"2026-03-14","activity":"buy","symbol":"NWRB","quantity":"8","amount":"","description":"Purchase","page":1},
			{"date":"2026-03-15","activity":"sell","symbol":"NWRB","quantity":"-9","amount":"about 90","description":"Sale","page":1}]}`)
	var got []string
	for _, r := range ext.Rows {
		cash := "none"
		if r.Cash != nil {
			cash = r.Cash.String()
		}
		got = append(got, fmt.Sprintf("%s %s for %s, valid %t", r.Activity, r.Amount, cash, r.Valid()))
	}
	want := []string{"transfer -4 for none, valid true", "transfer -5 for none, valid true", "sell -6 for 60, valid true"}
	if !slices.Equal(got[:3], want) {
		t.Errorf("rows = %q, want %q", got[:3], want)
	}
	for i := 3; i < len(ext.Rows); i++ {
		if ext.Rows[i].Valid() {
			t.Errorf("row %d = %s, want an error", i+1, got[i])
		}
	}
	const notice = "Lines 1, 2: the statement prints units that were sold and no money for them, so only the units are booked."
	if !slices.Contains(notices(ext), notice) {
		t.Errorf("notices = %q, want %q", notices(ext), notice)
	}
}
