package mcptools

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/gregwym/offbook/backend/internal/mcpscope"
	"github.com/gregwym/offbook/backend/internal/mcpserver"
	"github.com/gregwym/offbook/backend/internal/service"
)

type accessKey struct{}

// AccessFrom returns the presented key's access. Calls without a principal
// (tests) have full access.
func AccessFrom(ctx context.Context) mcpscope.Access {
	if a, ok := ctx.Value(accessKey{}).(mcpscope.Access); ok {
		return a
	}
	return mcpscope.New(mcpserver.Scopes(ctx))
}

func withAccess(ctx context.Context, a mcpscope.Access) context.Context {
	return context.WithValue(ctx, accessKey{}, a)
}

// allows reports whether the key may read one category of the personal book;
// mcpscope.Always and full-access keys pass.
func allows(ctx context.Context, category string) bool {
	return AccessFrom(ctx).Can(mcpscope.Personal, category)
}

func bookName(book string) string {
	if book == mcpscope.Household {
		return "Household"
	}
	return "Mine (personal)"
}

func missingScope(book, category string) string {
	return "This key does not include " + bookName(book) + " " + mcpscope.Label(category) +
		". Turn it on in Settings → AI assistant access."
}

// sharedFlag reads only the shared field before the view decodes its input.
func sharedFlag(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var in struct {
		Shared bool `json:"shared"`
	}
	_ = json.Unmarshal(raw, &in)
	return in.Shared
}

// check decides whether a key may read a view, and with which book.
func (v View) check(a mcpscope.Access, raw json.RawMessage) error {
	if v.category == mcpscope.Always || a.Full() {
		return nil
	}
	if v.category == "" {
		return service.NewInputError("%s", "This view is not available to limited keys.")
	}
	if v.either {
		if a.Can(mcpscope.Personal, v.category) || a.Can(mcpscope.Household, v.category) {
			return nil
		}
		return service.NewInputError("%s", missingScope(mcpscope.Personal, v.category))
	}
	if v.shared && sharedFlag(raw) {
		if a.Can(mcpscope.Household, v.category) {
			return nil
		}
		if !mcpscope.HouseholdCanGrant(v.category) {
			return service.NewInputError("%s", "The Household book is not available for "+mcpscope.Label(v.category)+
				" keys. Turn on Mine (personal) "+mcpscope.Label(v.category)+" in Settings → AI assistant access.")
		}
		return service.NewInputError("%s", missingScope(mcpscope.Household, v.category))
	}
	if a.Can(mcpscope.Personal, v.category) {
		return nil
	}
	if v.shared && a.Can(mcpscope.Household, v.category) {
		return service.NewInputError("%s", "This key only has Household "+mcpscope.Label(v.category)+
			". Add shared: true to read the household book; to read Mine (personal) "+mcpscope.Label(v.category)+
			", turn it on in Settings → AI assistant access.")
	}
	return service.NewInputError("%s", missingScope(mcpscope.Personal, v.category))
}

// readableBooks describes which books a shared view can read for this key.
func (v View) readableBooks(a mcpscope.Access) string {
	if !v.shared {
		return ""
	}
	mine := a.Can(mcpscope.Personal, v.category)
	home := a.Can(mcpscope.Household, v.category)
	switch {
	case mine && home:
		return "Mine and Household"
	case mine:
		return "Mine"
	case home:
		return "Household"
	}
	return "none"
}

func visibleViews(views []View, a mcpscope.Access) []View {
	out := make([]View, 0, len(views))
	for _, v := range views {
		if v.category == mcpscope.Always || a.Full() {
			out = append(out, v)
			continue
		}
		// A view is listed when at least one book or grant lets the key read
		// it without switching to a book it lacks.
		ok := v.check(a, nil) == nil
		if !ok && v.shared && a.Can(mcpscope.Household, v.category) {
			ok = true
		}
		if !ok {
			continue
		}
		if v.shared {
			v.About = strings.TrimSpace(v.About + " This key can read: " + v.readableBooks(a) + ".")
		}
		out = append(out, v)
	}
	return out
}
