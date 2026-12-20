package repository_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

func TestMain(m *testing.M) {
	os.Exit(testutil.RunWithTestDB(m))
}

func openTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	return testutil.OpenTestDB(t)
}

// seedTxFixture builds a small, deterministic transaction set spanning two
// accounts and two categories so that filter dimensions are independent.
//
// Returns (userID, accountA, accountB, categoryX, categoryY, [tx ids]).
// All fixture rows belong to a freshly-seeded user; tests pass that userID
// into repo calls so they see only their own data.
func seedTxFixture(t *testing.T, g *gorm.DB) (int64, int64, int64, int64, int64, []int64) {
	t.Helper()
	ctx := context.Background()

	userID := seedTestUser(t, g)
	usdID := lookupUSDAssetID(t, g)

	accA := &model.Account{UserID: userID, Name: "fixture-A", InstitutionSlug: "fixture", AccountType: "checking", Currency: "USD", PrimaryQuoteAssetID: usdID}
	accB := &model.Account{UserID: userID, Name: "fixture-B", InstitutionSlug: "fixture", AccountType: "credit_card", Currency: "USD", PrimaryQuoteAssetID: usdID}
	if err := g.WithContext(ctx).Create(accA).Error; err != nil {
		t.Fatalf("seed account A: %v", err)
	}
	if err := g.WithContext(ctx).Create(accB).Error; err != nil {
		t.Fatalf("seed account B: %v", err)
	}
	t.Cleanup(func() {
		g.Unscoped().Delete(&model.Account{}, accA.ID)
		g.Unscoped().Delete(&model.Account{}, accB.ID)
	})

	catX := &model.Category{Name: "FixtureX", Slug: "fixture-x-" + time.Now().Format("150405.000000"), IsSystem: false}
	catY := &model.Category{Name: "FixtureY", Slug: "fixture-y-" + time.Now().Format("150405.000000"), IsSystem: false}
	if err := g.WithContext(ctx).Create(catX).Error; err != nil {
		t.Fatalf("seed cat X: %v", err)
	}
	if err := g.WithContext(ctx).Create(catY).Error; err != nil {
		t.Fatalf("seed cat Y: %v", err)
	}
	t.Cleanup(func() {
		g.Unscoped().Delete(&model.Category{}, catX.ID)
		g.Unscoped().Delete(&model.Category{}, catY.ID)
	})

	d := func(s string) time.Time {
		v, _ := time.Parse("2006-01-02", s)
		return v
	}
	desc := func(s string) *string { return &s }

	rows := []model.Transaction{
		{UserID: userID, AccountID: accA.ID, AssetID: usdID, CategoryID: &catX.ID, Amount: decimal.NewFromInt(-100),
			Description: desc("Whole Foods market"), MerchantName: desc("Whole Foods"),
			TransactionDate: d("2026-05-10"), Source: "manual"},
		{UserID: userID, AccountID: accA.ID, AssetID: usdID, CategoryID: &catY.ID, Amount: decimal.NewFromInt(-40),
			Description: desc("Shell gas"), MerchantName: desc("Shell"),
			TransactionDate: d("2026-05-12"), Source: "manual"},
		{UserID: userID, AccountID: accB.ID, AssetID: usdID, Amount: decimal.NewFromInt(-5),
			Description: desc("Coffee shop"), MerchantName: desc("Blue Bottle"),
			TransactionDate: d("2026-05-15"), Source: "manual"},
		{UserID: userID, AccountID: accB.ID, AssetID: usdID, CategoryID: &catX.ID, Amount: decimal.NewFromInt(25),
			Description: desc("Whole Foods returns"), MerchantName: desc("Whole Foods"),
			TransactionDate: d("2026-05-20"), Source: "manual"},
		{UserID: userID, AccountID: accA.ID, AssetID: usdID, Amount: decimal.NewFromInt(-1),
			Description: desc("Old transaction"), MerchantName: desc("Misc"),
			TransactionDate: d("2026-04-01"), Source: "manual"},
	}
	ids := make([]int64, 0, len(rows))
	for i := range rows {
		if err := g.WithContext(ctx).Create(&rows[i]).Error; err != nil {
			t.Fatalf("seed tx %d: %v", i, err)
		}
		ids = append(ids, rows[i].ID)
	}
	t.Cleanup(func() {
		for _, id := range ids {
			g.Unscoped().Delete(&model.Transaction{}, id)
		}
	})

	return userID, accA.ID, accB.ID, catX.ID, catY.ID, ids
}

