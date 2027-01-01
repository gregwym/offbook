package repository_test

import (
	"fmt"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

// Repeating charges, loan principal and what an investment did call an entry by
// its short name too, without a background pass.
func TestOtherReportsUseShortNames(t *testing.T) {
	f := newCategoryFixture(t)
	ctx := t.Context()
	bank := func(day, text string, loan bool) {
		t.Helper()
		tx := f.txn(t, day, "-10", "", text, &f.spend, "manual", loan)
		if err := f.g.Model(tx).UpdateColumn("source", "plaid").Error; err != nil {
			t.Fatal(err)
		}
	}
	bank("2026-05-10", "NORTHWIND GYM PPD ID: 1234567890", false)
	bank("2026-05-11", "NORTHWIND GYM PPD ID: 1234567890", true)
	const want = "Northwind Gym"
	from, to := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	dash, book := repository.NewDashboardRepository(f.g), repository.PersonalBook(f.uid)
	// Each report finds the names missing.
	forget := func() {
		t.Helper()
		if err := f.g.Exec("DELETE FROM csv_display_names WHERE user_id = ?", f.uid).Error; err != nil {
			t.Fatal(err)
		}
	}

	recurring, err := dash.RecurringCandidates(ctx, book)
	if err != nil || len(recurring) == 0 {
		t.Fatalf("recurring = %+v, %v", recurring, err)
	}
	for _, r := range recurring {
		if r.Merchant != want {
			t.Errorf("recurring merchant = %q", r.Merchant)
		}
	}
	forget()
	paid, _, _, err := dash.PrincipalPaidTransactions(ctx, book, from, to, repository.LoanFilter{}, 10, 0)
	if err != nil || len(paid) != 1 || paid[0].Merchant != want {
		t.Errorf("principal = %+v, %v", paid, err)
	}
	forget()
	entries, err := dash.PortfolioEntries(ctx, book.Balances, to)
	if err != nil || len(entries) != 2 {
		t.Fatalf("entries = %+v, %v", entries, err)
	}
	for _, e := range entries {
		if e.Label != want {
			t.Errorf("entry label = %q", e.Label)
		}
	}
}

// Naming many entries takes as many statements as naming a few, also when the
// names are there already and change.
func TestNamingTakesAFixedNumberOfStatements(t *testing.T) {
	f := newCategoryFixture(t)
	rec := &queryLog{}
	g := f.g.Session(&gorm.Session{Logger: rec})
	seed := func(from, to int) {
		t.Helper()
		for i := from; i < to; i++ {
			tx := f.txn(t, "2026-05-10", "-10", "", fmt.Sprintf("NORTHWIND SHOP%s PPD ID: %010d", string(rune('A'+i%26)), i), &f.spend, "manual", false)
			if err := f.g.Model(tx).UpdateColumn("source", "pdf").Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	count := func() (added, changed int) {
		t.Helper()
		for i, n := range []*int{&added, &changed} {
			if i == 1 {
				// A key of an earlier release: every name is made again.
				if err := f.g.Exec("UPDATE csv_display_names SET input_key = 'old', display_name = 'Old'").Error; err != nil {
					t.Fatal(err)
				}
			}
			rec.reset()
			if _, err := repository.EnsureCSVDisplayNames(t.Context(), g); err != nil {
				t.Fatal(err)
			}
			*n = len(rec.snapshot())
		}
		return added, changed
	}
	seed(0, 2)
	added, changed := count()
	seed(2, 60)
	if a, c := count(); a != added || c != changed {
		t.Errorf("60 entries took %d and %d statements, 2 took %d and %d", a, c, added, changed)
	}
	var old int64
	if err := f.g.Model(&model.CSVDisplayName{}).Where("user_id = ? AND display_name = 'Old'", f.uid).Count(&old).Error; err != nil || old != 0 {
		t.Errorf("%d names were not made again: %v", old, err)
	}
}
