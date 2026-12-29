package ai

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/gregwym/offbook/backend/internal/service"
)

// sentPart is one part of a file as the provider receives it.
type sentPart struct {
	Columns    map[string]string `json:"columns"`
	Securities []CSVSecurity     `json:"securities"`
	Others     []map[string]any  `json:"other_lines"`
	Open       []map[string]any  `json:"open_lines"`
}

func (p sentPart) needed() (lines []int) {
	for _, row := range p.Open {
		lines = append(lines, int(row["line"].(float64)))
	}
	return lines
}

// A long file goes in parts. Each part has all the securities, its own lines
// and its own questions. A part that fails leaves only its lines open.
func TestReadCSVFile_Parts(t *testing.T) {
	file := CSVFile{Columns: []string{"What", "Ticker", "Total"}, Mapping: map[string]string{"description": "What"}, Securities: []CSVSecurity{{"AAA", "Harbor One"}, {"BBB", "Harbor Two"}, {"CCC", "Quiet Lake"}}, Needed: []int{2, 350, 700}}
	for i := range 2*csvPartRows + 101 {
		file.Rows = append(file.Rows, CSVRow{Line: i + 2, Cells: []string{"Bought", "AAA", "-1.00"}})
	}
	var mu sync.Mutex
	var parts []sentPart
	fail := 350
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		var part sentPart
		if err := json.Unmarshal([]byte(object(body.Messages[1].Content)), &part); err != nil {
			t.Errorf("request: %v", err)
		}
		mu.Lock()
		parts = append(parts, part)
		mu.Unlock()
		if slices.Contains(part.needed(), fail) || fail == 0 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		// AAA has the same type in every part, BBB another one in the last.
		other := "equity"
		if slices.Contains(part.needed(), 700) {
			other = "fund"
		}
		answer := fmt.Sprintf(`{"activities":[{"line":%d,"activity":"Buy"},{"line":3,"activity":"sell"}],"assets":[{"symbol":"aaa","kind":"equity"},{"symbol":"BBB","kind":%q},{"symbol":"ZZZ","kind":"fund"}],"same_security":[{"old":"AAA","now":"CCC"},{"old":"AAA","now":"ZZZ"}]}`, part.needed()[0], other)
		raw, _ := json.Marshal(answer)
		_, _ = io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":`+string(raw)+`}}]}`)
	}))
	defer srv.Close()
	provider := &service.ResolvedProvider{Provider: "openai", Model: "demo", Token: "key", Endpoint: srv.URL}

	got, err := ReadCSVFile(t.Context(), provider, file)
	if err != nil {
		t.Fatal(err)
	}
	rows := 0
	for _, part := range parts {
		lines := len(part.Open) + len(part.Others)
		rows += lines
		if lines > csvPartRows || !slices.Equal(part.Securities, file.Securities) || len(part.Open) != 1 {
			t.Errorf("part of %d lines, %d securities and questions %v", lines, len(part.Securities), part.needed())
		}
	}
	if len(parts) != 3 || rows != len(file.Rows) {
		t.Errorf("%d parts with %d lines, want 3 with %d", len(parts), rows, len(file.Rows))
	}
	if !got.Partial {
		t.Error("the reading does not say that a part got no answer")
	}
	if !maps.Equal(got.Activities, map[int]string{2: "buy", 700: "buy"}) {
		t.Errorf("activities = %v, want the lines of the parts that answered", got.Activities)
	}
	if !maps.Equal(got.Kinds, map[string]string{"AAA": "equity"}) {
		t.Errorf("types = %v, want only the one that all parts agree on", got.Kinds)
	}
	if !slices.Equal(got.Same, []service.SameSecurity{{Old: "AAA", Now: "CCC"}}) {
		t.Errorf("same = %v, want the pair of the file", got.Same)
	}

	fail = 0
	if got, err := ReadCSVFile(t.Context(), provider, file); err == nil {
		t.Errorf("reading = %+v, want an error when no part answers", got)
	}
}

