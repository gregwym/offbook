package handler

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ai"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// csvImport reads a CSV as one more kind of statement. The values always come
// from the file. AI, if the owner allowed it, names the columns that local rules
// do not know and says what the lines mean. It is a help: without an answer the
// owner decides what it would have.
type csvImport struct {
	svc               *service.TransactionService
	target            *service.ResolvedProvider // nil without AI
	userID, accountID int64
}

func (csvImport) Name() string { return "csv" }

func (csvImport) Handles(mime string) bool { return ingestion.CSVExtractor{}.Handles(mime) }

func (r csvImport) Extract(ctx context.Context, doc ingestion.Document) (*ingestion.Extraction, error) {
	src := &ingestion.CSVSource{Data: doc.Data, ChosenAt: doc.ChosenAt, Chosen: doc.CSVMapping}
	var reader *ai.CSVReader
	if r.target != nil {
		var err error
		if reader, err = ai.NewCSVReader(r.target, doc); err != nil {
			return nil, err
		}
	}
	asked, err := r.columns(ctx, reader, doc, src)
	if err != nil {
		return nil, err
	}
	if src.Open == nil && reader != nil && src.AIFailed == "" {
		read, err := r.lines(ctx, reader, src)
		if err != nil {
			return nil, err
		}
		asked = asked || read
	}
	if asked && src.AIFailed != "all" && doc.Answered != nil {
		doc.Answered()
	}
	return &ingestion.Extraction{Source: "csv", CSV: src}, nil
}

// columns finds the columns of a file, and reports whether AI was asked. Those
// that the owner chose stay as they are. Without a column that a file of units
// needs, a sale would look like a purchase, so AI is asked about that one too. It
// also says whether a file with money in only is one that prints no signs.
func (r csvImport) columns(ctx context.Context, reader *ai.CSVReader, doc ingestion.Document, src *ingestion.CSVSource) (asked bool, err error) {
	parse := func(mapping ingestion.ColumnMapping) (*ingestion.Extraction, error) {
		doc := doc
		doc.CSVMapping = mapping
		return ingestion.CSVExtractor{}.Extract(ctx, doc)
	}
	ext, err := parse(doc.CSVMapping)
	var open *ingestion.UnmappableError
	if err != nil && !errors.As(err, &open) {
		if errors.Is(err, ingestion.ErrEmptyFile) || errors.Is(err, ingestion.ErrNoDataRows) || errors.Is(err, ingestion.ErrSeveralAccounts) {
			return false, err
		}
		return false, fmt.Errorf("%w: %w", ingestion.ErrUnreadableCSV, err)
	}
	foreign := false
	if open == nil {
		if foreign, err = r.moneyInOtherCurrency(ctx, ext); err != nil {
			return false, err
		}
	}
	if reader != nil && !doc.CSVMapping.HasColumns() && (open != nil || foreign || ext.OnlyIn || ext.Mapping.LacksTradeColumn()) {
		seen := open
		if seen == nil {
			seen = &ingestion.UnmappableError{Headers: ext.Headers, Samples: ext.Samples}
		}
		suggested, err := r.suggest(ctx, reader, seen, doc.Data, src)
		switch {
		case err != nil:
			return true, err
		case suggested == nil: // src says why
		case open == nil:
			if filled, err := parse(ext.Mapping.Completed(suggested.Mapping)); err == nil {
				ext = filled
			}
		case suggested.Result != nil:
			ext, open = suggested.Result.Extraction(), nil
		default:
			open.Suggestion, open.Samples = &suggested.Mapping, suggested.Samples
			if len(suggested.Missing) > 0 {
				open.Missing = suggested.Missing
			}
		}
		asked = true
	}
	// No answer says which currency the money is in, so the owner does.
	if open == nil {
		if foreign, err = r.moneyInOtherCurrency(ctx, ext); err != nil {
			return asked, err
		}
		if src.Mapping = ext.Mapping; foreign {
			open = &ingestion.UnmappableError{Missing: []string{ingestion.FieldCurrency}, Headers: ext.Headers, Samples: ext.Samples, Suggestion: &ext.Mapping}
		}
	}
	if src.Open = open; open != nil {
		src.Mapping = ingestion.ColumnMapping{}
	}
	return asked, nil
}