func TestTransactionRepository_List_Filters(t *testing.T) {
	g := openTestDB(t)
	repo := repository.NewTransactionRepository(g)
	userID, accA, accB, catX, _, ids := seedTxFixture(t, g)
	txID := ids[3]

	// Helper: assert that the returned rows are EXACTLY the expected fixture indices.
	// idsByIndex maps fixture row index (0..4) → tx id. Tests reference indices so
	// the assertions stay readable when fixtures are reordered.
	want := func(indices ...int) map[int64]struct{} {
		m := make(map[int64]struct{}, len(indices))
		for _, i := range indices {
			m[ids[i]] = struct{}{}
		}
		return m
	}

	cases := []struct {
		name      string
		filter    repository.TransactionFilter
		wantIDs   map[int64]struct{}
		wantTotal int64
		wantOrder []int // expected (newest-first) order by fixture index, optional
	}{
		{
			name:      "by account_id A",
			filter:    repository.TransactionFilter{AccountID: int64Ptr(accA)},
			wantIDs:   want(0, 1, 4),
			wantTotal: 3,
			wantOrder: []int{1, 0, 4}, // 2026-05-12, 2026-05-10, 2026-04-01
		},
		{
			name:      "by account_id B",
			filter:    repository.TransactionFilter{AccountID: int64Ptr(accB)},
			wantIDs:   want(2, 3),
			wantTotal: 2,
		},
		{
			name:      "by exact transaction_id",
			filter:    repository.TransactionFilter{TransactionID: &txID},
			wantIDs:   want(3),
			wantTotal: 1,
		},
		{
			name:      "by category_id X",
			filter:    repository.TransactionFilter{CategoryID: int64Ptr(catX)},
			wantIDs:   want(0, 3),
			wantTotal: 2,
		},
		{
			name:      "uncategorized only",
			filter:    repository.TransactionFilter{UncategorizedOnly: true, AccountID: nil},
			wantIDs:   nil, // checked below — we don't assert global count because other fixtures may exist
			wantTotal: -1,
		},
		{
			// Scoped to accB so other tests' rows in this date window don't pollute counts.
			// accB has rows on 5/15 (idx 2) and 5/20 (idx 3); only 5/15 falls in [5/11, 5/16].
			name:      "date range from 2026-05-11 to 2026-05-16 (scoped to accB)",
			filter:    repository.TransactionFilter{AccountID: int64Ptr(accB), From: timePtr("2026-05-11"), To: timePtr("2026-05-16")},
			wantIDs:   want(2),
			wantTotal: 1,
		},
		{
			// "Whole Foods returns" is a fixture-unique phrase, isolating us from
			// other smoke-test rows that may also use "Whole Foods".
			name:      "search exact 'Whole Foods returns' (fixture-unique)",
			filter:    repository.TransactionFilter{Search: "Whole Foods returns"},
			wantIDs:   want(3),
			wantTotal: 1,
		},
		{
			name:      "search via merchant_name 'blue bottle'",
			filter:    repository.TransactionFilter{Search: "Blue Bottle"},
			wantIDs:   want(2),
			wantTotal: 1,
		},
		{
			name:      "combined: account A + cat X",
			filter:    repository.TransactionFilter{AccountID: int64Ptr(accA), CategoryID: int64Ptr(catX)},
			wantIDs:   want(0),
			wantTotal: 1,
		},
		{
			name:      "limit clamped (-1 → default 50)",
			filter:    repository.TransactionFilter{AccountID: int64Ptr(accA), Limit: -1},
			wantIDs:   want(0, 1, 4),
			wantTotal: 3,
		},
		{
			name:      "limit clamped (300 → max 200)",
			filter:    repository.TransactionFilter{AccountID: int64Ptr(accA), Limit: 300},
			wantIDs:   want(0, 1, 4),
			wantTotal: 3,
		},
		{
			name:      "pagination: limit 1 offset 1 on accountA returns the middle row by date DESC",
			filter:    repository.TransactionFilter{AccountID: int64Ptr(accA), Limit: 1, Offset: 1},
			wantIDs:   want(0), // 2nd-newest of A is fixture index 0 (2026-05-10)
			wantTotal: 3,       // total ignores limit/offset
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, total, err := repo.List(context.Background(), userID, tc.filter)
			if err != nil {
				t.Fatalf("List: %v", err)
			}

			// Special-case: "uncategorized only" can pick up rows from other tests
			// in the same DB. Just assert OUR uncategorized rows are present.
			if tc.filter.UncategorizedOnly {
				gotIDs := txIDSet(got)
				for _, idx := range []int{2, 4} {
					if _, ok := gotIDs[ids[idx]]; !ok {
						t.Errorf("expected uncategorized fixture row index %d (id %d) in results", idx, ids[idx])
					}
				}
				return
			}

			if tc.wantTotal >= 0 && total != tc.wantTotal {
				t.Errorf("total = %d, want %d", total, tc.wantTotal)
			}
			if tc.wantIDs != nil {
				gotIDs := txIDSet(got)
				if len(gotIDs) != len(tc.wantIDs) {
					t.Errorf("len(results) = %d, want %d (got ids %v, want %v)",
						len(gotIDs), len(tc.wantIDs), gotIDs, tc.wantIDs)
				}
				for id := range tc.wantIDs {
					if _, ok := gotIDs[id]; !ok {
						t.Errorf("missing expected id %d", id)
					}
				}
			}
			if tc.wantOrder != nil {
				if len(got) != len(tc.wantOrder) {
					t.Fatalf("ordering check: len(got)=%d, want %d", len(got), len(tc.wantOrder))
				}
				for i, idx := range tc.wantOrder {
					if got[i].ID != ids[idx] {
						t.Errorf("position %d: id %d, want %d (fixture index %d)",
							i, got[i].ID, ids[idx], idx)
					}
				}
			}
		})
	}
}

