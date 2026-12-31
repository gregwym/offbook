package db_test

import (
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/gregwym/offbook/backend/internal/db"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

func TestOpenSetsJITOffAndKeepsOtherParameters(t *testing.T) {
	base, err := url.Parse(testutil.BaseDatabaseURL(t))
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		edit func(url.Values)
	}{
		{"existing parameter", func(q url.Values) { q.Set("application_name", "offbook-jit-test") }},
		{"overrides jit setting", func(q url.Values) { q.Set("jit", "on"); q.Set("application_name", "offbook-jit-test") }},
	}
	check := func(t *testing.T, dsn string, hasApp bool) {
		t.Helper()
		g, err := db.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = db.Close(g) }()
		var jit string
		if err := g.Raw("SHOW jit").Scan(&jit).Error; err != nil {
			t.Fatal(err)
		}
		if jit != "off" {
			t.Errorf("SHOW jit = %q, want off", jit)
		}
		if hasApp {
			var app string
			if err := g.Raw("SHOW application_name").Scan(&app).Error; err != nil {
				t.Fatal(err)
			}
			if app != "offbook-jit-test" {
				t.Errorf("SHOW application_name = %q, want offbook-jit-test (other parameters dropped)", app)
			}
		}
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			u := *base
			q := u.Query()
			tc.edit(q)
			u.RawQuery = q.Encode()
			check(t, u.String(), q.Get("application_name") != "")
		})
	}
	t.Run("keyword DSN keeps other parameters", func(t *testing.T) {
		pw, _ := base.User.Password()
		dsn := fmt.Sprintf("host=%s port=%s user=%s password=%s dbname=%s sslmode=%s application_name=offbook-jit-test jit=on",
			base.Hostname(), base.Port(), base.User.Username(), pw, strings.TrimPrefix(base.Path, "/"), base.Query().Get("sslmode"))
		check(t, dsn, true)
	})
}
