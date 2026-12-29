package ai

import (
	"cmp"
	"encoding/json"
	"errors"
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
	"time"

	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// longStatement is a synthetic statement: every page lists rows of -1.00.
func longStatement(pages, rows int) ingestion.Document {
	doc := ingestion.Document{MIME: "application/pdf", Data: []byte("%PDF-1.4 synthetic"), PDF: &ingestion.PDFAnalysis{}}
	for p := 1; p <= pages; p++ {
		var lines []ingestion.PDFLine
		for r := 1; r <= rows; r++ {
			lines = append(lines, ingestion.PDFLine{Text: fmt.Sprintf("05/15 Shop P%dR%d -1.00", p, r)})
		}
		doc.PDF.Pages = append(doc.PDF.Pages, ingestion.PDFPage{Number: p, Text: "statement", Lines: lines})
	}
	return doc
}

// partServer answers like a model that lists what it was asked for. It is cut
// off when that is more rows than fit, and refuses an output limit above max.
type partServer struct {
	pages, rows, fits, max int
	closing                string
	busy                   int    // how many later parts are refused with 429 first
	stray                  bool   // also lists a row of the page before its part
	skims                  bool   // reads only a page asked for alone completely
	unreadable             int    // the page that it never reads completely
	repeats                string // the answer about the rows of all parts
	claude                 bool   // answer in the Messages API shape

	mu     sync.Mutex
	asked  []string
	limits []int
	reqs   []recordedRequest
	// compared counts the requests about the rows of all parts.
	compared int
}

func (s *partServer) recorded() []recordedRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]recordedRequest(nil), s.reqs...)
}

func writePartReply(w io.Writer, claude bool, reason, text string) {
	if claude {
		stop := "end_turn"
		if reason == "length" {
			stop = "max_tokens"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"stop_reason": stop,
			"content":     []map[string]any{{"type": "text", "text": text}},
		})
		return
	}
	writeOpenAIReply(w, reason, text)
}

var askedPages = regexp.MustCompile(`cover only pages? (\d+)(?: to (\d+))?`)

func (s *partServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var body struct {
		Limit     int `json:"max_completion_tokens"`
		MaxTokens int `json:"max_tokens"`
		Messages  []struct{ Content json.RawMessage }
	}
	_ = json.Unmarshal(raw, &body)
	limit, message := body.Limit, 1
	if s.claude {
		limit, message = body.MaxTokens, 0
	}
	prompt := ""
	if message < len(body.Messages) {
		var parts []struct{ Text string }
		if json.Unmarshal(body.Messages[message].Content, &parts) == nil && len(parts) > 0 {
			prompt = parts[len(parts)-1].Text
		}
	}
	first, last := 1, s.pages
	if m := askedPages.FindStringSubmatch(prompt); m != nil {
		first, _ = strconv.Atoi(m[1])
		last = first
		if m[2] != "" {
			last, _ = strconv.Atoi(m[2])
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.limits = append(s.limits, limit)
	s.reqs = append(s.reqs, recordedRequest{
		userAgent: r.Header.Get("User-Agent"),
		session:   r.Header.Get(wantSessionHeader),
	})
	if s.max > 0 && limit > s.max {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = fmt.Fprintf(w, `{"error":{"message":"max_tokens is too large: %d"}}`, limit)
		return
	}
	if first > 1 && s.busy > 0 {
		s.busy--
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	if strings.Contains(prompt, `"repeats"`) {
		s.compared++
		writePartReply(w, s.claude, "stop", cmp.Or(s.repeats, `{"repeats":[]}`))
		return
	}
	s.asked = append(s.asked, fmt.Sprintf("%d-%d", first, last))
	if (last-first+1)*s.rows > s.fits {
		writePartReply(w, s.claude, "length", `{"rows":[`)
		return
	}
	answer := documentExtraction{}
	if first == 1 {
		answer.Statement = documentStatement{Institution: "Example Bank", Currency: "USD", PageCount: count(s.pages)}
		answer.Summary = documentSummary{Opening: "1000.00", Closing: s.closing}
	}
	from := first
	if s.stray && first > 1 {
		from--
	}
	for p := from; p <= last; p++ {
		answer.Pages = append(answer.Pages, documentPage{Page: p, Kind: "transactions", Rows: s.rows,
			Complete: p != s.unreadable && (!s.skims || first == last)})
		for r := 1; r <= s.rows; r++ {
			text := fmt.Sprintf("Shop P%dR%d", p, r)
			answer.Rows = append(answer.Rows, extractedRow{Date: "2026-05-15", Amount: "-1.00", Description: text, Confidence: 0.9, Page: p, SourceText: text})
		}
	}
	text, _ := json.Marshal(answer)
	writePartReply(w, s.claude, "stop", string(text))
}

func writeOpenAIReply(w io.Writer, reason, text string) {
	_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{
		"finish_reason": reason, "message": map[string]any{"role": "assistant", "content": text},
	}}})
}

