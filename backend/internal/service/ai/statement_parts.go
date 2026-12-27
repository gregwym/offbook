package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gregwym/offbook/backend/internal/service/categorization"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

const (
	// partRows is how many printed lines with an amount one reply lists. A line
	// is about 200 tokens of JSON, so a full part leaves most of the reply for
	// the model's thinking, which counts against the same limit.
	partRows = 40
	// imagePageRows is the assumed length of a page without readable text.
	imagePageRows = 25
	// partsAtOnce are read side by side once the first part answered.
	partsAtOnce = 3
	// minReplyTokens is the smallest limit tried when a model refuses more. It
	// is the smallest one a statement was ever read with.
	minReplyTokens = 2048
	// savingTime is kept back from the time of the whole reading, so that the
	// comparison of the rows cannot take what is needed to store them.
	savingTime = time.Minute
)

// partRetryWaits is how long a part waits when the provider asks to slow down.
// Giving up at once would throw away the parts that were already read.
var partRetryWaits = []time.Duration{20 * time.Second, 40 * time.Second}

// replyTokens is the output limit of one statement request. Thinking counts
// against it too: OpenAI advises to keep at least 25,000 tokens for both.
func replyTokens(effort string) int {
	switch effort {
	case "", categorization.EffortNone, categorization.OllamaThinkFalse, categorization.EffortMinimal,
		categorization.EffortLow, categorization.EffortMedium:
		return 32768
	}
	return 65536
}

// statementTimeout leaves one request time to fill its longer reply.
func statementTimeout(effort string) time.Duration {
	return max(5*time.Minute, 2*replyTimeout(effort))
}

var (
	errCutOff     = fmt.Errorf("%w: the reply reached its limit", ingestion.ErrIncompleteExtraction)
	errCapRefused = fmt.Errorf("%w: the output limit is above what the model allows", ErrRejected)
)

// statementStatus maps a refused statement request to its cause.
func statementStatus(status int, body []byte) error {
	switch status {
	case http.StatusOK:
		return nil
	case http.StatusUnauthorized, http.StatusForbidden:
		return ErrUnauthorized
	case http.StatusTooManyRequests:
		var env struct{ Error struct{ Code string } }
		if json.Unmarshal(body, &env) == nil && env.Error.Code == "insufficient_quota" {
			return ErrQuota
		}
		return ErrRateLimited
	case http.StatusBadRequest:
		if text := string(body); strings.Contains(text, "max_tokens") || strings.Contains(text, "max_completion_tokens") {
			return errCapRefused
		}
		return ErrRejected
	case http.StatusNotFound, http.StatusUnprocessableEntity:
		return ErrRejected
	case http.StatusRequestTimeout, http.StatusGatewayTimeout:
		return ErrTimeout
	}
	return ErrUnavailable
}

// statementPart is a run of pages that one request lists the lines of.
type statementPart struct {
	first, last, pages int
	// facts asks for everything that describes the whole statement: its
	// account, period, balances, totals and holdings.
	facts bool
}

func (p statementPart) whole() bool { return p.facts && p.first <= 1 && p.last >= p.pages }

func (p statementPart) prompt() string {
	if p.whole() {
		return extractUserPrompt
	}
	pages := fmt.Sprintf("pages %d to %d", p.first, p.last)
	if p.first == p.last {
		pages = fmt.Sprintf("page %d", p.first)
	}
	rest := `Leave every other field empty.`
	if p.facts {
		rest = `Read every other field, such as statement, summary, balances, doc_totals, positions and closing_balance, from the whole document.`
	}
	return fmt.Sprintf(`This statement has %d pages and is read in parts. For this part, "rows" and "pages" cover only %s, and page numbers are those of the whole document. Use the whole document to decide what is one event and where its place is. List every event whose place is on %s and none whose place is on another page. %s Output only the JSON object described.`,
		p.pages, pages, pages, rest)
}

