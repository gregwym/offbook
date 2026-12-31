package mcptools

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/mcpserver"
	"github.com/gregwym/offbook/backend/internal/service"
)

// View is one thing a client can read. category, shared and household are the
// authorization metadata every view must declare where it is defined.
type View struct {
	Name  string            `json:"view"`
	About string            `json:"about"`
	Input map[string]string `json:"input,omitempty"`

	// category is the data category a limited key needs to read this view;
	// mcpscope.Always is for catalogues and display settings.
	category string
	// shared marks a view whose shared input selects the household book.
	shared bool
	// household marks a view the household book can read (with shared:true
	// unless either is set).
	household bool
	either    bool

	read func(ctx context.Context, userID int64, raw json.RawMessage) (Result, error)
}

// Result is what a view returns.
type Result struct {
	// Source says where the data came from when it is not Offbook's ledger.
	Source string    `json:"source"`
	ReadAt time.Time `json:"read_at"`
	Data   any       `json:"data"`
	// Total counts all matches when Data is one page of them.
	Total *int64 `json:"total,omitempty"`
	// SpendTotal adds up all matches of a spending search in SpendCurrency;
	// SpendComplete is false when a matched line had no rate on its day.
	SpendTotal    *string `json:"spend_total,omitempty"`
	SpendCurrency *string `json:"spend_currency,omitempty"`
	SpendComplete *bool   `json:"spend_complete,omitempty"`
}

// view defines a view whose filters are the JSON fields of I.
func view[I any](name, about, category string, read func(ctx context.Context, userID int64, in I) (Result, error)) View {
	return newView(name, about, category, false, false, false, read)
}

// sharedView is a view whose shared input selects the household book.
func sharedView[I any](name, about, category string, read func(ctx context.Context, userID int64, in I) (Result, error)) View {
	return newView(name, about, category, true, true, false, read)
}

// personalSharedView is a view that accepts shared but has no household grant.
func personalSharedView[I any](name, about, category string, read func(ctx context.Context, userID int64, in I) (Result, error)) View {
	return newView(name, about, category, true, false, false, read)
}

// eitherView is readable with the category granted for either book (the
// household view).
func eitherView[I any](name, about, category string, read func(ctx context.Context, userID int64, in I) (Result, error)) View {
	return newView(name, about, category, false, true, true, read)
}

func newView[I any](name, about, category string, shared, household, either bool, read func(ctx context.Context, userID int64, in I) (Result, error)) View {
	input := mcpserver.NewInput[I]()
	return View{Name: name, About: about, category: category, shared: shared, household: household, either: either, Input: describe(input),
		read: func(ctx context.Context, userID int64, raw json.RawMessage) (Result, error) {
			in, err := input.Decode(raw)
			if err != nil {
				return Result{}, err
			}
			return read(ctx, userID, in)
		}}
}

// describe turns the schema into one short line per filter.
func describe[I any](input mcpserver.Input[I]) map[string]string {
	schema := input.Schema()
	out := make(map[string]string, len(schema.Properties))
	for name, p := range schema.Properties {
		text := p.Type
		if p.Type == "" {
			for _, t := range p.Types {
				if t != "null" {
					text = t
				}
			}
		}
		if p.Format == "date" {
			text = "date as YYYY-MM-DD"
		}
		if slices.Contains(schema.Required, name) {
			text += ", required"
		}
		if p.Description != "" {
			text += ". " + p.Description
		}
		out[name] = text
	}
	return out
}

type none struct{}

type accountID struct {
	AccountID mcpserver.ID `json:"account_id"`
}

type days struct {
	From mcpserver.Day `json:"from,omitzero" jsonschema:"First day."`
	To   mcpserver.Day `json:"to,omitzero" jsonschema:"Last day, included."`
}

// bounds returns the days as optional filters.
func (d days) bounds() (from, to *time.Time, err error) {
	if !d.From.IsZero() {
		from = &d.From.Time
	}
	if !d.To.IsZero() {
		to = &d.To.Time
	}
	if from != nil && to != nil && to.Before(*from) {
		return nil, nil, service.NewInputError("to is before from")
	}
	return from, to, nil
}

// period returns the days as a half-open range, this month when none are given.
// A past last day on its own starts at the first of its month.
func (d days) period() (from, until time.Time, err error) {
	start, end, err := d.bounds()
	last := time.Now().UTC()
	if end != nil && end.Before(last) {
		last = *end
	}
	from = time.Date(last.Year(), last.Month(), 1, 0, 0, 0, 0, time.UTC)
	until = from.AddDate(0, 1, 0)
	if end != nil {
		until = end.AddDate(0, 0, 1)
	}
	if start != nil {
		from = *start
	}
	return from, until, err
}

// day returns the given day, or today.
func day(d mcpserver.Day) time.Time {
	if d.IsZero() {
		return time.Now().UTC()
	}
	return d.Time
}

func one[T any](data T, err error) (Result, error) { return Result{Data: data}, err }

// page cuts one page out of a full list.
func page[T any](rows []T, p mcpserver.Page, err error) (Result, error) {
	total := int64(len(rows))
	start := min(p.Skip(), len(rows))
	end := min(start+p.Size(), len(rows))
	return Result{Data: append([]T{}, rows[start:end]...), Total: &total}, err
}

// stored reads one page of a query.
func stored[T any](query *gorm.DB, order string, p mcpserver.Page) (Result, error) {
	var total int64
	if err := query.Session(&gorm.Session{}).Select("count(*)").Count(&total).Error; err != nil {
		return Result{}, err
	}
	rows := []T{}
	err := query.Order(order).Limit(p.Size()).Offset(p.Skip()).Find(&rows).Error
	return Result{Data: rows, Total: &total}, err
}

func optional(id mcpserver.ID) *int64 {
	if id == 0 {
		return nil
	}
	return new(int64(id))
}