// A file in which every line is open and worded differently still gets replies
// that fit the smallest output limit.
func TestReadCSVFile_ManyOpenLines(t *testing.T) {
	file := CSVFile{Columns: []string{"What", "Kind", "Ticker", "Units", "Total"}}
	for i := range 40 {
		file.Securities = append(file.Securities, CSVSecurity{fmt.Sprintf("SY%02d", i), "Example Fund"})
	}
	for i := range 420 {
		file.Rows = append(file.Rows, CSVRow{Line: i + 2, Cells: []string{fmt.Sprintf("Example event %d", i), "Entry", fmt.Sprintf("SY%02d", i%40), "1", "-1.00"}})
		file.Needed = append(file.Needed, i+2)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Limit    int `json:"max_completion_tokens"`
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		var part sentPart
		_ = json.Unmarshal([]byte(object(body.Messages[1].Content)), &part)
		var answer csvFileWire
		for _, line := range part.needed() {
			answer.Activities = append(answer.Activities, struct {
				Line     int    `json:"line"`
				Activity string `json:"activity"`
			}{line, "withdrawal"})
		}
		for _, s := range part.Securities {
			answer.Assets = append(answer.Assets, struct {
				Symbol string `json:"symbol"`
				Kind   string `json:"kind"`
			}{s.Symbol, "fund"})
		}
		// Models often indent. A token of such a reply is about three characters.
		text, _ := json.MarshalIndent(answer, "", " ")
		finish := "stop"
		if len(text)/3 > body.Limit {
			finish = "length"
		}
		raw, _ := json.Marshal(string(text))
		_, _ = fmt.Fprintf(w, `{"choices":[{"finish_reason":%q,"message":{"role":"assistant","content":%s}}]}`, finish, raw)
	}))
	defer srv.Close()
	got, err := ReadCSVFile(t.Context(), &service.ResolvedProvider{Provider: "openai", Model: "demo", Token: "key", Endpoint: srv.URL, Effort: "none"}, file)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Activities) != 420 || got.Partial {
		t.Errorf("%d of 420 lines read, partial %t", len(got.Activities), got.Partial)
	}
}

// The provider gets every cell under its own heading. Contact details go from all
// of them, and long numbers from a column whose meaning is not known.
func TestReadCSVFile_SendsWholeLinesRedacted(t *testing.T) {
	var sent sentPart
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if err := json.Unmarshal([]byte(object(body.Messages[1].Content)), &sent); err != nil {
			t.Error(err)
		}
		_, _ = io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"{}"}}]}`)
	}))
	defer srv.Close()
	_, err := ReadCSVFile(t.Context(), &service.ResolvedProvider{Provider: "openai", Model: "demo", Token: "key", Endpoint: srv.URL}, CSVFile{
		Columns: []string{"What", "Total", "Side", "Extra"},
		Mapping: map[string]string{"description": "What", "amount": "Total"},
		Rows: []CSVRow{
			{Line: 2, Cells: []string{"Transfer 1234567890 to alice@example.com", "-12500.50", "OUT", "77341"}},
			{Line: 3, Cells: []string{"Harbor", "5.00", "IN", ""}},
		},
		Securities: []CSVSecurity{{"AAA", "Fund of bob@example.com"}},
		Needed:     []int{2},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sent.Open) != 1 || len(sent.Others) != 1 {
		t.Fatalf("request = %+v", sent)
	}
	row, all := sent.Open[0], fmt.Sprint(sent)
	if row["Side"] != "OUT" || row["Total"] != "-12500.50" || sent.Others[0]["Side"] != "IN" || sent.Columns["amount"] != "Total" {
		t.Errorf("a cell is missing: %+v", sent)
	}
	if _, empty := sent.Others[0]["Extra"]; empty || strings.Contains(all, "1234567890") || strings.Contains(all, "@example.com") || strings.Contains(all, "77341") {
		t.Errorf("request = %s", all)
	}
}

// Reading a file needs no long thought, so the model answers at once, whatever
// depth the owner chose for reading documents. A model that cannot turn thinking
// off is asked at that depth.
func TestReadCSVFile_AnswersDirectly(t *testing.T) {
	for _, tc := range []struct {
		name, chosen string
		refuses      bool
		want         []string
	}{
		{"default", "", false, []string{"none"}},
		{"model without the setting", "", true, []string{"none", ""}},
		{"chosen", "high", false, []string{"none"}},
		{"chosen, and the model cannot turn it off", "high", true, []string{"none", "high"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var efforts []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Effort string `json:"reasoning_effort"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				efforts = append(efforts, body.Effort)
				if tc.refuses && body.Effort == "none" {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				_, _ = io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"{}"}}]}`)
			}))
			defer srv.Close()
			_, err := ReadCSVFile(t.Context(), &service.ResolvedProvider{Provider: "openai", Model: "demo", Token: "key", Endpoint: srv.URL, Effort: tc.chosen}, CSVFile{
				Columns: []string{"What"}, Rows: []CSVRow{{Line: 2, Cells: []string{"Bought"}}}, Needed: []int{2},
			})
			if err != nil || !slices.Equal(efforts, tc.want) {
				t.Errorf("efforts = %q, %v, want %q", efforts, err, tc.want)
			}
		})
	}
}
