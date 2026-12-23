package service_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/valuation"
)

// TestAccountService_UpdateBalance covers the manual "update balance" path
// (#504, #804): reports preserve the ledger after opening. Only an owner
// can confirm the recomputed difference, outside flow analytics.
func TestAccountService_UpdateBalance(t *testing.T) {
	svc, userID, g := newAccountSvc(t)
	svc.WithValuation(valuation.NewService(
		repository.NewPositionRepository(g),
		repository.NewPriceRepository(g),
		repository.NewAssetRepository(g),
		repository.NewAccountRepository(g),
	))
	t.Cleanup(func() {
		g.Where("user_id = ?", userID).Delete(&model.AccountBalanceObservation{})
	})
	ctx := context.Background()
	d := decimal.RequireFromString

	newAcct := func(t *testing.T, i int, opening string) *model.Account {
		t.Helper()
		in := validInput(tcSuffix(i))
		in.OpeningBalance = d(opening)
		a, err := svc.Create(ctx, userID, in)
		if err != nil {
			t.Fatalf("create: %v", err)
		}
		return a
	}
	flow := func(t *testing.T, a *model.Account, amount string) {
		t.Helper()
		desc := "flow"
		if err := repository.NewTransactionRepository(g).Create(ctx, &model.Transaction{
			UserID: userID, AccountID: a.ID, AssetID: a.PrimaryQuoteAssetID, Kind: model.KindFlow,
			Amount: d(amount), Description: &desc, TransactionDate: time.Now().UTC(), Source: "manual",
		}); err != nil {
			t.Fatalf("flow: %v", err)
		}
	}
	observations := func(t *testing.T, a *model.Account) []model.AccountBalanceObservation {
		t.Helper()
		var obs []model.AccountBalanceObservation
		if err := g.Where("account_id = ?", a.ID).Order("id").Find(&obs).Error; err != nil {
			t.Fatalf("observations: %v", err)
		}
		return obs
	}

	t.Run("late flow and superseding observation invalidate previews", func(t *testing.T) {
		a := newAcct(t, 42, "100")
		report := func() service.DifferencePreview {
			res, err := svc.UpdateBalance(ctx, userID, a.ID, service.UpdateBalanceInput{Balance: d("90")})
			if err != nil || res.Recorded != nil {
				t.Fatalf("report: %+v %v", res, err)
			}
			obs := observations(t, a)
			delta := d("-10")
			return service.DifferencePreview{AssetID: a.PrimaryQuoteAssetID, ObservationID: obs[len(obs)-1].ID, Difference: &delta, Current: &res.Account.Balance}
		}
		old, fresh := report(), report()
		reject := func(in service.DifferencePreview) {
			t.Helper()
			if _, err := svc.ConfirmDifference(ctx, userID, a.ID, in); !errors.Is(err, service.ErrDifferenceChanged) {
				t.Fatalf("stale preview accepted: %v", err)
			}
		}
		reject(old)
		wrong := fresh
		amount := d("10")
		wrong.Difference = &amount
		reject(wrong)
		flow(t, a, "-10")
		reject(fresh)
		rs := service.NewReconciliationService(repository.NewTransactionRepository(g), repository.NewBalanceObservationRepository(g), repository.NewAccountRepository(g), 0.01)
		flags, err := rs.AttentionSummaries(ctx, userID)
		if err != nil || flags[a.ID].Count != 0 {
			t.Fatalf("late flow did not clear difference: %v %v", flags, err)
		}
		var n int64
		if err := g.Model(&model.Transaction{}).Where("account_id=? AND kind=?", a.ID, model.KindAdjustment).Count(&n).Error; err != nil || n != 0 {
			t.Fatalf("unexpected adjustments: %d %v", n, err)
		}
	})

	t.Run("simultaneous confirmations post once", func(t *testing.T) {
		a := newAcct(t, 43, "100")
		res, err := svc.UpdateBalance(ctx, userID, a.ID, service.UpdateBalanceInput{Balance: d("101")})
		if err != nil {
			t.Fatal(err)
		}
		obs := observations(t, a)
		diff := d("1")
		in := service.DifferencePreview{AssetID: a.PrimaryQuoteAssetID, ObservationID: obs[len(obs)-1].ID, Current: &res.Account.Balance, Difference: &diff}
		results := make(chan error, 2)
		for range 2 {
			go func() { _, err := svc.ConfirmDifference(ctx, userID, a.ID, in); results <- err }()
		}
		first, second := <-results, <-results
		if first == nil {
			first, second = second, first
		}
		if !errors.Is(first, service.ErrDifferenceChanged) || second != nil {
			t.Fatalf("confirmation results: %v %v", first, second)
		}
		fold, err := repository.NewTransactionRepository(g).FoldQuantity(ctx, userID, a.ID, a.PrimaryQuoteAssetID)
		if err != nil || !fold.Equal(d("101")) {
			t.Fatalf("ledger=%s err=%v", fold, err)
		}
	})

	t.Run("first update without anchor writes opening balance", func(t *testing.T) {
		a := newAcct(t, 11, "0")
		flow(t, a, "-40.25")
		res, err := svc.UpdateBalance(ctx, userID, a.ID, service.UpdateBalanceInput{Balance: d("959.75")})
		if err != nil {
			t.Fatalf("update balance: %v", err)
		}
		if res.Recorded == nil || res.Recorded.Kind != model.KindOpeningBalance || !res.Recorded.Amount.Equal(d("1000")) {
			t.Fatalf("recorded = %+v, want opening_balance 1000", res.Recorded)
		}
		if !res.Account.Balance.Equal(d("959.75")) {
			t.Errorf("balance = %s, want 959.75", res.Account.Balance)
		}
		obs := observations(t, a)
		if len(obs) != 1 || obs[0].Source != "manual" || !obs[0].ObservedQuantity.Equal(d("959.75")) {
			t.Fatalf("observations = %+v, want one manual 959.75", obs)
		}
		// Today's balance is observed now, not at midnight ("23h ago").
		if age := time.Since(obs[0].AsOf); age < 0 || age > time.Minute {
			t.Errorf("as_of = %s, want about now", obs[0].AsOf)
		}
	})

	t.Run("only confirmation writes an adjustment linked to its observation", func(t *testing.T) {
		a := newAcct(t, 12, "500.10")
		flow(t, a, "-0.10")
		res, err := svc.UpdateBalance(ctx, userID, a.ID, service.UpdateBalanceInput{Balance: d("487.333333333333333333")})
		if err != nil {
			t.Fatalf("update balance: %v", err)
		}
		want := d("-12.666666666666666667")
		if res.Recorded != nil || !res.Account.Balance.Equal(d("500")) {
			t.Fatalf("report changed the ledger: %+v", res)
		}
		obs := observations(t, a)
		if len(obs) != 2 {
			t.Fatalf("reports: %+v", obs)
		}
		in := service.DifferencePreview{AssetID: a.PrimaryQuoteAssetID, ObservationID: obs[1].ID, Difference: &want, Current: &res.Account.Balance}
		if _, err := svc.ConfirmDifference(ctx, seedTestUser(t, g), a.ID, in); err != service.ErrAccountNotFound {
			t.Fatalf("foreign owner: %v", err)
		}
		recorded, err := svc.ConfirmDifference(ctx, userID, a.ID, in)
		if err != nil || recorded.Kind != model.KindAdjustment || !recorded.Amount.Equal(want) {
			t.Fatalf("confirmation: %v %v", recorded, err)
		}
		if _, err := svc.ConfirmDifference(ctx, userID, a.ID, in); err != service.ErrDifferenceChanged {
			t.Fatalf("duplicate confirmation: %v", err)
		}
		var adj model.Transaction
		if err := g.First(&adj, recorded.ID).Error; err != nil {
			t.Fatalf("load adjustment: %v", err)
		}
		// obs[0] is the starting balance typed at creation (#704); the
		// update is the second observation.
		if adj.AcknowledgedAt == nil || adj.CausedByObservationID == nil || len(obs) != 2 || *adj.CausedByObservationID != obs[1].ID {
			t.Errorf("adjustment caused_by = %v, want observation %v", adj.CausedByObservationID, obs)
		}
		var pos model.Position
		if err := g.Where("account_id = ? AND asset_id = ?", a.ID, a.PrimaryQuoteAssetID).First(&pos).Error; err != nil {
			t.Fatalf("position: %v", err)
		}
		if !pos.Quantity.Equal(d("487.333333333333333333")) {
			t.Errorf("position = %s, want 487.333333333333333333", pos.Quantity)
		}
	})

	t.Run("matching balance records observation and no ledger row", func(t *testing.T) {
		a := newAcct(t, 13, "250")
		res, err := svc.UpdateBalance(ctx, userID, a.ID, service.UpdateBalanceInput{Balance: d("250.00")})
		if err != nil {
			t.Fatalf("update balance: %v", err)
		}
		if res.Recorded != nil {
			t.Errorf("recorded = %+v, want nil", res.Recorded)
		}
		// The starting balance (#704) plus this update.
		if len(observations(t, a)) != 2 {
			t.Error("want the observation recorded even when the ledger already matches")
		}
	})

	t.Run("past as_of is kept; future is rejected", func(t *testing.T) {
		a := newAcct(t, 14, "10")
		past := time.Now().UTC().AddDate(0, 0, -20)
		if _, err := svc.UpdateBalance(ctx, userID, a.ID, service.UpdateBalanceInput{Balance: d("12"), AsOf: &past}); err != nil {
			t.Fatalf("update balance: %v", err)
		}
		obs := observations(t, a)
		if len(obs) != 2 || obs[1].AsOf.UTC().Format("2006-01-02") != past.Format("2006-01-02") {
			t.Errorf("as_of = %v, want %s", obs, past.Format("2006-01-02"))
		}
		future := time.Now().UTC().AddDate(0, 0, 3)
		_, err := svc.UpdateBalance(ctx, userID, a.ID, service.UpdateBalanceInput{Balance: d("1"), AsOf: &future})
		if !errors.Is(err, service.ErrBalanceAsOfInFuture) {
			t.Errorf("err = %v, want ErrBalanceAsOfInFuture", err)
		}
	})

	t.Run("investment account is refused, linked or not", func(t *testing.T) {
		for i, linked := range []bool{false, true} {
			a := newAcct(t, 26+i, "0")
			set := map[string]any{"account_type": "investment"}
			if linked {
				set["plaid_account_id"] = "plaid-acct-" + tcSuffix(26+i)
			}
			if err := g.Model(&model.Account{}).Where("id = ?", a.ID).Updates(set).Error; err != nil {
				t.Fatalf("set up: %v", err)
			}
			_, err := svc.UpdateBalance(ctx, userID, a.ID, service.UpdateBalanceInput{Balance: d("1700")})
			if !errors.Is(err, service.ErrBalanceNeedsHoldings) {
				t.Errorf("linked=%v: err = %v, want ErrBalanceNeedsHoldings", linked, err)
			}
			if n := len(observations(t, a)); n != 0 {
				t.Errorf("linked=%v: %d observations written, want none", linked, n)
			}
		}
	})

	// The owner's reading counts on a bank-linked account too, while connected
	// and after disconnecting (#1044).
	t.Run("linked account takes the owner's balance", func(t *testing.T) {
		a := newAcct(t, 15, "0")
		if err := g.Model(&model.Account{}).Where("id = ?", a.ID).Update("plaid_account_id", "plaid-acct-"+tcSuffix(15)).Error; err != nil {
			t.Fatalf("link: %v", err)
		}
		res, err := svc.UpdateBalance(ctx, userID, a.ID, service.UpdateBalanceInput{Balance: d("41.20")})
		if err != nil {
			t.Fatalf("update balance: %v", err)
		}
		obs := observations(t, a)
		if len(obs) != 1 || obs[0].Source != "manual" || !obs[0].ObservedQuantity.Equal(d("41.20")) {
			t.Errorf("observations = %+v, want one manual reading", obs)
		}
		if !res.Account.Balance.Equal(d("41.20")) {
			t.Errorf("balance = %s, want 41.20", res.Account.Balance)
		}
	})

	// A linked card's own live figure proves nothing, but the owner's does.
	t.Run("linked card takes the owner's balance", func(t *testing.T) {
		a := newAcct(t, 17, "-100")
		if err := g.Model(&model.Account{}).Where("id = ?", a.ID).Updates(map[string]any{"account_type": "credit_card", "plaid_account_id": "plaid-acct-" + tcSuffix(17)}).Error; err != nil {
			t.Fatal(err)
		}
		obsRepo := repository.NewBalanceObservationRepository(g)
		view := service.NewReconciliationService(repository.NewTransactionRepository(g), obsRepo, repository.NewAccountRepository(g), 0)
		// open lists what waits for the owner, on the page and in the summary.
		open := func(want string) *service.ReconciliationCheckpoint {
			t.Helper()
			report, err := view.Report(ctx, userID, a.ID)
			if err != nil {
				t.Fatal(err)
			}
			var found *service.ReconciliationCheckpoint
			got := ""
			for i, cp := range report.Checkpoints {
				if cp.Latest && !cp.Difference.IsZero() {
					found, got = &report.Checkpoints[i], cp.Difference.String()
				}
			}
			summaries, err := view.AttentionSummaries(ctx, userID)
			if err != nil {
				t.Fatal(err)
			}
			summary := ""
			if s, ok := summaries[a.ID]; ok {
				summary = s.Delta.String()
			}
			if got != want || summary != want || report.NeedsAttention != (want != "") {
				t.Fatalf("difference %q, summary %q, want %q", got, summary, want)
			}
			return found
		}
		bank := func(balance string) {
			t.Helper()
			if err := obsRepo.Insert(ctx, &model.AccountBalanceObservation{UserID: userID, AccountID: a.ID, AssetID: a.PrimaryQuoteAssetID,
				ObservedQuantity: d(balance), AsOf: time.Now().UTC(), Source: "plaid"}); err != nil {
				t.Fatal(err)
			}
		}
		bank("-110")
		open("")
		if _, err := svc.UpdateBalance(ctx, userID, a.ID, service.UpdateBalanceInput{Balance: d("-125")}); err != nil {
			t.Fatal(err)
		}
		// The next sync does not take the owner's report away.
		bank("-111")
		cp := open("-25")
		if !cp.CanConfirm {
			t.Fatal("the difference cannot be confirmed")
		}
		if _, err := svc.ConfirmDifference(ctx, userID, a.ID, service.DifferencePreview{AssetID: cp.AssetID, ObservationID: cp.ObservationID, Difference: &cp.Difference, Current: &cp.Current}); err != nil {
			t.Fatalf("confirm: %v", err)
		}
		res, err := svc.GetResponse(ctx, userID, a.ID)
		if err != nil || !res.Balance.Equal(d("-125")) {
			t.Errorf("balance %v, %v", res.Balance, err)
		}
		// A purchase that arrives later is not a reason to ask again.
		flow(t, a, "-3")
		open("")
	})

	t.Run("another user's account is not found", func(t *testing.T) {
		a := newAcct(t, 16, "5")
		other := seedTestUser(t, g)
		_, err := svc.UpdateBalance(ctx, other, a.ID, service.UpdateBalanceInput{Balance: d("1")})
		if !errors.Is(err, service.ErrAccountNotFound) {
			t.Errorf("err = %v, want ErrAccountNotFound", err)
		}
		// Only the starting balance recorded at creation (#704).
		if len(observations(t, a)) != 1 {
			t.Error("cross-user update must not write")
		}
	})
}