func readParts(t *testing.T, server *partServer, doc ingestion.Document) (*ingestion.Extraction, error) {
	t.Helper()
	waits := retryWaits
	retryWaits = []time.Duration{time.Millisecond, time.Millisecond}
	t.Cleanup(func() { retryWaits = waits })
	srv := httptest.NewServer(server)
	t.Cleanup(srv.Close)
	return reader(NewDocumentExtractor(&service.ResolvedProvider{Provider: "openai", Endpoint: srv.URL, Model: "synthetic"})).Extract(t.Context(), doc)
}

func TestLongStatementIsReadInParts(t *testing.T) {
	server := &partServer{pages: 9, rows: 15, fits: 1000, closing: "865.00", busy: 2, stray: true}
	doc := longStatement(9, 15)
	var progress []int
	doc.Progress = func(done, total int) {
		if total != 9 {
			t.Errorf("progress of %d pages, want 9", total)
		}
		progress = append(progress, done)
	}
	ext, err := readParts(t, server, doc)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(server.asked)
	if got := strings.Join(server.asked, " "); got != "1-2 3-4 5-6 7-8 9-9" {
		t.Errorf("asked for pages %s", got)
	}
	if server.compared != 1 {
		t.Errorf("the rows of all parts were compared %d times, want once", server.compared)
	}
	if len(ext.Rows) != 135 {
		t.Fatalf("rows = %d, want every line once", len(ext.Rows))
	}
	for i, row := range ext.Rows {
		if want := fmt.Sprintf("Shop P%dR%d", i/15+1, i%15+1); row.Description != want || row.Line != i+1 {
			t.Fatalf("row %d = %q line %d, want %q in page order", i, row.Description, row.Line, want)
		}
	}
	if len(ext.Statement.Issues) != 0 || ext.Statement.ProcessedPages != 9 || ext.Statement.Institution != "Example Bank" {
		t.Errorf("statement = %+v", ext.Statement)
	}
	if progress[0] != 0 || progress[len(progress)-1] != 9 || !slices.IsSorted(progress) {
		t.Errorf("progress = %v", progress)
	}

	// The printed closing balance is still compared with the lines of all parts.
	wrong, err := readParts(t, &partServer{pages: 9, rows: 15, fits: 1000, closing: "864.00"}, longStatement(9, 15))
	if err != nil || len(wrong.Statement.Issues) == 0 {
		t.Fatalf("a wrong total went unnoticed: %+v, err %v", wrong, err)
	}
}

func TestShortStatementIsOneRequest(t *testing.T) {
	server := &partServer{pages: 3, rows: 10, fits: 1000, closing: "970.00"}
	ext, err := readParts(t, server, longStatement(3, 10))
	if err != nil || len(ext.Rows) != 30 || len(server.limits) != 1 || server.limits[0] != 32768 || server.compared != 0 {
		t.Fatalf("limits = %v, err = %v", server.limits, err)
	}
}

func TestCutOffPartIsReadInHalves(t *testing.T) {
	server := &partServer{pages: 5, rows: 8, fits: 16, closing: "960.00"}
	ext, err := readParts(t, server, longStatement(5, 8))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(server.asked, " "); got != "1-5 1-3 1-2 3-3 4-5" {
		t.Errorf("asked for pages %s", got)
	}
	if len(ext.Rows) != 40 || len(ext.Statement.Issues) != 0 {
		t.Errorf("rows = %d issues = %+v", len(ext.Rows), ext.Statement.Issues)
	}

	// One page that does not fit leaves nothing: a preview is never partial.
	server = &partServer{pages: 2, rows: 8, fits: 7}
	if ext, err := readParts(t, server, longStatement(2, 8)); ext != nil || !errors.Is(err, ingestion.ErrIncompleteExtraction) || len(server.asked) != 2 {
		t.Fatalf("extraction = %+v, err = %v, asked %v", ext, err, server.asked)
	}
}