func TestTransactionRepository_List_ExcludesSoftDeleted(t *testing.T) {
	g := openTestDB(t)
	repo := repository.NewTransactionRepository(g)
	userID, accA, _, _, _, ids := seedTxFixture(t, g)

	// Soft-delete fixture row index 1 (account A, 2026-05-12).
	if err := repo.SoftDelete(context.Background(), userID, ids[1]); err != nil {
		t.Fatalf("soft delete: %v", err)
	}
	got, total, err := repo.List(context.Background(), userID, repository.TransactionFilter{AccountID: int64Ptr(accA)})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if total != 2 {
		t.Errorf("total = %d, want 2 (one soft-deleted should be excluded)", total)
	}
	gotIDs := txIDSet(got)
	if _, ok := gotIDs[ids[1]]; ok {
		t.Errorf("soft-deleted id %d appeared in list", ids[1])
	}
}

// TestTransactionRepository_List_TenantIsolation asserts that a different
// user's data is never returned — the multi-tenant rule per .claude/rules/testing.md.
func TestTransactionRepository_List_TenantIsolation(t *testing.T) {
	g := openTestDB(t)
	repo := repository.NewTransactionRepository(g)
	_, accA, _, _, _, ids := seedTxFixture(t, g)

	otherUserID := seedTestUser(t, g)

	// Same filter, different tenant — must see nothing.
	got, total, err := repo.List(context.Background(), otherUserID, repository.TransactionFilter{AccountID: int64Ptr(accA)})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if total != 0 || len(got) != 0 {
		t.Errorf("other user got %d rows (total=%d); want 0", len(got), total)
	}
	// And GetByID must 404 (ErrNotFound).
	if _, err := repo.GetByID(context.Background(), otherUserID, ids[0]); err != repository.ErrNotFound {
		t.Errorf("GetByID across tenants: err = %v, want ErrNotFound", err)
	}
}

