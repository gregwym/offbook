package ai

import (
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// buildExtraction converts model JSON into the neutral, deterministically
// re-validated extraction. When local PDF facts or structured page metadata
// are present it also runs source checks; failures become blocking issues and
// can never be committed as a partial import.
func buildExtraction(parsed *documentExtraction, source string, doc ingestion.Document, method string) (*ingestion.Extraction, error) {
	ext := &ingestion.Extraction{Source: source, DocTotals: parsed.DocTotals}
	for i, r := range parsed.Rows {
		row := ingestion.NewRow(i+1, r.Date, r.Amount, r.Description, r.Confidence)
		row.Reference = r.Reference
		row.Currency = r.Currency
		row.Raw = []string{r.Date, r.Description, r.Amount, r.Symbol, r.Quantity, r.Activity, r.Reference, r.Currency, r.AssetKind}
		row.Page = r.Page
		row.SourceText = strings.TrimSpace(r.SourceText)
		row.SourceLocator = strings.TrimSpace(r.SourceLocator)
		row.MemoLines = append([]string{}, r.MemoLines...)
		row.BalanceAfter = strings.TrimSpace(r.BalanceAfter)
		if r.PostedDate != "" {
			if t, err := time.Parse("2006-01-02", strings.TrimSpace(r.PostedDate)); err == nil {
				row.PostedDate = t
			}
		}
		ext.Rows = append(ext.Rows, ingestion.WithActivity(row, r.Activity, r.Symbol, r.AssetKind, r.Quantity, r.Amount, r.Description))
	}
	stmtDate, _ := ingestion.ParseStatementDate(parsed.StatementDate)
	for i, p := range parsed.Positions {
		ext.Positions = append(ext.Positions, ingestion.NewPosition(
			i+1, p.Symbol, p.Name, p.AssetKind, p.Quantity, p.Price, p.Value, p.AsOf, stmtDate, p.Confidence))
	}
	if bal, at, ok := ingestion.ParseClosingBalance(parsed.ClosingBalance, parsed.StatementDate); ok {
		ext.ClosingBalance, ext.ClosingBalanceAt = &bal, &at
	}

	track := doc.PDF != nil || method != "" || len(parsed.Pages) > 0 || len(parsed.Balances) > 0 ||
		parsed.Statement.Institution != "" || parsed.Statement.AccountLastFour != "" || parsed.Summary.Closing != ""
	if !track {
		return ext, nil
	}

	pageCount := 0
	if doc.PDF != nil {
		pageCount = len(doc.PDF.Pages)
	} else if parsed.Statement.PageCount > 0 {
		pageCount = parsed.Statement.PageCount
	} else if len(doc.PageImages) > 0 {
		pageCount = len(doc.PageImages)
	} else {
		pageCount = 1
	}
	meta := &ingestion.StatementMetadata{
		Institution:        strings.TrimSpace(parsed.Statement.Institution),
		AccountType:        strings.ToLower(strings.TrimSpace(parsed.Statement.AccountType)),
		AccountLastFour:    normalizeLastFour(parsed.Statement.AccountLastFour),
		Currency:           strings.ToUpper(strings.TrimSpace(parsed.Statement.Currency)),
		PeriodStart:        strings.TrimSpace(parsed.Statement.PeriodStart),
		PeriodEnd:          strings.TrimSpace(parsed.Statement.PeriodEnd),
		ClosingDate:        strings.TrimSpace(parsed.Statement.ClosingDate),
		InstitutionAddress: strings.TrimSpace(parsed.Statement.InstitutionAddress),
		HolderNames:        parsed.Statement.HolderNames,
		PageCount:          pageCount,
		Summary: ingestion.StatementSummary{
			Debits: parsed.Summary.Debits, Credits: parsed.Summary.Credits, Net: parsed.Summary.Net,
			Opening: parsed.Summary.Opening, Closing: parsed.Summary.Closing,
			DebitCount: parsed.Summary.DebitCount, CreditCount: parsed.Summary.CreditCount,
		},
		Balances:         parsed.Balances,
		ExtractionMethod: method,
		TargetHost:       doc.TargetHost,
		Model:            doc.Model,
		Effort:           doc.Effort,
	}
	if parsed.CreditCard != nil {
		meta.CreditCard = &ingestion.CreditCardMetadata{
			StatementBalance: parsed.CreditCard.StatementBalance,
			MinimumPayment:   parsed.CreditCard.MinimumPayment,
			DueDate:          parsed.CreditCard.DueDate,
		}
	}
	addIssue := func(code, severity, message string, page int) {
		meta.Issues = append(meta.Issues, ingestion.StatementIssue{Code: code, Message: message, Page: page, Severity: severity})
	}

	// Every physical page must be accounted for exactly once by the model.
	reported := map[int]documentPage{}
	for _, p := range parsed.Pages {
		if p.Page < 1 || p.Page > pageCount {
			addIssue("page_missing", "blocking", fmt.Sprintf("The response names page %d, but the file has %d pages.", p.Page, pageCount), p.Page)
			continue
		}
		if _, dup := reported[p.Page]; dup {
			addIssue("page_missing", "blocking", fmt.Sprintf("Page %d was reported more than once.", p.Page), p.Page)
			continue
		}
		reported[p.Page] = p
		sp := ingestion.StatementPage{Page: p.Page, Kind: p.Kind, Rows: p.Rows, Complete: p.Complete}
		if doc.PDF != nil && p.Page <= len(doc.PDF.Pages) {
			pg := doc.PDF.Pages[p.Page-1]
			sp.Width, sp.Height = pg.Width, pg.Height
			sp.TextAvailable = strings.TrimSpace(pg.Text) != ""
			if !sp.TextAvailable {
				meta.ImageOnlyPages = append(meta.ImageOnlyPages, p.Page)
				addIssue("image_only", "warning", fmt.Sprintf("Page %d has no readable text layer; verify its rows against the image.", p.Page), p.Page)
			}
		} else if doc.PDF == nil && method == "photo" {
			// A photo has no independently readable text layer; every figure
			// stays explicitly marked as image-verified.
			sp.TextAvailable = false
			meta.ImageOnlyPages = append(meta.ImageOnlyPages, p.Page)
			addIssue("image_only", "warning", fmt.Sprintf("Page %d is an image; verify its rows against the original photo.", p.Page), p.Page)
		}
		meta.Pages = append(meta.Pages, sp)
	}
	for page := 1; page <= pageCount; page++ {
		p, ok := reported[page]
		if !ok {
			addIssue("page_missing", "blocking", fmt.Sprintf("Page %d is missing from the extraction.", page), page)
			continue
		}
		if !p.Complete {
			addIssue("incomplete", "blocking", fmt.Sprintf("Page %d could not be read completely.", page), page)
		}
	}
	meta.ProcessedPages = len(reported)
	// Keep page cards in physical order regardless of model ordering.
	sortPages(meta.Pages)

	// Every row needs a source page, and a page with text is checked against
	// that page's words in the original PDF.
	for i := range ext.Rows {
		r := &ext.Rows[i]
		if r.Page == 0 && pageCount == 1 {
			r.Page = 1
		}
		if r.Page < 1 || r.Page > pageCount {
			addIssue("missing_source_page", "blocking", fmt.Sprintf("Line %d has no valid source page.", r.Line), r.Page)
			continue
		}
		if doc.PDF == nil || r.Page > len(doc.PDF.Pages) {
			continue
		}
		text := doc.PDF.Pages[r.Page-1].Text
		if strings.TrimSpace(text) == "" {
			continue
		}
		if r.Valid() && !r.Report() {
			digits := onlyDigits(r.Amount.Abs().String())
			pageDigits := onlyDigits(text)
			if digits != "" && !strings.Contains(pageDigits, digits) {
				addIssue("source_mismatch", "blocking", fmt.Sprintf("Line %d amount was not found on page %d.", r.Line, r.Page), r.Page)
			}
			if !containsDescriptionToken(text, r.Description) {
				addIssue("source_mismatch", "warning", fmt.Sprintf("Line %d description needs a source check on page %d.", r.Line, r.Page), r.Page)
			}
		}
	}

	// Independent arithmetic checks: any proven mismatch blocks the whole
	// preview rather than inviting a partial commit. These run against every
	// extracted row, including rows already present in the ledger.
	for _, b := range meta.Balances {
		switch strings.ToLower(strings.TrimSpace(b.Kind)) {
		case "opening":
			if meta.Summary.Opening == "" {
				meta.Summary.Opening = b.Amount
			}
		case "closing":
			if meta.Summary.Closing == "" {
				meta.Summary.Closing = b.Amount
			}
		}
	}
	rowDebits, rowCredits, rowNet := decimal.Zero, decimal.Zero, decimal.Zero
	var debitCount, creditCount int
	var running *decimal.Decimal
	if op, ok := decimalFrom(meta.Summary.Opening); ok {
		copy := op
		running = &copy
	}
	for _, row := range ext.Rows {
		if !row.Valid() || row.Report() || row.Symbol != "" {
			continue
		}
		rowNet = rowNet.Add(row.Amount)
		if row.Amount.IsNegative() {
			rowDebits = rowDebits.Add(row.Amount.Abs())
			debitCount++
		} else if row.Amount.IsPositive() {
			rowCredits = rowCredits.Add(row.Amount)
			creditCount++
		}
		if row.BalanceAfter != "" {
			after, ok := decimalFrom(row.BalanceAfter)
			if !ok {
				addIssue("unbalanced", "blocking", fmt.Sprintf("Line %d has an unreadable running balance.", row.Line), row.Page)
			} else if running != nil && !running.Add(row.Amount).Equal(after) {
				addIssue("unbalanced", "blocking", fmt.Sprintf("Line %d breaks the statement's running balance chain.", row.Line), row.Page)
			} else {
				copy := after
				running = &copy
			}
		}
	}
	opening, okO := decimalFrom(meta.Summary.Opening)
	closing, okC := decimalFrom(meta.Summary.Closing)
	net, okN := decimalFrom(meta.Summary.Net)
	if okO && okC && okN && !opening.Add(net).Equal(closing) {
		addIssue("unbalanced", "blocking", "The statement's opening balance plus movement does not equal its closing balance.", 0)
	}
	if ext.ClosingBalance != nil && okC && !ext.ClosingBalance.Equal(closing) {
		addIssue("unbalanced", "blocking", "The statement's reported closing balance conflicts with the preview balance.", 0)
	}
	if meta.Summary.DebitCount > 0 && meta.Summary.DebitCount != debitCount {
		addIssue("unbalanced", "blocking", "The statement's debit count does not match the extracted outflows.", 0)
	}
	if meta.Summary.CreditCount > 0 && meta.Summary.CreditCount != creditCount {
		addIssue("unbalanced", "blocking", "The statement's credit count does not match the extracted inflows.", 0)
	}
	if d, ok := decimalFrom(meta.Summary.Debits); meta.Summary.Debits != "" {
		if !ok || !d.Abs().Equal(rowDebits) {
			addIssue("unbalanced", "blocking", "The statement's listed debit total does not match the extracted outflows.", 0)
		}
	}
	if c, ok := decimalFrom(meta.Summary.Credits); meta.Summary.Credits != "" {
		if !ok || !c.Abs().Equal(rowCredits) {
			addIssue("unbalanced", "blocking", "The statement's listed credit total does not match the extracted inflows.", 0)
		}
	}
	if okN && !net.IsZero() {
		// Listed net may use the opposite sign convention; accept either sign
		// only when the movement is otherwise proven consistent.
		if !net.Equal(rowNet) && !net.Neg().Equal(rowNet) && (!okO || !okC) {
			addIssue("unbalanced", "blocking", "The statement's listed net movement does not match the extracted rows.", 0)
		}
	}
	ext.Statement = meta
	return ext, nil
}

func sortPages(pages []ingestion.StatementPage) {
	for i := 1; i < len(pages); i++ {
		for j := i; j > 0 && pages[j].Page < pages[j-1].Page; j-- {
			pages[j], pages[j-1] = pages[j-1], pages[j]
		}
	}
}

func decimalFrom(s string) (decimal.Decimal, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return decimal.Zero, false
	}
	d, err := decimal.NewFromString(strings.ReplaceAll(s, ",", ""))
	return d, err == nil
}

func normalizeLastFour(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	digits := b.String()
	if len(digits) > 4 {
		digits = digits[len(digits)-4:]
	}
	return digits
}

func onlyDigits(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return strings.TrimLeft(b.String(), "0")
}

func containsDescriptionToken(pageText, description string) bool {
	lower := strings.ToLower(pageText)
	for _, field := range strings.FieldsFunc(strings.ToLower(description), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if len([]rune(field)) >= 3 && strings.Contains(lower, field) {
			return true
		}
	}
	return strings.TrimSpace(description) == ""
}