func (p statementPart) halves() (statementPart, statementPart) {
	a, b := p, p
	a.last = p.first + (p.last-p.first)/2
	b.first, b.facts = a.last+1, false
	return a, b
}

var printedAmount = regexp.MustCompile(`\d[.,]\d{2}\b`)

// statementParts splits a long statement so that every reply can list its lines.
func statementParts(doc ingestion.Document) []statementPart {
	if doc.PDF == nil || len(doc.PDF.Pages) == 0 {
		return []statementPart{{first: 1, last: 1, pages: 1, facts: true}}
	}
	pages := len(doc.PDF.Pages)
	parts := []statementPart{{first: 1, pages: pages, facts: true}}
	size := 0
	for i, page := range doc.PDF.Pages {
		rows := 0
		if strings.TrimSpace(page.Text) == "" {
			rows = imagePageRows
		}
		for _, line := range pageSourceLines(page) {
			if printedAmount.MatchString(line) {
				rows++
			}
		}
		if size > 0 && size+rows > partRows {
			parts = append(parts, statementPart{first: i + 1, pages: pages})
			size = 0
		}
		parts[len(parts)-1].last = i + 1
		size += rows
	}
	return parts
}

// statementQuestion is what one request asks about a statement: to list a part
// of it, or which of the listed rows are repeats.
type statementQuestion struct {
	text    string
	repeats bool
}

// statementReader reads one statement in as many requests as its length needs.
// ask sends one request to the one destination that the owner confirmed.
type statementReader struct {
	ask func(ctx context.Context, q statementQuestion, maxTokens int) (*documentExtraction, error)
	cap atomic.Int64

	mu       sync.Mutex
	done     int
	progress func(done, total int)
	before   func(ctx context.Context) error
}

// mayNotSend is the error of a check that ran before a request.
type mayNotSend struct{ error }

func (e mayNotSend) Unwrap() error { return e.error }

// readStatement asks for every part, joins the answers and then checks the
// joined statement once, so the printed totals still cover all of its lines.
// When there were several answers, one more request compares their rows.
func readStatement(ctx context.Context, doc ingestion.Document, effort, source, method string,
	ask func(ctx context.Context, q statementQuestion, maxTokens int) (*documentExtraction, error),
) (*ingestion.Extraction, error) {
	parts := statementParts(doc)
	r := &statementReader{ask: ask, progress: doc.Progress, before: doc.BeforeSend}
	r.cap.Store(int64(replyTokens(effort)))
	r.finished(parts[0], 0)

	// The first part goes alone: it finds out whether the model accepts the
	// request at all, and a provider can reuse its copy of the document.
	answers := make([][]*documentExtraction, len(parts))
	var err error
	if answers[0], err = r.read(ctx, parts[0]); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var wg sync.WaitGroup
	slots := make(chan struct{}, partsAtOnce)
	for i := 1; i < len(parts); i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			if ctx.Err() != nil {
				return
			}
			answer, err := r.read(ctx, parts[i])
			if err != nil {
				cancel(err)
				return
			}
			answers[i] = answer
		}()
	}
	wg.Wait()
	if ctx.Err() != nil {
		return nil, context.Cause(ctx)
	}

	if doc.Answered != nil {
		doc.Answered()
	}
	joined, several := answers[0][0], false
	for i, list := range answers {
		for k, answer := range list {
			if i+k == 0 {
				continue
			}
			several = true
			joined.Rows = append(joined.Rows, answer.Rows...)
			joined.Pages = append(joined.Pages, answer.Pages...)
		}
	}
	if len(joined.Rows) == 0 && len(joined.Positions) == 0 && strings.TrimSpace(joined.ClosingBalance) == "" {
		return nil, ingestion.ErrEmptyExtraction
	}
	ext, err := buildExtraction(joined, source, doc, method)
	if err != nil || !several || len(ext.Rows) == 0 {
		return ext, err
	}
	if end, ok := ctx.Deadline(); ok {
		var stop context.CancelFunc
		ctx, stop = context.WithDeadline(ctx, end.Add(-savingTime))
		defer stop()
	}
	answer, err := r.request(ctx, statementQuestion{text: repeatsPrompt(ext, joined.Rows), repeats: true}, partRetryWaits)
	if errors.As(err, new(mayNotSend)) && ctx.Err() == nil {
		return nil, err // unlike a failed comparison, this ends the reading
	}
	if err != nil || answer.Repeats == nil {
		ext.Statement.Issues = append(ext.Statement.Issues, ingestion.StatementIssue{Code: "repeats_unchecked",
			Message: "The lines could not be compared with each other. An event that the statement prints in two places may be listed twice."})
		return ext, nil
	}
	repeats := confirmRepeats(ext.Rows, answer.Repeats)
	if len(repeats) == 0 {
		return ext, nil
	}
	notice := repeatsNotice(ext.Rows, repeats)
	joined.leaveOut(repeats)
	if ext, err = buildExtraction(joined, source, doc, method); err != nil {
		return nil, err
	}
	ext.Statement.Issues = append(ext.Statement.Issues, notice)
	return ext, nil
}

