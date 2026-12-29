package ai

import (
	"context"
	"encoding/json"
	"errors"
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
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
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
func TestCSVReader_Parts(t *testing.T) {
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
	var progress []int
	r := csvReader(t, srv.URL, "", ingestion.Document{Progress: func(done, total int) {
		if total != len(file.Rows) {
			t.Errorf("progress of %d lines, want %d", total, len(file.Rows))
		}
		progress = append(progress, done)
	}})

	got, err := r.Lines(t.Context(), file)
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
	if !errors.Is(got.Failure, ErrUnavailable) {
		t.Errorf("failure = %v, want why a part got no answer", got.Failure)
	}
	if !slices.IsSorted(progress) || progress[0] != 0 || progress[len(progress)-1] != len(file.Rows) {
		t.Errorf("progress = %v", progress)
	}
	if !maps.Equal(got.Activities, map[int]string{2: "buy", 700: "buy"}) {
		t.Errorf("activities = %v, want the lines of the parts that answered", got.Activities)
	}
	if !maps.Equal(got.Kinds, map[string]string{"AAA": "equity"}) {
		t.Errorf("types = %v, want only the one that all parts agree on", got.Kinds)
	}
	if !slices.Equal(got.Same, []ingestion.SameSecurity{{Old: "AAA", Now: "CCC"}}) {
		t.Errorf("same = %v, want the pair of the file", got.Same)
	}

	fail = 0
	if got, err := r.Lines(t.Context(), file); err == nil {
		t.Errorf("reading = %+v, want an error when no part answers", got)
	}
}

// A file in which every line is open and worded differently still gets replies
// that fit the smallest output limit.
func TestCSVReader_ManyOpenLines(t *testing.T) {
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
			answer.Activities = append(answer.Activities, csvLineWire{line, "withdrawal"})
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
	got, err := csvReader(t, srv.URL, "none", ingestion.Document{}).Lines(t.Context(), file)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Activities) != 420 || got.Failure != nil {
		t.Errorf("%d of 420 lines read, failure %v", len(got.Activities), got.Failure)
	}
}

// An answer can leave out lines that it was asked about. They are asked about
// again, and lines that never get an answer are a failure, not a silent gap.
func TestCSVReader_LinesLeftOut(t *testing.T) {
	file := CSVFile{Columns: []string{"What", "Total"}, Needed: []int{2, 3, 4}}
	for line := 2; line <= 5; line++ {
		file.Rows = append(file.Rows, CSVRow{Line: line, Cells: []string{fmt.Sprintf("Example event %d", line), "-1.00"}})
	}
	for name, tc := range map[string]struct {
		answered int // the last line that ever gets an answer
		asked    [][]int
		want     map[int]string
		failure  error
	}{
		"all in the end": {4, [][]int{{2, 3, 4}, {3, 4}, {4}}, map[int]string{2: "fee", 3: "fee", 4: "fee"}, nil},
		"one never":      {3, [][]int{{2, 3, 4}, {3, 4}, {4}}, map[int]string{2: "fee", 3: "fee"}, ingestion.ErrIncompleteExtraction},
		"none":           {0, [][]int{{2, 3, 4}}, nil, ingestion.ErrIncompleteExtraction},
	} {
		t.Run(name, func(t *testing.T) {
			var asked [][]int
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Messages []struct {
						Content string `json:"content"`
					} `json:"messages"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				var part sentPart
				_ = json.Unmarshal([]byte(object(body.Messages[1].Content)), &part)
				open := part.needed()
				asked = append(asked, open)
				if len(part.Open)+len(part.Others) != len(file.Rows) {
					t.Errorf("a request without the other lines: %+v", part)
				}
				answer := `{"activities":[]}`
				if open[0] <= tc.answered {
					answer = fmt.Sprintf(`{"activities":[{"line":%d,"activity":"fee"}]}`, open[0])
				}
				raw, _ := json.Marshal(answer)
				_, _ = fmt.Fprintf(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":%s}}]}`, raw)
			}))
			defer srv.Close()
			got, err := csvReader(t, srv.URL, "", ingestion.Document{}).Lines(t.Context(), file)
			if !slices.EqualFunc(asked, tc.asked, slices.Equal[[]int]) {
				t.Errorf("asked about %v, want %v", asked, tc.asked)
			}
			if tc.want == nil {
				if !errors.Is(err, tc.failure) {
					t.Errorf("reading = %+v, %v, want %v", got, err, tc.failure)
				}
				return
			}
			if err != nil || !maps.Equal(got.Activities, tc.want) || !errors.Is(got.Failure, tc.failure) {
				t.Errorf("reading = %+v, %v, want %v and failure %v", got, err, tc.want, tc.failure)
			}
		})
	}
}

