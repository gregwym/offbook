package household_test

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
)

// Payments whose bank text differs only in a code are one line, under the name
// the list shows, wherever a report names a payee. No background pass ran and
// there is no model. A household adds up the same names and lists nothing of an
// account shared for reports only.
func TestReportsNamePayeesLikeTheList(t *testing.T) {
	a := newApp(t)
	db, ctx := a.db, t.Context()
	owner, partner := seedUser(t, db, "names-owner"), seedUser(t, db, "names-partner")
	a.family(t, owner, partner)
	card, quiet := seedAccount(t, db, owner, "Card"), seedAccount(t, db, partner, "Quiet card")
	a.share(t, card, model.VisibilityFullRead)
	a.share(t, quiet, model.VisibilityReportsOnly)
	dining := seedCategory(t, db, "Dining")

	from, to := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	spend := func(acct *model.Account, source, text, amount string) *model.Transaction {
		t.Helper()
		tx := &model.Transaction{
			UserID: acct.UserID, AccountID: acct.ID, CategoryID: &dining.ID, Description: &text, DescriptionClean: &text,
			Kind: model.KindFlow, Source: source, Amount: decimal.RequireFromString(amount), TransactionDate: from.AddDate(0, 0, 9),
		}
		create(t, db, tx)
		t.Cleanup(func() { db.Unscoped().Delete(&model.Transaction{}, tx.ID) })
		return tx
	}
	first := spend(card, "plaid", "Zelle payment to Jane Example Conf# a1b2c3d4e", "-10")
	spend(card, "plaid", "Zelle payment to Jane Example Conf# k9qwertyz", "-20")
	spend(card, "pdf", "Zelle payment to Jane Example 21234567890", "-30")
	spend(card, "manual", "Typed Conf# a1b2c3d4e", "-5")
	spend(quiet, "plaid", "Zelle payment to Jane Example Conf# z8y7x6w5v", "-40")
	const jane, typed = "Zelle payment to Jane Example", "Typed Conf# a1b2c3d4e"

	lists := service.NewTransactionService(repository.NewTransactionRepository(db), repository.NewAccountRepository(db), repository.NewCategoryRepository(db))
	check := func(when string, book repository.Book, name, amount string, listed int64, hidden string, lines int) {
		t.Helper()
		top, err := a.reports.TopMerchants(ctx, book, from, to, 10)
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(top, func(m service.MerchantSpendItem) bool { return m.Merchant == name })
		if len(top) != lines || i < 0 || top[i].Amount != amount {
			t.Errorf("%s: top merchants = %+v, want %d with %s %s", when, top, lines, name, amount)
		}
		options, err := a.reports.ReportsOptions(ctx, book)
		if err != nil {
			t.Fatal(err)
		}
		if len(options.Merchants) != lines || !slices.Contains(options.Merchants, name) {
			t.Errorf("%s: merchant filter offers %q", when, options.Merchants)
		}
		for _, filter := range []service.ReportFilter{{}, {Merchants: []string{name}}} {
			sum, err := a.reports.ReportsSummary(ctx, book, service.ReportQuery{From: from, To: to, Every: service.EveryMonth, GroupBy: service.ReportByMerchant, Filter: filter})
			if err != nil {
				t.Fatal(err)
			}
			g := slices.IndexFunc(sum.Groups, func(g service.ReportGroup) bool { return g.Name == name })
			if g < 0 || sum.Groups[g].Spending != amount || len(filter.Merchants) > 0 && (len(sum.Groups) != 1 || sum.Spending != amount) {
				t.Fatalf("%s: groups with %+v = %+v, want %s %s", when, filter, sum.Groups, name, amount)
			}
			if len(filter.Merchants) == 0 {
				want := "65"
				if book.Shared {
					want = "105"
				}
				wantDecimal(t, when+" total", sum.Spending, want)
			}
			detail, err := a.reports.ReportsTransactions(ctx, book, service.ReportDetailQuery{
				From: from, To: to, Direction: service.ReportSpending, GroupBy: service.ReportByMerchant, GroupKey: sum.Groups[g].Key, Filter: filter, Limit: 10})
			if err != nil {
				t.Fatal(err)
			}
			if detail.Total != listed || detail.AmountTotal != amount || fmt.Sprint(value(detail.ReportsOnlyAmount)) != hidden {
				t.Errorf("%s: detail = %+v, want %d rows of %s with %q not listed", when, detail, listed, amount, hidden)
			}
			for _, row := range detail.Data {
				if row.Merchant != name || row.AccountID != card.ID {
					t.Errorf("%s: detail row = %+v, want %s", when, row, name)
				}
			}
		}
	}

	check("household", householdBook(t, a, owner), jane, "100", 3, "40", 2)
	own := repository.PersonalBook(owner)
	check("personal", own, jane, "60", 3, "", 2)
	check("typed by hand", own, typed, "5", 1, "", 2)
	rows, total, err := lists.List(ctx, owner, repository.TransactionFilter{Spending: true, Merchant: jane, Limit: 10})
	if err != nil || total != 3 {
		t.Fatalf("list of %s: %d, %v", jane, total, err)
	}
	for _, row := range rows {
		if value(row.CSVDisplayName) != jane {
			t.Errorf("list calls %d %q", row.ID, value(row.CSVDisplayName))
		}
	}

	// The owner's own name moves one payment to another line of the same total.
	if _, err := lists.Update(ctx, owner, first.ID, service.UpdateTransactionInput{MerchantName: new("Piano lessons")}); err != nil {
		t.Fatal(err)
	}
	check("renamed", own, "Piano lessons", "10", 1, "", 3)
	check("the others", own, jane, "50", 2, "", 3)
}

func value(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
