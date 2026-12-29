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

// A long file goes in parts. Each part has all the securities, its own lines
// and its own questions. A part that fails leaves only its lines open.
func TestReadCSVFile_Parts(t *testing.T) {
	file := CSVFile{Securities: []CSVSecurity{{"AAA", "Harbor One"}, {"BBB", "Harbor Two"}, {"CCC", "Quiet Lake"}}, Needed: []int{2, 350, 700}}
	for i := range 2*csvPartRows + 101 {
		file.Rows = append(file.Rows, CSVRow{Line: i + 2, Description: "Bought", Symbol: "AAA", Amount: "-1.00"})
	}
	var mu sync.Mutex
	var parts []CSVFile
	fail := 350
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		var part CSVFile
		if err := json.Unmarshal([]byte(object(body.Messages[1].Content)), &part); err != nil {
			t.Errorf("request: %v", err)
		}
		mu.Lock()
		parts = append(parts, part)
		mu.Unlock()
		if slices.Contains(part.Needed, fail) || fail == 0 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		// AAA has the same type in every part, BBB another one in the last.
		other := "equity"
		if slices.Contains(part.Needed, 700) {
			other = "fund"
		}
		answer := fmt.Sprintf(`{"activities":[{"line":%d,"activity":"Buy"},{"line":3,"activity":"sell"}],"assets":[{"symbol":"aaa","kind":"equity"},{"symbol":"BBB","kind":%q},{"symbol":"ZZZ","kind":"fund"}],"same_security":[{"old":"AAA","now":"CCC"},{"old":"AAA","now":"ZZZ"}]}`, part.Needed[0], other)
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
		rows += len(part.Rows)
		if len(part.Rows) > csvPartRows || !slices.Equal(part.Securities, file.Securities) || len(part.Needed) != 1 {
			t.Errorf("part of %d lines, %d securities and questions %v", len(part.Rows), len(part.Securities), part.Needed)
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
	var file CSVFile
	for i := range 40 {
		file.Securities = append(file.Securities, CSVSecurity{fmt.Sprintf("SY%02d", i), "Example Fund"})
	}
	for i := range 420 {
		file.Rows = append(file.Rows, CSVRow{Line: i + 2, Description: fmt.Sprintf("Example event %d", i), Activity: "Entry", Symbol: fmt.Sprintf("SY%02d", i%40), Quantity: "1", Amount: "-1.00"})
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
		var part CSVFile
		_ = json.Unmarshal([]byte(object(body.Messages[1].Content)), &part)
		var answer csvFileWire
		for _, line := range part.Needed {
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

func TestReadCSVFile_Redacts(t *testing.T) {
	var sent string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		sent = string(raw)
		_, _ = io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"{}"}}]}`)
	}))
	defer srv.Close()
	_, err := ReadCSVFile(t.Context(), &service.ResolvedProvider{Provider: "openai", Model: "demo", Token: "key", Endpoint: srv.URL}, CSVFile{
		Rows:       []CSVRow{{Line: 2, Description: "Transfer 1234567890 to alice@example.com", Amount: "-12.50"}},
		Securities: []CSVSecurity{{"AAA", "Fund of bob@example.com"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(sent, "1234567890") || strings.Contains(sent, "@example.com") || !strings.Contains(sent, "-12.50") {
		t.Errorf("request = %s", sent)
	}
}
