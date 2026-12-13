package household_test

import (
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

func TestMCPUnified_OpeningEvidence(t *testing.T) {
	_, db := newAggregator(t)
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	user := seedUser(t, db, "opening")
	other := seedUser(t, db, "other")
	first, second := seedAccount(t, db, user, "first"), seedAccount(t, db, user, "second")
	t.Cleanup(func() {
		db.Exec("DELETE FROM correction_receipts WHERE user_id=?", user)
		db.Unscoped().Where("user_id=?", user).Delete(&model.Transaction{})
		db.Unscoped().Where("user_id=?", user).Delete(&model.Position{})
		db.Where("user_id=?", user).Delete(&model.AccountBalanceObservation{})
	})
	flow := func(a *model.Account, amount string) {
		note := "private-marker"
		row := model.Transaction{UserID: user, AccountID: a.ID, AssetID: a.PrimaryQuoteAssetID, TransactionDate: time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC), Source: "manual", Kind: model.KindFlow, Amount: decimal.RequireFromString(amount), Notes: &note}
		must(db.Create(&row).Error)
	}
	flow(first, "-7.000000000000000001")
	flow(second, "20")
	client, call := correctionClients(t, db)
	cs, foreign := client(user), client(other)
	type args = map[string]any
	firstDay := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	observation := func(a *model.Account, at time.Time, amount string) int64 {
		obs := model.AccountBalanceObservation{UserID: user, AccountID: a.ID, AssetID: a.PrimaryQuoteAssetID, Source: "plaid", AsOf: at, ObservedQuantity: decimal.RequireFromString(amount)}
		must(db.Create(&obs).Error)
		return obs.ID
	}
	opening := func(a *model.Account, obsID int64, value string) int64 {
		open := model.Transaction{UserID: user, AccountID: a.ID, AssetID: a.PrimaryQuoteAssetID, TransactionDate: firstDay.AddDate(0, 0, 2), Source: "system", Kind: model.KindOpeningBalance, CausedByObservationID: &obsID, Amount: decimal.RequireFromString(value)}
		must(db.Create(&open).Error)
		return open.ID
	}
	anchor := observation(first, firstDay.AddDate(0, 0, 5), "19")
	original := opening(first, anchor, "26")
	observation(first, firstDay.AddDate(0, 1, 0), "128")
	_ = observation(second, firstDay, "20")
	later := observation(second, firstDay.AddDate(0, 0, 6), "25")
	wrong := opening(second, later, "5")
	evidence := args{"from": "2026-09-01", "through": "2026-09-15", "opening_amount": "2.000000000000000001", "closing_amount": "-5"}
	item := args{"transaction_id": original, "action": "revise_opening", "statement": evidence}
	input := args{"items": []args{item}}
	preview := func(bad bool) args { return call(cs, "read_correction_preview", input, bad) }
	var connection int64
	must(db.Raw("INSERT INTO plaid_items(user_id,plaid_item_id,access_token_enc) VALUES (?, 'synthetic-evidence', ''::bytea) RETURNING id", user).Scan(&connection).Error)
	t.Cleanup(func() { db.Exec("DELETE FROM plaid_items WHERE id=?", connection) })
	must(db.Exec(`INSERT INTO plaid_source_rows(user_id,plaid_item_id,account_id,provider_account_id,provider_id,product,event,booked_date,payload_digest,first_request_id,first_seen_at,last_seen_at,outcome,transaction_id)
 SELECT user_id, ?,account_id,'external','posted','bank','added','2026-09-01','fixture','r1',now(),now(),'posted',id FROM transactions WHERE user_id=? AND account_id=? AND kind='flow'`, connection, user, first.ID).Error)
	revision := func(name, evt, day, ref string) {
		must(db.Exec(`INSERT INTO plaid_source_rows(user_id,plaid_item_id,provider_account_id,provider_id,product,event,booked_date,payload_digest,first_request_id,first_seen_at,last_seen_at,outcome)
 VALUES (?,?,'',?,'bank',?,?,?,'r2',now(),now(),'ignored')`, user, connection, ref, evt, day, name).Error)
	}
	roundTrip := func(tool string, plan args, accountID, openingID int64, after, prior string) {
		t.Helper()
		op := func(id string, p args) args {
			return args{"operation_id": id, "digest": p["digest"], "lines": p["lines"]}
		}
		opID := tool + "-" + prior
		order := op(opID, plan)
		otherTool := "revise_opening"
		if tool == "revise_opening" {
			otherTool = "withdraw_opening"
		}
		call(cs, otherTool, order, true)
		call(foreign, tool, order, true)
		call(cs, "apply_correction", order, true)
		receipt := call(cs, tool, order, false)
		id := receipt["receipt_id"]
		ch := receipt["changes"].([]any)[0].(args)
		if tool == "withdraw_opening" {
			if ch["after"] != nil {
				t.Fatal("withdrawal left an opening")
			}
		} else if ch["after"].(args)["date"] != evidence["from"] || ch["after"].(args)["amount"] != evidence["opening_amount"] {
			t.Fatal("wrong opening after revision")
		}
		if call(cs, tool, order, false)["receipt_id"] != id {
			t.Fatal("lost replay")
		}
		call(cs, tool, op("another", plan), true)
		quantity := func(want string) {
			v, e := repository.NewTransactionRepository(db).FoldQuantity(ctx, user, accountID, first.PrimaryQuoteAssetID)
			must(e)
			var pos model.Position
			must(db.Take(&pos, "account_id=? AND user_id=? AND asset_id=?", accountID, user, first.PrimaryQuoteAssetID).Error)
			if pos.Quantity.String() != want {
				t.Fatalf("position %s, want %s", pos.Quantity, want)
			}
			if v.String() != want {
				t.Fatalf("want quantity %s got %s", want, v)
			}
		}
		quantity(after)
		lookup := func() args { return call(cs, "read_correction_receipt", args{"receipt_id": id}, false) }
		if lookup()["needs_review"] != nil {
			t.Fatal("fresh receipt flagged")
		}
		rev := call(cs, "read_correction_preview", args{"undo_of": id}, false)
		undo := op("undo-"+opID, rev)
		undo["undo_of"] = id
		if accountID == first.ID {
			revision("after", "removed", "", "posted")
			if lookup()["needs_review"] != true {
				t.Fatal("stale receipt not flagged")
			}
			call(cs, "undo_correction", undo, true)
			quantity(after)
			t.Log("unlinked cancellation blocked old undo without changing the ledger")
			must(db.Exec("DELETE FROM plaid_source_rows WHERE plaid_item_id=? AND payload_digest='after'", connection).Error)
		}
		undone := call(cs, "undo_correction", undo, false)
		if undone["undo_of"] != id || call(cs, "undo_correction", undo, false)["receipt_id"] != undone["receipt_id"] {
			t.Fatal("missing undo link")
		}
		quantity(prior)
		var restored model.Transaction
		must(db.Take(&restored, openingID).Error)
		if restored.CausedByObservationID == nil || !restored.TransactionDate.Equal(firstDay.AddDate(0, 0, 2)) {
			t.Fatal("lost link or date")
		}
		call(cs, tool, op("after-restore", plan), true)
		if call(cs, tool, order, false)["undone_by"] == nil {
			t.Fatal("lost original")
		}
		t.Log(tool, prior, after, "and back", prior)
	}

	before := preview(false)
	revision("other", "removed", "", "unrelated")
	if preview(false)["digest"] != before["digest"] {
		t.Fatal("unrelated evidence changed digest")
	}
	revision("late", "modified", "2026-09-21", "posted")
	if preview(false)["digest"] == before["digest"] {
		t.Error("unlinked redating not detected")
	}
	before = preview(false)
	revision("gone", "removed", "", "posted")
	if preview(false)["digest"] == before["digest"] {
		t.Fatal("unlinked cancellation not detected")
	}
	call(cs, "revise_opening", args{"operation_id": "stale", "digest": before["digest"], "lines": before["lines"]}, true)
	var unchanged model.Transaction
	must(db.Take(&unchanged, original).Error)
	if unchanged.Amount.String() != "26" {
		t.Fatal("stale correction applied")
	}
	t.Log("unlinked redating and cancellation invalidated the old preview, unrelated row did not")
	must(db.Exec("DELETE FROM plaid_source_rows WHERE plaid_item_id=? AND transaction_id IS NULL", connection).Error)
	result := preview(false)
	line := result["lines"].([]any)[0].(args)
	pos := result["positions"].([]any)[0].(args)
	if line["original_amount"] != "26" || line["delta"] != "-23.999999999999999999" || pos["posted_after"] != "-5" || pos["net_worth_delta"] != line["delta"] || pos["reported_quantity"] != "128" {
		t.Fatal(result)
	}
	t.Log("current report is 128, confirmed period closes at -5, delta", line["delta"])
	call(foreign, "read_correction_preview", input, true)
	evidence["closing_amount"] = "128"
	preview(true)
	evidence["closing_amount"] = "-5"
	evidence["from"] = "2026-09-03"
	preview(true)
	evidence["from"] = "2026-09-01"
	for _, invalid := range []string{"2.0000000000000000001", "2e-3", "", "1000000000000"} {
		evidence["opening_amount"] = invalid
		preview(true)
	}
	evidence["opening_amount"] = "2.000000000000000001"
	if preview(false)["digest"] != result["digest"] {
		t.Fatal("unstable")
	}
	roundTrip("revise_opening", result, first.ID, original, "-5", "18.999999999999999999")
	result = preview(false)
	must(db.Model(&model.Transaction{}).Where("account_id=? AND kind='flow'", first.ID).Update("notes", "changed").Error)
	if preview(false)["digest"] == result["digest"] {
		t.Fatal("edit ignored")
	}
	must(db.Model(&model.Transaction{}).Where("account_id=? AND kind='flow'", first.ID).Update("pending", true).Error)
	preview(true)
	item["transaction_id"] = wrong
	evidence["opening_amount"] = "0"
	evidence["closing_amount"] = "20"
	preview(true)
	item["action"] = "withdraw_opening"
	zero := preview(false)
	if zero["positions"].([]any)[0].(args)["posted_after"] != "20" {
		t.Fatal(zero)
	}
	t.Log("zero at start, later observation 25, removing erroneous 5 gives 20")
	evidence["opening_amount"] = "5"
	evidence["closing_amount"] = "25"
	preview(true)
	evidence["opening_amount"] = "0"
	evidence["closing_amount"] = "20"
	// Missing evidence stays distinct from a verified zero, even with a valid previous preview.
	roundTrip("withdraw_opening", zero, second.ID, wrong, "20", "25")
	delete(evidence, "opening_amount")
	preview(true)
	// A later, unrelated posted amount belongs to the current balance, not the closed cycle.
	must(db.Model(&model.Account{}).Where("id=?", second.ID).Updates(map[string]any{"account_type": "credit_card", "institution_slug": "matched-liability"}).Error)
	must(db.Model(&model.Transaction{}).Where("account_id=? AND kind='flow'", second.ID).Update("amount", decimal.NewFromInt(-19)).Error)
	must(db.Create(&model.Transaction{UserID: user, AccountID: second.ID, AssetID: second.PrimaryQuoteAssetID, TransactionDate: firstDay.AddDate(0, 1, 2), Source: "manual", Kind: model.KindFlow, Amount: decimal.NewFromInt(-8)}).Error)
	item["action"] = "revise_opening"
	evidence["opening_amount"] = "-12"
	evidence["closing_amount"] = "-31"
	card := preview(false)
	if card["positions"].([]any)[0].(args)["posted_after"] != "-39" {
		t.Fatal(card)
	}
	t.Log("credit card: verified -12 plus -19 closes at -31, later -8 gives current -39")
	evidence["opening_amount"] = "5"
	evidence["closing_amount"] = "-14"
	move := preview(false)
	if move["lines"].([]any)[0].(args)["delta"] != "0" {
		t.Fatal("date-only move changed amount")
	}
	roundTrip("revise_opening", move, second.ID, wrong, "-22", "-22")
	evidence["opening_amount"] = "-12"
	evidence["closing_amount"] = "-39"
	preview(true)
	evidence["closing_amount"] = "-31"
	earlier := observation(second, firstDay.AddDate(0, 0, -1), "0")
	preview(true)
	must(db.Delete(&model.AccountBalanceObservation{}, earlier).Error)
	preview(false)
	must(db.Model(&model.Transaction{}).Where("id=?", wrong).Update("caused_by_observation_id", nil).Error)
	preview(true)
}