// suggest asks AI for the columns with the headings and a few rows. The answer is
// checked against the whole file.
func (r csvImport) suggest(ctx context.Context, reader *ai.CSVReader, seen *ingestion.UnmappableError, data []byte, src *ingestion.CSVSource) (*ingestion.SuggestedMapping, error) {
	rows := make([][]string, len(seen.Samples))
	for i, sample := range seen.Samples {
		rows[i] = sample.Values
	}
	proposal, err := reader.Columns(ctx, seen.Headers, rows)
	if err != nil {
		return nil, unanswered(ctx, src, err)
	}
	return ingestion.ApplyMappingProposal(data, proposal)
}

// unanswered notes why AI gave no answer. An error that ends the reading comes
// back instead.
func unanswered(ctx context.Context, src *ingestion.CSVSource, err error) error {
	if ctx.Err() != nil || errors.As(err, new(ai.Stopped)) {
		return err
	}
	src.AIFailed, src.AIFailure = "all", noAnswerReason(err)
	return nil
}

func noAnswerReason(err error) string {
	switch {
	case errors.Is(err, ai.ErrUnauthorized):
		return "The selected connection rejected its saved key. Ask an administrator to update the connection in Settings."
	case errors.Is(err, ai.ErrQuota):
		return "The selected AI account has reached its quota or billing limit."
	case errors.Is(err, ai.ErrRateLimited):
		return "The provider asked us to slow down."
	case errors.Is(err, ai.ErrTimeout):
		return "The answer took too long."
	case errors.Is(err, ingestion.ErrIncompleteExtraction):
		return "The answer was not complete."
	case errors.Is(err, ai.ErrRejected), errors.Is(err, ai.ErrUnsupported):
		return "The selected model rejected the request."
	}
	return "The provider did not answer."
}

// moneyInOtherCurrency reports whether a file prints currencies, one of them not
// the account's, without a word on which is the currency of its money. That money
// would silently count as the account's.
func (r csvImport) moneyInOtherCurrency(ctx context.Context, ext *ingestion.Extraction) (bool, error) {
	if len(ext.Currencies) == 0 {
		return false, nil
	}
	own, err := r.svc.ImportCurrency(ctx, r.userID, r.accountID)
	return slices.ContainsFunc(ext.Currencies, func(code string) bool { return !strings.EqualFold(code, own) }), err
}

// lines asks AI about the whole file if the preview leaves a question that the
// words of the file can answer, and reports whether it did.
func (r csvImport) lines(ctx context.Context, reader *ai.CSVReader, src *ingestion.CSVSource) (asked bool, err error) {
	preview, ext, err := r.svc.PreviewCSV(ctx, r.userID, r.accountID, src)
	if err != nil {
		return false, err
	}
	account, err := r.svc.ImportAccount(ctx, r.userID, r.accountID)
	if err != nil {
		return false, err
	}
	portfolio := model.IsPortfolioAccountType(account.AccountType)
	needed, alike := csvUnresolvedLines(ext, portfolio)
	file := csvFileInput(ext, needed)
	file.Unsigned, file.Portfolio = ext.Mapping.Unsigned, portfolio
	if len(file.Rows) == 0 || len(needed) == 0 && !readsBetterWithAI(preview) {
		return false, nil
	}
	reading, err := reader.Lines(ctx, file)
	if err != nil {
		return true, unanswered(ctx, src, err)
	}
	for first, lines := range alike {
		if activity, ok := reading.Activities[first]; ok {
			for _, line := range lines {
				reading.Activities[line] = activity
				needed = append(needed, line)
			}
		}
	}
	src.Activities = acceptedActivities(ctx, src, reading.Activities, needed)
	src.Kinds, src.Same = reading.Kinds, reading.Same
	if reading.Failure != nil {
		src.AIFailed, src.AIFailure = "part", noAnswerReason(reading.Failure)
	}
	return true, nil
}

// csvUnresolvedLines are rows whose date and amount parsed but whose activity
// local rules could not settle. In an investment account that includes money
// with a word no rule knows. Such lines with the same words and direction are
// one question: the line that is asked keeps the others in the second result.
func csvUnresolvedLines(ext *ingestion.Extraction, portfolio bool) ([]int, map[int][]int) {
	if ext == nil {
		return nil, nil
	}
	type wording struct {
		activity, description string
		out                   bool
	}
	var needed []int
	asked, alike := map[wording]int{}, map[int][]int{}
	for _, row := range ext.Rows {
		switch {
		case row.Err != "" && row.ActivityUnresolved:
			needed = append(needed, row.Line)
		case portfolio && row.Undecided():
			key := wording{row.Stated, row.Description, row.Amount.IsNegative()}
			if first, ok := asked[key]; ok {
				alike[first] = append(alike[first], row.Line)
				continue
			}
			asked[key] = row.Line
			needed = append(needed, row.Line)
		}
	}
	return needed, alike
}