// A reply can end normally and still say that a page was not read completely.
func TestPageLeftOpenIsReadAgain(t *testing.T) {
	server := &partServer{pages: 6, rows: 20, fits: 1000, closing: "880.00", skims: true}
	ext, err := readParts(t, server, longStatement(6, 20))
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(server.asked)
	if got := strings.Join(server.asked, " "); got != "1-1 1-2 2-2 3-3 3-4 4-4 5-5 5-6 6-6" {
		t.Errorf("asked for pages %s", got)
	}
	if len(ext.Rows) != 120 || len(ext.Statement.Issues) != 0 {
		t.Errorf("rows = %d issues = %+v", len(ext.Rows), ext.Statement.Issues)
	}

	// The preview names the page that stays unread, and the owner decides.
	server = &partServer{pages: 6, rows: 20, fits: 1000, closing: "880.00", unreadable: 4}
	ext, err = readParts(t, server, longStatement(6, 20))
	if err != nil || len(ext.Rows) != 120 || len(ext.Statement.Issues) != 1 ||
		ext.Statement.Issues[0].Code != "incomplete" || ext.Statement.Issues[0].Page != 4 {
		t.Fatalf("extraction = %+v, err = %v", ext, err)
	}
	if len(server.asked) != 5 {
		t.Errorf("asked for pages %v", server.asked)
	}
}

func TestOutputLimitFollowsTheModel(t *testing.T) {
	server := &partServer{pages: 6, rows: 20, fits: 1000, max: 16384, closing: "880.00"}
	if _, err := readParts(t, server, longStatement(6, 20)); err != nil {
		t.Fatal(err)
	}
	if want := []int{32768, 16384, 16384, 16384, 16384}; !slices.Equal(server.limits, want) {
		t.Errorf("limits = %v, want %v", server.limits, want)
	}
	// A small model reads what it could read before, and nothing is asked below.
	server = &partServer{pages: 1, rows: 1, fits: 1, max: 2048, closing: "999.00"}
	if _, err := readParts(t, server, longStatement(1, 1)); err != nil || server.limits[len(server.limits)-1] != 2048 {
		t.Errorf("err = %v after limits %v", err, server.limits)
	}
	server = &partServer{pages: 1, rows: 1, max: 1024}
	if _, err := readParts(t, server, longStatement(1, 1)); !errors.Is(err, ErrRejected) || len(server.limits) != 5 {
		t.Errorf("err = %v after limits %v", err, server.limits)
	}
}

var pageImage = regexp.MustCompile(`Page \d+ image`)

func TestEveryPartSendsAllPages(t *testing.T) {
	doc := longStatement(4, 30)
	for p := 1; p <= 4; p++ {
		doc.PageImages = append(doc.PageImages, []byte(fmt.Sprintf("image %d", p)))
	}
	for _, provider := range []string{"openai", "ollama"} {
		t.Run(provider, func(t *testing.T) {
			var mu sync.Mutex
			var images []int
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				text := string(raw)
				var body struct {
					Format struct{ Properties map[string]any }
				}
				_ = json.Unmarshal(raw, &body)
				var reply documentExtraction
				if m := askedPages.FindStringSubmatch(text); m != nil {
					page, _ := strconv.Atoi(m[1])
					reply.Rows = []extractedRow{{Date: "2026-05-15", Amount: "-1.00", Description: "Shop", Page: page}}
				} else if provider == "openai" || body.Format.Properties["repeats"] != nil { // a local model says only what the format has
					reply.Repeats = []repeatedRow{}
				}
				mu.Lock()
				defer mu.Unlock()
				images = append(images, len(pageImage.FindAllString(text, -1)))
				answer, _ := json.Marshal(reply)
				if provider == "openai" {
					writeOpenAIReply(w, "stop", string(answer))
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"message": ollamaMessage{Role: "assistant", Content: string(answer)}, "done": true, "done_reason": "stop"})
			}))
			defer srv.Close()
			ex := reader(NewDocumentExtractor(&service.ResolvedProvider{Provider: "openai", Endpoint: srv.URL, Model: "synthetic"}))
			if provider == "ollama" {
				ex = reader(NewDocumentExtractor(&service.ResolvedProvider{Provider: "ollama", Endpoint: srv.URL, Model: "synthetic"}))
			}
			ext, err := ex.Extract(t.Context(), doc)
			if err != nil || len(ext.Rows) != 4 {
				t.Fatalf("err = %v", err)
			}
			if !slices.Equal(images, []int{4, 4, 4, 4, 4}) {
				t.Errorf("pages shown per request = %v, want the whole statement each time", images)
			}
			if slices.ContainsFunc(ext.Statement.Issues, func(i ingestion.StatementIssue) bool { return i.Code == "repeats_unchecked" }) {
				t.Error("the rows of the parts were not compared")
			}
		})
	}
}
