package repository_test

import (
	"context"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

// seedTransferFixtureAccounts creates two accounts (same USD asset, so they
// qualify as same-currency for matching) for a freshly seeded user.
func seedTransferFixtureAccounts(t *testing.T, g *gorm.DB) (userID, accA, accB int64) {
	t.Helper()
	userID = seedTestUser(t, g)
	usdID := lookupUSDAssetID(t, g)
	a := &model.Account{UserID: userID, Name: "xfer-A", InstitutionSlug: "fixture", AccountType: "checking", Currency: "USD", PrimaryQuoteAssetID: usdID}
	b := &model.Account{UserID: userID, Name: "xfer-B", InstitutionSlug: "fixture", AccountType: "savings", Currency: "USD", PrimaryQuoteAssetID: usdID}
	if err := g.Create(a).Error; err != nil {
		t.Fatalf("seed account A: %v", err)
	}
	if err := g.Create(b).Error; err != nil {
		t.Fatalf("seed account B: %v", err)
	}
	t.Cleanup(func() {
		g.Unscoped().Delete(&model.Account{}, a.ID)
		g.Unscoped().Delete(&model.Account{}, b.ID)
	})
	return userID, a.ID, b.ID
}

func seedFlowTxn(t *testing.T, g *gorm.DB, userID, accountID, assetID int64, amount string, date string) *model.Transaction {
	t.Helper()
	d, err := time.Parse("2006-01-02", date)
	if err != nil {
		t.Fatalf("parse date: %v", err)
	}
	tx := &model.Transaction{
		UserID: userID, AccountID: accountID, AssetID: assetID,
		Kind: model.KindFlow, Amount: decimal.RequireFromString(amount),
		TransactionDate: d, Source: "manual",
	}
	if err := g.Create(tx).Error; err != nil {
		t.Fatalf("seed flow txn: %v", err)
	}
	t.Cleanup(func() { g.Unscoped().Delete(&model.Transaction{}, tx.ID) })
	return tx
}

func TestListTransferCandidates_MatchesOppositeAmountsAcrossAccounts(t *testing.T) {
	g := openTestDB(t)
	ctx := context.Background()
	repo := repository.NewTransactionRepository(g)
	userID, accA, accB := seedTransferFixtureAccounts(t, g)
	usdID := lookupUSDAssetID(t, g)

	out := seedFlowTxn(t, g, userID, accA, usdID, "-500", "2026-06-01")
	in := seedFlowTxn(t, g, userID, accB, usdID, "500", "2026-06-02")

	candidates, err := repo.ListTransferCandidates(ctx, userID, 3)
	if err != nil {
		t.Fatalf("ListTransferCandidates: %v", err)
	}
	if len(candidates) != 1 {
		t.Fatalf("got %d candidates, want 1", len(candidates))
	}
	got := map[int64]bool{candidates[0].A.ID: true, candidates[0].B.ID: true}
	if !got[out.ID] || !got[in.ID] {
		t.Fatalf("candidate pair = (%d, %d), want (%d, %d)", candidates[0].A.ID, candidates[0].B.ID, out.ID, in.ID)
	}
	if !candidates[0].CountsInReports {
		t.Fatalf("uncategorized pair should count in reports")
	}
}

// TestListTransferCandidates_CountsInReportsMatchesSpendLines covers #953:
// since #814 reports exclude lines only via Transfers category/subcategory or
// hidden, so a proposed pair counts only when at least one side has a
// spend_lines line that is included.
func TestListTransferCandidates_CountsInReportsMatchesSpendLines(t *testing.T) {
	g := openTestDB(t)
	ctx := context.Background()
	repo := repository.NewTransactionRepository(g)
	userID, accA, accB := seedTransferFixtureAccounts(t, g)
	usdID := lookupUSDAssetID(t, g)

	var transferCat model.Category
	if err := g.Where("user_id IS NULL AND is_system AND slug = ?", "transfer").Take(&transferCat).Error; err != nil {
		t.Fatalf("system transfer category: %v", err)
	}
	transferChild := &model.Category{
		UserID:   &userID,
		Name:     "To brokerage",
		Slug:     "fixture-transfer-child-" + time.Now().Format("150405.000000"),
		ParentID: &transferCat.ID,
	}
	if err := g.Create(transferChild).Error; err != nil {
		t.Fatalf("seed Transfer child category: %v", err)
	}
	t.Cleanup(func() { g.Unscoped().Delete(&model.Category{}, transferChild.ID) })

	day := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	hiddenAt := time.Date(2026, 6, 2, 0, 0, 0, 0, time.UTC)
	seed := func(accountID int64, amount string, configure func(*model.Transaction)) *model.Transaction {
		t.Helper()
		tx := &model.Transaction{
			UserID: userID, AccountID: accountID, AssetID: usdID, Kind: model.KindFlow,
			Amount: decimal.RequireFromString(amount), TransactionDate: day, Source: "manual",
		}
		if configure != nil {
			configure(tx)
		}
		if err := g.Create(tx).Error; err != nil {
			t.Fatalf("seed flow txn %s: %v", amount, err)
		}
		t.Cleanup(func() {
			g.Unscoped().Where("transaction_id = ?", tx.ID).Delete(&model.TransactionSplit{})
			g.Unscoped().Delete(&model.Transaction{}, tx.ID)
		})
		return tx
	}

	// (a) both sides in Transfers -> every line excluded.
	aOut := seed(accA, "-101", func(tx *model.Transaction) { tx.CategoryID = &transferCat.ID })
	aIn := seed(accB, "101", func(tx *model.Transaction) { tx.CategoryID = &transferCat.ID })

	// (b) one side in a child category of Transfers, the other uncategorized ->
	// the uncategorized side still counts.
	bOut := seed(accA, "-202", func(tx *model.Transaction) { tx.CategoryID = &transferChild.ID })
	bIn := seed(accB, "202", nil)

	// (c) one side split with all split lines under Transfers, the other in
	// Transfers -> every line excluded, including the parent row that
	// spend_lines replaces with its splits.
	cOut := seed(accA, "-303", nil)
	cIn := seed(accB, "303", func(tx *model.Transaction) { tx.CategoryID = &transferCat.ID })
	if err := repo.ReplaceSplits(ctx, userID, cOut.ID, []model.TransactionSplit{
		{CategoryID: &transferCat.ID, Amount: decimal.RequireFromString("-150")},
		{CategoryID: &transferChild.ID, Amount: decimal.RequireFromString("-153")},
	}); err != nil {
		t.Fatalf("ReplaceSplits: %v", err)
	}

	// (d) one side hidden, the other in Transfers -> every line excluded.
	dOut := seed(accA, "-404", func(tx *model.Transaction) { tx.HiddenAt = &hiddenAt })
	dIn := seed(accB, "404", func(tx *model.Transaction) { tx.CategoryID = &transferCat.ID })

	// (e) both sides in a Transfers child category -> every line excluded.
	eOut := seed(accA, "-505", func(tx *model.Transaction) { tx.CategoryID = &transferChild.ID })
	eIn := seed(accB, "505", func(tx *model.Transaction) { tx.CategoryID = &transferChild.ID })

	candidates, err := repo.ListTransferCandidates(ctx, userID, 3)
	if err != nil {
		t.Fatalf("ListTransferCandidates: %v", err)
	}
	if len(candidates) != 5 {
		t.Fatalf("got %d candidates, want 5", len(candidates))
	}

	find := func(idA, idB int64) *repository.TransferCandidate {
		t.Helper()
		for i := range candidates {
			c := &candidates[i]
			if (c.A.ID == idA && c.B.ID == idB) || (c.A.ID == idB && c.B.ID == idA) {
				return c
			}
		}
		t.Fatalf("candidate (%d, %d) not found in %+v", idA, idB, candidates)
		return nil
	}
	for _, tc := range []struct {
		name       string
		idA, idB   int64
		wantCounts bool
	}{
		{"both in Transfers", aOut.ID, aIn.ID, false},
		{"child category + uncategorized", bOut.ID, bIn.ID, true},
		{"all split lines under Transfers + Transfers", cOut.ID, cIn.ID, false},
		{"hidden + Transfers", dOut.ID, dIn.ID, false},
		{"both in Transfers child category", eOut.ID, eIn.ID, false},
	} {
		cand := find(tc.idA, tc.idB)
		if cand.CountsInReports != tc.wantCounts {
			t.Errorf("%s: CountsInReports = %v, want %v", tc.name, cand.CountsInReports, tc.wantCounts)
		}
	}
}

func TestListTransferCandidates_ExcludesSameAccountDifferentAssetAndOutsideWindow(t *testing.T) {
	g := openTestDB(t)
	ctx := context.Background()
	repo := repository.NewTransactionRepository(g)
	userID, accA, accB := seedTransferFixtureAccounts(t, g)
	usdID := lookupUSDAssetID(t, g)

	// Same account — never a transfer candidate even with opposite amounts.
	seedFlowTxn(t, g, userID, accA, usdID, "-75", "2026-06-01")
	seedFlowTxn(t, g, userID, accA, usdID, "75", "2026-06-01")

	// Different accounts, opposite amounts, but 10 days apart — outside the
	// default 3-day window.
	seedFlowTxn(t, g, userID, accA, usdID, "-200", "2026-06-01")
	seedFlowTxn(t, g, userID, accB, usdID, "200", "2026-06-11")

	candidates, err := repo.ListTransferCandidates(ctx, userID, 3)
	if err != nil {
		t.Fatalf("ListTransferCandidates: %v", err)
	}
	if len(candidates) != 0 {
		t.Fatalf("got %d candidates, want 0", len(candidates))
	}
}

func TestListTransferCandidates_SkipsAlreadyLinkedAndTenantIsolated(t *testing.T) {
	g := openTestDB(t)
	ctx := context.Background()
	repo := repository.NewTransactionRepository(g)
	userID, accA, accB := seedTransferFixtureAccounts(t, g)
	otherUserID, otherAccA, otherAccB := seedTransferFixtureAccounts(t, g)
	usdID := lookupUSDAssetID(t, g)

	a := seedFlowTxn(t, g, userID, accA, usdID, "-300", "2026-06-05")
	b := seedFlowTxn(t, g, userID, accB, usdID, "300", "2026-06-05")
	if _, _, err := repo.LinkTransferPair(ctx, userID, a.ID, b.ID); err != nil {
		t.Fatalf("LinkTransferPair: %v", err)
	}

	// Another user has a matching pair too — must never surface in userID's list.
	seedFlowTxn(t, g, otherUserID, otherAccA, usdID, "-300", "2026-06-05")
	seedFlowTxn(t, g, otherUserID, otherAccB, usdID, "300", "2026-06-05")

	candidates, err := repo.ListTransferCandidates(ctx, userID, 3)
	if err != nil {
		t.Fatalf("ListTransferCandidates: %v", err)
	}
	if len(candidates) != 0 {
		t.Fatalf("got %d candidates for userID, want 0 (already linked)", len(candidates))
	}

	otherCandidates, err := repo.ListTransferCandidates(ctx, otherUserID, 3)
	if err != nil {
		t.Fatalf("ListTransferCandidates (other user): %v", err)
	}
	if len(otherCandidates) != 1 {
		t.Fatalf("got %d candidates for otherUserID, want 1", len(otherCandidates))
	}
}

func TestListTransferCandidates_GreedyBestMatchWins(t *testing.T) {
	g := openTestDB(t)
	ctx := context.Background()
	repo := repository.NewTransactionRepository(g)
	userID, accA, accB := seedTransferFixtureAccounts(t, g)
	usdID := lookupUSDAssetID(t, g)

	// Two outflows of -100 from accA on different dates; one inflow of 100
	// in accB. The inflow should pair with the closer-dated outflow.
	far := seedFlowTxn(t, g, userID, accA, usdID, "-100", "2026-06-01")
	near := seedFlowTxn(t, g, userID, accA, usdID, "-100", "2026-06-03")
	inflow := seedFlowTxn(t, g, userID, accB, usdID, "100", "2026-06-04")

	candidates, err := repo.ListTransferCandidates(ctx, userID, 3)
	if err != nil {
		t.Fatalf("ListTransferCandidates: %v", err)
	}
	if len(candidates) != 1 {
		t.Fatalf("got %d candidates, want 1", len(candidates))
	}
	pair := map[int64]bool{candidates[0].A.ID: true, candidates[0].B.ID: true}
	if !pair[near.ID] || !pair[inflow.ID] {
		t.Fatalf("candidate pair = (%d, %d), want the near match (%d, %d); far=%d should be left unmatched",
			candidates[0].A.ID, candidates[0].B.ID, near.ID, inflow.ID, far.ID)
	}
}

func TestLinkTransferPair_SetsSymmetricFieldsAndUnlinkRestores(t *testing.T) {
	g := openTestDB(t)
	ctx := context.Background()
	repo := repository.NewTransactionRepository(g)
	userID, accA, accB := seedTransferFixtureAccounts(t, g)
	usdID := lookupUSDAssetID(t, g)

	a := seedFlowTxn(t, g, userID, accA, usdID, "-150", "2026-06-07")
	b := seedFlowTxn(t, g, userID, accB, usdID, "150", "2026-06-07")

	linkedA, linkedB, err := repo.LinkTransferPair(ctx, userID, a.ID, b.ID)
	if err != nil {
		t.Fatalf("LinkTransferPair: %v", err)
	}
	if !linkedA.IsTransfer || !linkedB.IsTransfer {
		t.Fatalf("expected both legs IsTransfer=true")
	}
	if linkedA.TransferPairID == nil || *linkedA.TransferPairID != b.ID {
		t.Fatalf("legA.TransferPairID = %v, want %d", linkedA.TransferPairID, b.ID)
	}
	if linkedB.TransferPairID == nil || *linkedB.TransferPairID != a.ID {
		t.Fatalf("legB.TransferPairID = %v, want %d", linkedB.TransferPairID, a.ID)
	}

	// Re-read from the DB to make sure the writes actually persisted, not
	// just the in-memory structs LinkTransferPair returned.
	reread, err := repo.GetByID(ctx, userID, a.ID)
	if err != nil {
		t.Fatalf("GetByID a: %v", err)
	}
	if !reread.IsTransfer || reread.TransferPairID == nil || *reread.TransferPairID != b.ID {
		t.Fatalf("persisted leg A not linked correctly: %+v", reread)
	}

	if err := repo.UnlinkTransferPair(ctx, userID, a.ID); err != nil {
		t.Fatalf("UnlinkTransferPair: %v", err)
	}
	rerereadA, err := repo.GetByID(ctx, userID, a.ID)
	if err != nil {
		t.Fatalf("GetByID a after unlink: %v", err)
	}
	if rerereadA.IsTransfer || rerereadA.TransferPairID != nil {
		t.Fatalf("leg A still linked after unlink: %+v", rerereadA)
	}
	rerereadB, err := repo.GetByID(ctx, userID, b.ID)
	if err != nil {
		t.Fatalf("GetByID b after unlink: %v", err)
	}
	if rerereadB.IsTransfer || rerereadB.TransferPairID != nil {
		t.Fatalf("leg B still linked after unlink: %+v", rerereadB)
	}
}

func TestUnlinkTransferPair_NotFoundWhenNotLinked(t *testing.T) {
	g := openTestDB(t)
	ctx := context.Background()
	repo := repository.NewTransactionRepository(g)
	userID, accA, _ := seedTransferFixtureAccounts(t, g)
	usdID := lookupUSDAssetID(t, g)

	a := seedFlowTxn(t, g, userID, accA, usdID, "-10", "2026-06-07")

	if err := repo.UnlinkTransferPair(ctx, userID, a.ID); err != repository.ErrNotFound {
		t.Fatalf("UnlinkTransferPair on unlinked txn: got %v, want ErrNotFound", err)
	}
}

func TestLinkTransferPair_CrossTenantRejected(t *testing.T) {
	g := openTestDB(t)
	ctx := context.Background()
	repo := repository.NewTransactionRepository(g)
	userID, accA, _ := seedTransferFixtureAccounts(t, g)
	otherUserID, _, otherAccB := seedTransferFixtureAccounts(t, g)
	usdID := lookupUSDAssetID(t, g)

	a := seedFlowTxn(t, g, userID, accA, usdID, "-20", "2026-06-07")
	otherB := seedFlowTxn(t, g, otherUserID, otherAccB, usdID, "20", "2026-06-07")

	// userID attempting to link against otherUserID's transaction must fail
	// as not-found — the repo scopes both sides of the Where("user_id = ?").
	if _, _, err := repo.LinkTransferPair(ctx, userID, a.ID, otherB.ID); err != repository.ErrNotFound {
		t.Fatalf("cross-tenant LinkTransferPair: got %v, want ErrNotFound", err)
	}
}

// TestListTransferCandidates_SkipsDismissedPair is #510: once the user says a
// pair is "not a transfer", the matcher never proposes it again, but the rows
// stay eligible to pair with a different, still-plausible partner.
func TestListTransferCandidates_SkipsDismissedPair(t *testing.T) {
	g := openTestDB(t)
	ctx := context.Background()
	repo := repository.NewTransactionRepository(g)
	userID, accA, accB := seedTransferFixtureAccounts(t, g)
	usdID := lookupUSDAssetID(t, g)

	out := seedFlowTxn(t, g, userID, accA, usdID, "-500", "2026-06-01")
	wrong := seedFlowTxn(t, g, userID, accB, usdID, "500", "2026-06-01")
	right := seedFlowTxn(t, g, userID, accB, usdID, "500", "2026-06-03")

	candidates, err := repo.ListTransferCandidates(ctx, userID, 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 1 || candidates[0].B.ID != wrong.ID {
		t.Fatalf("before dismissal: candidates = %+v, want the same-day pair", candidates)
	}

	otherUser := seedTestUser(t, g)
	if err := repo.DismissTransferPair(ctx, otherUser, out.ID, wrong.ID); err != repository.ErrNotFound {
		t.Fatalf("cross-tenant dismiss err = %v, want ErrNotFound", err)
	}
	if err := repo.DismissTransferPair(ctx, userID, wrong.ID, out.ID); err != nil {
		t.Fatalf("DismissTransferPair: %v", err)
	}

	candidates, err = repo.ListTransferCandidates(ctx, userID, 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 1 {
		t.Fatalf("after dismissal: got %d candidates, want 1", len(candidates))
	}
	got := map[int64]bool{candidates[0].A.ID: true, candidates[0].B.ID: true}
	if !got[out.ID] || !got[right.ID] {
		t.Fatalf("after dismissal: pair = (%d, %d), want (%d, %d)", candidates[0].A.ID, candidates[0].B.ID, out.ID, right.ID)
	}
}