// csvFileInput builds what AI reads of a file: every line with a date, also of a
// note that moves nothing, with all of its cells, and each symbol with its name.
// A column that identifies a person or an account is never included, and neither
// is a text without a date, although its words can stand in the date column.
func csvFileInput(ext *ingestion.Extraction, needed []int) ai.CSVFile {
	m := ext.Mapping
	file := ai.CSVFile{Needed: needed, Mapping: map[string]string{}}
	for meaning, name := range map[string]string{
		"date": m.Date, "description": m.Description, "activity": m.Activity, "symbol": m.Symbol, "units": m.Quantity,
		"amount": m.Amount, "money out": m.Debit, "money in": m.Credit, "balance": m.Balance, "currency": m.Currency,
	} {
		if name != "" {
			file.Mapping[meaning] = name
		}
	}
	var lines []ingestion.ParsedRow
	for _, note := range ext.Notes {
		if note.Raw != nil {
			lines = append(lines, ingestion.ParsedRow{Line: note.Line, Date: note.Date, Raw: note.Raw})
		}
	}
	for _, row := range ext.Rows {
		if len(row.Raw) > 0 && !row.Date.IsZero() {
			lines = append(lines, row)
		}
	}
	slices.SortFunc(lines, func(a, b ingestion.ParsedRow) int { return a.Line - b.Line })
	cells := make([][]string, len(lines))
	for i, line := range lines {
		cells[i] = line.Raw
	}
	var kept []int
	for i, header := range ext.Headers {
		if !ingestion.SensitiveColumn(header, cells, i) {
			kept = append(kept, i)
			file.Columns = append(file.Columns, header)
		}
	}
	at := func(raw []string, name string) string {
		i := slices.IndexFunc(ext.Headers, func(h string) bool {
			return name != "" && strings.EqualFold(strings.TrimSpace(h), strings.TrimSpace(name))
		})
		if i < 0 || i >= len(raw) {
			return ""
		}
		return strings.TrimSpace(raw[i])
	}
	for _, line := range lines {
		row := ai.CSVRow{Line: line.Line, Cells: make([]string, len(kept))}
		for to, from := range kept {
			if from < len(line.Raw) {
				row.Cells[to] = strings.TrimSpace(line.Raw[from])
			}
		}
		file.Rows = append(file.Rows, row)
	}
	for _, row := range ext.Rows {
		if len(row.Raw) == 0 || row.Date.IsZero() || !row.Valid() && !row.ActivityUnresolved {
			continue // it names no security that this import can bring in
		}
		if code := strings.ToUpper(at(row.Raw, m.Symbol)); code != "" && !slices.ContainsFunc(file.Securities, func(s ai.CSVSecurity) bool { return s.Symbol == code }) {
			file.Securities = append(file.Securities, ai.CSVSecurity{Symbol: code, Name: cmp.Or(ext.Names[code], at(row.Raw, m.Description))})
		}
	}
	return file
}

// readsBetterWithAI: the preview leaves a question that the words of the file
// can answer, or takes a security below zero.
func readsBetterWithAI(res *service.ImportResult) bool {
	return len(res.Oversold) > 0 || slices.ContainsFunc(res.AssetTypes, func(t service.AssetTypePreview) bool { return t.Kind == "" })
}

// acceptedActivities checks the proposed activities against the file's own
// values. An answer that is out of range or that the line contradicts is dropped,
// so that the line stays open for the owner. A trade whose units the file does not
// print stays open too: as plain money it would look done while the holding is
// wrong.
func acceptedActivities(ctx context.Context, src *ingestion.CSVSource, proposed map[int]string, needed []int) map[int]string {
	accepted := map[int]string{}
	for line, raw := range proposed {
		if activity := ingestion.NormalizeActivityChoice(raw); activity != "" && slices.Contains(needed, line) {
			accepted[line] = activity
		}
	}
	for len(accepted) > 0 {
		parsed, err := ingestion.CSVExtractor{}.Extract(ctx, ingestion.Document{Data: src.Data, ChosenAt: src.ChosenAt, CSVMapping: src.Mapping, CSVActivities: accepted})
		if err != nil {
			return nil
		}
		fits := map[int]bool{}
		for _, row := range parsed.Rows {
			fits[row.Line] = row.Valid() || row.TradeWithoutUnits()
		}
		before := len(accepted)
		maps.DeleteFunc(accepted, func(line int, _ string) bool { return !fits[line] })
		if len(accepted) == before {
			return accepted
		}
	}
	return nil
}