// The provider gets every cell under its own heading. Contact details go from all
// of them, and long numbers from a column whose meaning is not known.
func TestCSVReader_SendsWholeLinesRedacted(t *testing.T) {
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
		_, _ = io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"{\"activities\":[{\"line\":2}]}"}}]}`)
	}))
	defer srv.Close()
	_, err := csvReader(t, srv.URL, "", ingestion.Document{}).Lines(t.Context(), CSVFile{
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

// The owner's depth and the room and time that a statement gets are the same for
// a CSV.
func TestCSVReader_KeepsTheChosenDepth(t *testing.T) {
	var efforts []string
	var limits []int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Effort string `json:"reasoning_effort"`
			Limit  int    `json:"max_completion_tokens"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		efforts, limits = append(efforts, body.Effort), append(limits, body.Limit)
		_, _ = io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"{\"activities\":[{\"line\":2}]}"}}]}`)
	}))
	defer srv.Close()
	for _, chosen := range []string{"", "low", "high"} {
		r := csvReader(t, srv.URL, chosen, ingestion.Document{})
		if _, err := r.Columns(t.Context(), []string{"What"}, [][]string{{"Bought"}}); err != nil {
			t.Fatal(err)
		}
		if _, err := r.Lines(t.Context(), CSVFile{Columns: []string{"What"}, Rows: []CSVRow{{Line: 2, Cells: []string{"Bought"}}}, Needed: []int{2}}); err != nil {
			t.Fatal(err)
		}
	}
	if want := []string{"", "", "low", "low", "high", "high"}; !slices.Equal(efforts, want) {
		t.Errorf("efforts = %q, want %q", efforts, want)
	}
	if want := []int{32768, 32768, 32768, 32768, 65536, 65536}; !slices.Equal(limits, want) {
		t.Errorf("limits = %v, want %v", limits, want)
	}
}

// A change that forbids sending ends the reading, also after some parts answered.
func TestCSVReader_StopsWhenItMayNotSend(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"{\"activities\":[{\"line\":2}]}"}}]}`)
	}))
	defer srv.Close()
	hidden, sent := errors.New("hidden"), 0
	r := csvReader(t, srv.URL, "", ingestion.Document{BeforeSend: func(context.Context) error {
		if sent++; sent > 1 {
			return hidden
		}
		return nil
	}})
	file := CSVFile{Columns: []string{"What"}, Needed: []int{2}}
	for i := range csvPartRows + 1 {
		file.Rows = append(file.Rows, CSVRow{Line: i + 2, Cells: []string{"Bought"}})
	}
	if got, err := r.Lines(t.Context(), file); !errors.Is(err, hidden) {
		t.Errorf("reading = %+v, %v, want the reason to stop", got, err)
	}
}

func csvReader(t *testing.T, url, effort string, doc ingestion.Document) *CSVReader {
	t.Helper()
	r, err := NewCSVReader(&service.ResolvedProvider{Provider: "openai", Model: "demo", Token: "key", Endpoint: url, Effort: effort}, doc)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// Only a file that prints its money without a sign asks for the way it went, and
// only at a bank does a deposit cover a salary. Any other file gets the same
// request as before.
func TestCSVFile_SystemPrompt(t *testing.T) {
	for name, tc := range map[string]struct {
		file CSVFile
		want string
	}{
		"signs":                   {CSVFile{}, csvFileSystemPrompt},
		"signs, investments":      {CSVFile{Portfolio: true}, csvFileSystemPrompt},
		"no signs":                {CSVFile{Unsigned: true}, csvFileSystemPrompt + csvUnsignedPrompt + csvUnsignedBankPrompt},
		"no signs in investments": {CSVFile{Unsigned: true, Portfolio: true}, csvFileSystemPrompt + csvUnsignedPrompt},
	} {
		if got := tc.file.systemPrompt(); got != tc.want {
			t.Errorf("%s: prompt = %q", name, got[len(csvFileSystemPrompt):])
		}
	}
}
