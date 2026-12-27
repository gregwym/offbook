package ai

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// Parts of a statement are read side by side, so none of them knows what the
// others listed. One more request shows the model all rows at once and asks
// which of them tell the same event. Code only confirms what the model names.

// repeatedRow says that a row tells the event that another row, which stays,
// already tells. Both are numbered from 1.
type repeatedRow struct {
	Row    count `json:"row"`
	SameAs count `json:"same_as"`
}

const repeatsRequest = `This statement was read in parts, each by a reader that did not see the rows of the others. So an event that is printed in several places can have been listed more than once. Below are all rows of all parts, each with its number, its page and the text it was read from, and then what they add up to.

This time, do not extract. Find every row that tells an event which another row already tells, by the rule "One event, one row":
- Compare the rows with the whole document. Look for events printed far apart: in a list and in its details, in a summary and in a table, at the end of a page and again on the next one.
- An event with several rows, such as units released, withheld and sold and the money paid out, is repeated row by row. Name each row that is there twice, not only one of them.
- A repeated row has the same asset, quantity and amount as the row it repeats. Rows that differ in one of these are not repeats, whatever else they share.
- Like figures do not make one event. Two awards released on one day, two orders alike or the same payment in two months are events of their own: the document prints each of them with a number, a day or a line of its own, often next to each other in one table. When the document does not show that two rows are one event, leave both.
- The totals prove nothing here. The rows of units that came and left on one day add up to zero, so everything can add up although they are listed twice, and a difference can have another cause. Never name a row to make a total fit.

Output only {"repeats":[{"row":0,"same_as":0}]}, with one entry for each row to leave out: "row" is its number, and "same_as" is the number of the row that stays. A row that stays is never left out itself. When nothing is repeated, output {"repeats":[]}.`

// repeatsPrompt lists what all parts read. The references are those of the
// answers, because a row keeps only one that identifies it.
func repeatsPrompt(ext *ingestion.Extraction, read []extractedRow) string {
	type listed struct {
		Row         int    `json:"row"`
		Page        int    `json:"page"`
		Date        string `json:"date"`
		Asset       string `json:"asset,omitempty"`
		Quantity    string `json:"quantity,omitempty"`
		Amount      string `json:"amount,omitempty"`
		Activity    string `json:"activity,omitempty"`
		Reference   string `json:"reference,omitempty"`
		Description string `json:"description"`
		SourceText  string `json:"source_text"`
	}
	var b strings.Builder
	b.WriteString(repeatsRequest + "\n\nRows:\n")
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	for i, r := range ext.Rows {
		if !r.Valid() {
			continue
		}
		row := listed{Row: i + 1, Page: r.Page, Date: r.Date.Format(time.DateOnly), Activity: r.Activity, Reference: read[i].Reference, Description: r.Description, SourceText: r.SourceText}
		if r.Symbol == "" {
			row.Amount = r.Amount.String()
		} else {
			row.Asset, row.Quantity = assetName(r), r.Amount.String()
			if r.Cash != nil {
				row.Amount = r.Cash.String()
			}
		}
		_ = enc.Encode(row) // a strings.Builder never fails
	}
	b.WriteString("\nOpening, changes by the rows, and closing:\n")
	checks := ingestion.CheckAssets(ext)
	for _, c := range checks {
		opening, closing := "not printed", "not printed"
		if c.Opening != nil {
			opening = c.Opening.String()
		}
		if c.Closing != nil {
			closing = c.Closing.String()
		}
		_, _ = fmt.Fprintf(&b, "%s: %s, %s, %s\n", cmp.Or(c.Asset, "cash"), opening, c.Changes, closing)
	}
	if len(checks) == 0 {
		s := ext.Statement.Summary
		_, _ = fmt.Fprintf(&b, "cash: %s, %s, %s\n", cmp.Or(s.Opening, "not printed"), ingestion.CashMovement(ext.Rows).Net, cmp.Or(s.Closing, "not printed"))
	}
	return b.String()
}

func assetName(r ingestion.ParsedRow) string { return cmp.Or(r.Security, r.Symbol) }

// confirmRepeats returns the rows to leave out, each with the row that stays, as
// indexes into rows. The model decides what is one event. A row goes only when
// the row that stays has exactly its asset, units and money and comes from
// another place: one place that prints two like lines prints two events.
func confirmRepeats(rows []ingestion.ParsedRow, named []repeatedRow) map[int]int {
	out := map[int]int{}
	places := map[int][]int{} // the rows that each staying row stands for
	for _, n := range named {
		again, stays := int(n.Row)-1, int(n.SameAs)-1
		if min(again, stays) < 0 || max(again, stays) >= len(rows) || again == stays || places[again] != nil || !sameFigures(rows[again], rows[stays]) {
			continue
		}
		if _, gone := out[again]; gone {
			continue
		}
		if _, gone := out[stays]; gone {
			continue
		}
		group := places[stays]
		if group == nil {
			group = []int{stays}
		}
		if slices.ContainsFunc(group, func(i int) bool {
			return rows[i].Page == rows[again].Page && rows[i].SourceText == rows[again].SourceText
		}) {
			continue
		}
		out[again], places[stays] = stays, append(group, again)
	}
	return out
}

func sameFigures(a, b ingestion.ParsedRow) bool {
	if !a.Valid() || !b.Valid() || a.Report() || b.Report() || a.Symbol != b.Symbol || !a.Amount.Equal(b.Amount) {
		return false
	}
	return a.Cash == nil && b.Cash == nil || a.Cash != nil && b.Cash != nil && a.Cash.Equal(*b.Cash)
}

// leaveOut removes the repeats, and takes them off the count of their page.
func (d *documentExtraction) leaveOut(repeats map[int]int) {
	rows := d.Rows[:0:0]
	for i, r := range d.Rows {
		if _, gone := repeats[i]; !gone {
			rows = append(rows, r)
			continue
		}
		for k := range d.Pages {
			if d.Pages[k].Page == r.Page && d.Pages[k].Rows > 0 {
				d.Pages[k].Rows--
			}
		}
	}
	d.Rows = rows
}

// repeatsNotice names each row that was left out, so that the owner can see when
// the model took two events for one.
func repeatsNotice(rows []ingestion.ParsedRow, repeats map[int]int) ingestion.StatementIssue {
	var list []string
	line := 0
	lines := map[int]int{} // the numbers in the preview, without the repeats
	for i := range rows {
		if _, gone := repeats[i]; !gone {
			line++
			lines[i] = line
		}
	}
	for i, r := range rows {
		stays, gone := repeats[i]
		if !gone {
			continue
		}
		figure := r.Amount.String()
		if r.Symbol != "" {
			figure += " " + assetName(r)
		}
		list = append(list, fmt.Sprintf("%s on %s, %s, page %d (line %d)", r.Description, r.Date.Format(time.DateOnly), figure, r.Page, lines[stays]))
	}
	lead := "1 row repeats an event of another line and is left out: "
	if len(list) > 1 {
		lead = fmt.Sprintf("%d rows repeat an event of another line and are left out: ", len(list))
	}
	return ingestion.StatementIssue{Code: "repeats_left_out", Message: lead + strings.Join(list, "; ") + "."}
}