// read returns the answers for one part in page order. A part that is cut off,
// or that the model says it did not read completely, is read again as two
// halves. A single page that is cut off fails the read. One that the model
// still cannot read completely is named in the preview, as in a short statement.
func (r *statementReader) read(ctx context.Context, part statementPart) ([]*documentExtraction, error) {
	waits := partRetryWaits
	if part.facts {
		waits = nil
	}
	answer, err := r.request(ctx, statementQuestion{text: part.prompt()}, waits)
	if part.first < part.last && (errors.Is(err, errCutOff) || err == nil && part.leftOpen(answer)) {
		a, b := part.halves()
		first, err := r.read(ctx, a)
		if err != nil {
			return nil, err
		}
		second, err := r.read(ctx, b)
		return append(first, second...), err
	}
	if err != nil {
		return nil, err
	}
	if !part.whole() {
		part.keepOwn(answer)
	}
	r.finished(part, part.last-part.first+1)
	return []*documentExtraction{answer}, nil
}

// request asks once, and again after each of waits while the provider asks to
// slow down.
func (r *statementReader) request(ctx context.Context, q statementQuestion, waits []time.Duration) (*documentExtraction, error) {
	for {
		if r.before != nil {
			if err := r.before(ctx); err != nil {
				return nil, mayNotSend{err}
			}
		}
		limit := r.cap.Load()
		answer, err := r.ask(ctx, q, int(limit))
		switch {
		case errors.Is(err, errCapRefused) && limit > minReplyTokens:
			r.cap.CompareAndSwap(limit, max(limit/2, minReplyTokens))
		case errors.Is(err, ErrRateLimited) && len(waits) > 0:
			select {
			case <-time.After(waits[0]):
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			waits = waits[1:]
		default:
			return answer, err
		}
	}
}

// leftOpen reports whether the model says that a page of this part was not read
// completely. A statement that fits one request keeps its one reading.
func (p statementPart) leftOpen(answer *documentExtraction) bool {
	return !p.whole() && slices.ContainsFunc(answer.Pages, func(page documentPage) bool {
		return page.Page >= p.first && page.Page <= p.last && !page.Complete
	})
}

// keepOwn drops what another part answers for, so no line counts twice.
func (p statementPart) keepOwn(answer *documentExtraction) {
	rows := answer.Rows[:0]
	for _, row := range answer.Rows {
		if row.Page == 0 && p.first == p.last {
			row.Page = p.first
		}
		if row.Page == 0 || row.Page >= p.first && row.Page <= p.last {
			rows = append(rows, row)
		}
	}
	pages := answer.Pages[:0]
	for _, page := range answer.Pages {
		if page.Page >= p.first && page.Page <= p.last {
			pages = append(pages, page)
		}
	}
	answer.Rows, answer.Pages = rows, pages
}

func (r *statementReader) finished(part statementPart, pages int) {
	if r.progress == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.done += pages
	r.progress(r.done, part.pages)
}