func int64Ptr(v int64) *int64 { return &v }

func timePtr(s string) *time.Time {
	t, _ := time.Parse("2006-01-02", s)
	return &t
}

func txIDSet(ts []model.Transaction) map[int64]struct{} {
	out := make(map[int64]struct{}, len(ts))
	for _, t := range ts {
		out[t.ID] = struct{}{}
	}
	return out
}

// TestTransactionRepository_List_SpendingLens: spending=true returns exactly
// the rows the spending figures count, category matches split lines, and
// SpendTotal equals the Insights / budget number for the same filter (#571).
func TestTransactionRepository_List_SpendingLens(t *testing.T) {
	g := openTestDB(t)
	ctx := context.Background()
	repo := repository.NewTransactionRepository(g)
	userID, accA, _, catX, catY, ids := seedTxFixture(t, g)
	usdID := lookupUSDAssetID(t, g)

	d := func(s string) time.Time {
		v, _ := time.Parse("2006-01-02", s)
		return v
	}
	desc := func(s string) *string { return &s }
	hiddenAt := time.Now()
	// Reports leave out the Transfer category and its subcategories, and
	// nothing else (#814).
	var transferCat model.Category
	if err := g.Where("user_id IS NULL AND is_system AND slug = ?", "transfer").Take(&transferCat).Error; err != nil {
		t.Fatalf("load Transfer: %v", err)
	}
	transferChild := &model.Category{UserID: &userID, Name: "To brokerage", Slug: "fixture-tb-" + time.Now().Format("150405.000000"), ParentID: &transferCat.ID}
	if err := g.Create(transferChild).Error; err != nil {
		t.Fatalf("seed Transfer subcategory: %v", err)
	}
	t.Cleanup(func() { g.Unscoped().Delete(&model.Category{}, transferChild.ID) })
	extra := []model.Transaction{
		// Split $60: $45 X + $15 Y — must appear under both categories.
		{UserID: userID, AccountID: accA, AssetID: usdID, CategoryID: &catY, Amount: decimal.NewFromInt(-60),
			Description: desc("Target run"), MerchantName: desc("Target"), TransactionDate: d("2026-05-11"), Source: "manual"},
		// Split $80: $30 X + $50 Transfer — only the X line counts.
		{UserID: userID, AccountID: accA, AssetID: usdID, CategoryID: &catX, Amount: decimal.NewFromInt(-80),
			Description: desc("Card payoff and supplies"), TransactionDate: d("2026-05-13"), Source: "manual"},
		// Transfer, a Transfer subcategory, hidden and an uncategorized inflow
		// never count as spend.
		{UserID: userID, AccountID: accA, AssetID: usdID, CategoryID: &transferCat.ID, Amount: decimal.NewFromInt(-500),
			Description: desc("To savings"), TransactionDate: d("2026-05-13"), Source: "manual", IsTransfer: true},
		{UserID: userID, AccountID: accA, AssetID: usdID, CategoryID: &transferChild.ID, Amount: decimal.NewFromInt(-300),
			Description: desc("To brokerage"), TransactionDate: d("2026-05-13"), Source: "manual"},
		{UserID: userID, AccountID: accA, AssetID: usdID, CategoryID: &catX, Amount: decimal.NewFromInt(-70),
			Description: desc("Hidden reimbursable"), MerchantName: desc("Whole Foods"), TransactionDate: d("2026-05-14"), Source: "manual", HiddenAt: &hiddenAt},
		{UserID: userID, AccountID: accA, AssetID: usdID, Amount: decimal.NewFromInt(900),
			Description: desc("Paycheck"), TransactionDate: d("2026-05-16"), Source: "manual"},
	}
	for i := range extra {
		if err := g.WithContext(ctx).Create(&extra[i]).Error; err != nil {
			t.Fatalf("seed extra %d: %v", i, err)
		}
		id := extra[i].ID
		t.Cleanup(func() { g.Unscoped().Delete(&model.Transaction{}, id) })
	}
	split := extra[0].ID
	if err := repo.ReplaceSplits(ctx, userID, split, []model.TransactionSplit{
		{CategoryID: &catX, Amount: decimal.NewFromInt(-45)},
		{CategoryID: &catY, Amount: decimal.NewFromInt(-15)},
	}); err != nil {
		t.Fatalf("ReplaceSplits: %v", err)
	}
	partTransfer := extra[1].ID
	if err := repo.ReplaceSplits(ctx, userID, partTransfer, []model.TransactionSplit{
		{CategoryID: &catX, Amount: decimal.NewFromInt(-30)},
		{CategoryID: &transferCat.ID, Amount: decimal.NewFromInt(-50)},
	}); err != nil {
		t.Fatalf("ReplaceSplits: %v", err)
	}

	from, to := d("2026-05-01"), d("2026-05-31")
	ptr := func(v int64) *int64 { return &v }
	ptr2 := func(v time.Time) *time.Time { return &v }
	tests := []struct {
		name  string
		f     repository.TransactionFilter
		want  []int64
		total string
	}{
		// X: -100 Whole Foods, +25 Whole Foods refund, $45 and $30 split lines.
		{"category X nets refunds and includes split lines",
			repository.TransactionFilter{Spending: true, CategoryID: ptr(catX), From: &from, To: &to},
			[]int64{ids[0], ids[3], split, partTransfer}, "150"},
		{"category Y includes the split's Y line",
			repository.TransactionFilter{Spending: true, CategoryID: ptr(catY), From: &from, To: &to},
			[]int64{ids[1], split}, "55"},
		{"category X with subcategory Y lists the split once (#596)",
			repository.TransactionFilter{Spending: true, CategoryID: ptr(catX), SubcategoryIDs: []int64{catY}, From: &from, To: &to},
			[]int64{ids[0], ids[1], ids[3], split, partTransfer}, "205"},
		{"uncategorized excludes the paycheck inflow",
			repository.TransactionFilter{Spending: true, UncategorizedOnly: true, From: &from, To: &to},
			[]int64{ids[2]}, "5"},
		{"merchant label, hidden row excluded",
			repository.TransactionFilter{Spending: true, Merchant: "Whole Foods", From: &from, To: &to},
			[]int64{ids[0], ids[3]}, "75"},
		{"whole period",
			repository.TransactionFilter{Spending: true, From: &from, To: &to},
			[]int64{ids[0], ids[1], ids[2], ids[3], split, partTransfer}, "210"},
		// The account-and-day link from account history (#795).
		{"one account on one day",
			repository.TransactionFilter{Spending: true, AccountID: ptr(accA), From: ptr2(d("2026-05-11")), To: ptr2(d("2026-05-11"))},
			[]int64{split}, "60"},
		{"one account, no dates",
			repository.TransactionFilter{Spending: true, AccountID: ptr(accA)},
			[]int64{ids[0], ids[1], ids[4], split, partTransfer}, "231"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, total, err := repo.List(ctx, userID, tc.f)
			if err != nil {
				t.Fatalf("List: %v", err)
			}
			if total != int64(len(tc.want)) {
				t.Errorf("total = %d, want %d", total, len(tc.want))
			}
			seen := map[int64]bool{}
			for _, r := range got {
				seen[r.ID] = true
			}
			for _, id := range tc.want {
				if !seen[id] {
					t.Errorf("missing row %d", id)
				}
			}
			spent, err := repo.SpendTotal(ctx, userID, tc.f)
			if err != nil {
				t.Fatalf("SpendTotal: %v", err)
			}
			if !spent.Equal(decimal.RequireFromString(tc.total)) {
				t.Errorf("SpendTotal = %s, want %s", spent, tc.total)
			}
		})
	}

	t.Run("another user sees nothing", func(t *testing.T) {
		other := seedTestUser(t, g)
		f := repository.TransactionFilter{Spending: true, CategoryID: ptr(catX)}
		got, total, err := repo.List(ctx, other, f)
		if err != nil || total != 0 || len(got) != 0 {
			t.Fatalf("other user: got %d rows (total %d, err %v)", len(got), total, err)
		}
		spent, err := repo.SpendTotal(ctx, other, f)
		if err != nil || !spent.IsZero() {
			t.Fatalf("other user SpendTotal = %s (err %v)", spent, err)
		}
	})
}

