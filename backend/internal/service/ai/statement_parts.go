package ai

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

const (
	// partRows is how many printed lines with an amount one reply lists. A line
	// is about 200 tokens of JSON, so a full part leaves most of the reply for
	// the model's thinking, which counts against the same limit.
	partRows = 40
	// imagePageRows is the assumed length of a page without readable text.
	imagePageRows = 25
	// savingTime is kept back from the time of the whole reading, so that the
	// comparison of the rows cannot take what is needed to store them.
	savingTime = time.Minute
)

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
		return statementUserPrompt
	}
	pages := fmt.Sprintf("pages %d to %d", p.first, p.last)
	if p.first == p.last {
		pages = fmt.Sprintf("page %d", p.first)
	}
	rest := fmt.Sprintf(`List in "positions" only the lots or plans printed on %s, and leave every other field empty.`, pages)
	if p.facts {
		rest = fmt.Sprintf(`Read every other field, such as statement, summary, balances, doc_totals, position_totals and closing_balance, from the whole document. List in "positions" only the lots or plans printed on %s.`, pages)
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

// statementReader reads one statement in as many requests as its length needs.
type statementReader struct {
	*client
	files []content

	mu       sync.Mutex
	done     int
	progress func(done, total int)
}

// request asks about the whole document.
func (r *statementReader) request(ctx context.Context, prompt string, format map[string]any, waits []time.Duration) (*documentExtraction, error) {
	text, err := r.ask(ctx, question{kind: "statement", system: statementSystemPrompt, files: r.files, user: prompt, format: format, waits: waits})
	if err != nil {
		return nil, err
	}
	return parseExtractionJSON(text)
}

// statement asks for every part, joins the answers and then checks the joined
// statement once, so the printed totals still cover all of its lines. When there
// were several answers, one more request compares their rows.
func (r *statementReader) statement(ctx context.Context, doc ingestion.Document, source, method string) (*ingestion.Extraction, error) {
	parts := statementParts(doc)
	r.finished(parts[0], 0)
	answers, err := inParts(ctx, parts, r.read)
	if err != nil {
		return nil, err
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
			joined.Positions = append(joined.Positions, answer.Positions...)
			if note := strings.TrimSpace(answer.Notes); note != "" {
				if joined.Notes != "" {
					joined.Notes += "\n"
				}
				joined.Notes += note
			}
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
	answer, err := r.request(ctx, repeatsPrompt(ext, joined.Rows), repeatsFormat, retryWaits)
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
	waits := retryWaits
	if part.facts {
		waits = nil
	}
	answer, err := r.request(ctx, part.prompt(), statementFormat(), waits)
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
	positions := answer.Positions[:0]
	for _, position := range answer.Positions {
		if position.Page == 0 && p.first == p.last {
			position.Page = p.first
		}
		if position.Page == 0 || position.Page >= p.first && position.Page <= p.last {
			positions = append(positions, position)
		}
	}
	answer.Positions = positions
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