// The organizer and the AI pass use the reports' transfer rule (#814): only
// the Transfer category (with subcategories) and hidden take a flow out.
func TestTransactionRepository_CategorizationScope_TransferRule(t *testing.T) {
	g := openTestDB(t)
	ctx := context.Background()
	repo := repository.NewTransactionRepository(g)
	userID, accA, accB, _, _, _ := seedTxFixture(t, g)
	usdID := lookupUSDAssetID(t, g)

	var transferCat model.Category
	if err := g.Where("user_id IS NULL AND is_system AND slug = ?", "transfer").Take(&transferCat).Error; err != nil {
		t.Fatalf("load Transfer: %v", err)
	}
	child := &model.Category{UserID: &userID, Name: "To brokerage", Slug: "fixture-scope-" + time.Now().Format("150405.000000"), ParentID: &transferCat.ID}
	if err := g.Create(child).Error; err != nil {
		t.Fatalf("seed Transfer subcategory: %v", err)
	}
	t.Cleanup(func() { g.Unscoped().Delete(&model.Category{}, child.ID) })

	day, _ := time.Parse("2006-01-02", "2026-06-01")
	hiddenAt := time.Now()
	seed := func(acc int64, amount int64, mutate func(*model.Transaction)) int64 {
		tx := model.Transaction{UserID: userID, AccountID: acc, AssetID: usdID, Amount: decimal.NewFromInt(amount), TransactionDate: day, Source: "manual"}
		mutate(&tx)
		if err := g.WithContext(ctx).Create(&tx).Error; err != nil {
			t.Fatalf("seed: %v", err)
		}
		t.Cleanup(func() { g.Unscoped().Delete(&model.Transaction{}, tx.ID) })
		return tx.ID
	}
	flagOnly := seed(accA, -10, func(tx *model.Transaction) { tx.IsTransfer = true })
	legA := seed(accA, -20, func(*model.Transaction) {})
	legB := seed(accB, 20, func(*model.Transaction) {})
	if err := g.Model(&model.Transaction{}).Where("id = ?", legA).Update("transfer_pair_id", legB).Error; err != nil {
		t.Fatalf("link: %v", err)
	}
	if err := g.Model(&model.Transaction{}).Where("id = ?", legB).Update("transfer_pair_id", legA).Error; err != nil {
		t.Fatalf("link: %v", err)
	}
	inChild := seed(accA, -47, func(tx *model.Transaction) { tx.CategoryID = &child.ID })
	inTransfer := seed(accA, -30, func(tx *model.Transaction) { tx.CategoryID = &transferCat.ID })
	reviewedTransfer := seed(accA, -35, func(tx *model.Transaction) { tx.CategoryID = &transferCat.ID; tx.ReviewedAt = &hiddenAt })
	hidden := seed(accA, -40, func(tx *model.Transaction) { tx.HiddenAt = &hiddenAt })

	// The organizer also settles unreviewed Transfer rows (#939). Analysis
	// never sees the Transfer category.
	for scope, unreviewedTransfer := range map[string]bool{repository.CategorizationScopeOrganize: true, repository.CategorizationScopeAIEligible: false} {
		rows, err := repo.ListForCategorizationScope(ctx, userID, scope, 0, 0)
		if err != nil {
			t.Fatalf("%s: %v", scope, err)
		}
		got := map[int64]bool{}
		for _, r := range rows {
			got[r.ID] = true
		}
		for _, id := range []int64{flagOnly, legA, legB} {
			if !got[id] {
				t.Errorf("%s: row %d outside the Transfer category should be included", scope, id)
			}
		}
		for _, id := range []int64{inChild, inTransfer} {
			if got[id] != unreviewedTransfer {
				t.Errorf("%s: unreviewed Transfer row %d included=%v", scope, id, got[id])
			}
		}
		for _, id := range []int64{reviewedTransfer, hidden} {
			if got[id] {
				t.Errorf("%s: row %d (reviewed Transfer or hidden) should be left out", scope, id)
			}
		}
	}
}
