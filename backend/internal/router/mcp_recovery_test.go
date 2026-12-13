package router_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/mcpserver/mcpservertest"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/repository/plaidsource"
	"github.com/gregwym/offbook/backend/internal/router"
	"github.com/gregwym/offbook/backend/internal/service/auth"
	"github.com/gregwym/offbook/backend/internal/service/plaid"
)

type recoveryBearer string

func (b recoveryBearer) RoundTrip(req *http.Request) (*http.Response, error) {
	r := req.Clone(req.Context())
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}

const (
	replayAdded int32 = iota + 1
	replayModified
	replayPending
	replayPendingModified
	replayPostedOnly
	replaySamePage
	replayLinkInUpdate
)

// Keep the relink fixture intact for its ordinary web recovery assertions.
func checkRecoveryPreview(t *testing.T, db *gorm.DB, uid, account, source int64, day string, resend func(*gorm.DB, int32, int64)) {
	ctx := t.Context()
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	tx := db.Begin()
	must(tx.Error)
	defer tx.Rollback()
	const secret = "recovery-preview-fixture"
	server := httptest.NewServer(router.New(config.Config{SessionSecret: secret}, tx))
	defer server.Close()
	token, err := auth.NewMCPKeyService(repository.NewMCPKeyRepository(tx), secret).IssueUserKey(ctx, model.MCPUnified, uid)
	must(err)
	c := mcp.NewClient(&mcp.Implementation{Name: "recovery", Version: "1"}, nil)
	cs, err := c.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: server.URL + "/api/v1/mcp", HTTPClient: &http.Client{Transport: recoveryBearer(token)}, MaxRetries: -1}, nil)
	must(err)
	defer func() { _ = cs.Close() }()
	type args = map[string]any
	call := func(name string, input args, bad bool) args {
		t.Helper()
		r, e := cs.CallTool(ctx, mcpservertest.Action(name, input))
		must(e)
		wire, e := json.Marshal(r)
		must(e)
		if r.IsError != bad || strings.Contains(string(wire), "Fixture Older Purchase") {
			t.Fatalf("%s: %s", name, wire)
		}
		if bad {
			return args{"error": string(wire)}
		}
		raw, e := json.Marshal(r.StructuredContent)
		must(e)
		var data struct{ Data args }
		must(json.Unmarshal(raw, &data))
		return data.Data
	}
	must(tx.Model(&model.Transaction{}).Where("user_id=? AND account_id=? AND kind IN ?", uid, account, []string{model.KindOpeningBalance, model.KindFlow}).UpdateColumn("transaction_date", day).Error)
	ordinary := call("read_plaid_preview", args{"account_id": account, "from": day, "to": day, "archived_history": true}, false)
	if ordinary["sources"] != float64(0) {
		t.Fatalf("ordinary history included protected day: %v", ordinary)
	}
	item := args{"action": "recover_source", "source_id": source}
	preview := func(bad bool) args {
		t.Helper()
		return call("read_correction_preview", args{"items": []args{item}}, bad)
	}
	rejected := func(reason string) {
		t.Helper()
		got := preview(true)["error"].(string)
		if !strings.Contains(got, reason) || strings.Contains(got, "independent-source") || strings.Contains(got, "prior-match") {
			t.Fatalf("expected %q without provider details, got %s", reason, got)
		}
	}
	other := model.User{Email: fmt.Sprintf("recovery-%d@example.test", source), PasswordHash: "synthetic", LastScope: model.ScopePersonal, DefaultScope: model.ScopePersonal}
	must(tx.Create(&other).Error)
	_, err = plaid.NewCorrectionReceipts(tx).Preview(ctx, other.ID, []plaid.CorrectionItem{{Action: "recover_source", SourceID: source}}, 0)
	var detail plaid.RecoveryRejection
	if !errors.Is(err, plaid.ErrCorrectionSelection) || errors.As(err, &detail) {
		t.Fatalf("foreign source: %v", err)
	}
	var earlier int64
	must(tx.Raw(`SELECT min(id) FROM plaid_source_rows WHERE user_id=? AND provider_id=(SELECT provider_id FROM plaid_source_rows WHERE id=?)`, uid, source).Scan(&earlier).Error)
	if earlier == 0 || earlier == source {
		t.Fatal("missing superseded capture")
	}
	call("read_correction_preview", args{"items": []args{{"action": "recover_source", "source_id": earlier}}}, true)
	p := preview(false)
	line := p["lines"].([]any)[0].(args)
	pos := p["positions"].([]any)[0].(args)
	if line["source_id"] != float64(source) || line["date"] != day || line["delta"] != "-30" || pos["posted_before"] != "4095" || pos["posted_after"] != "4065" {
		t.Fatalf("unexpected recovery preview %v", p)
	}
	call("read_correction_preview", args{"items": []args{item, item}}, true)
	call("read_correction_preview", args{"items": []args{{"action": "recover_source", "source_id": source, "transaction_id": 1}}}, true)
	call("read_correction_preview", args{"items": []args{{"action": "offset", "transaction_id": 1, "source_id": source}}}, true)
	must(tx.Create(&model.CategorizationRule{UserID: uid, Pattern: "Older Purchase", MatchType: "contains", HideMatches: true, MarkReviewed: true}).Error)
	withRule := preview(false)
	mapped := withRule["lines"].([]any)[0].(args)
	if mapped["hidden"] != true || mapped["reviewed"] != true || withRule["digest"] == p["digest"] || withRule["digest"] != preview(false)["digest"] {
		t.Fatal("rule effects missing or changing across identical previews")
	}
	call("apply_correction", args{"operation_id": "offset", "digest": p["digest"], "lines": p["lines"]}, true)
	call("withdraw_adjustments", args{"operation_id": "withdraw", "digest": p["digest"], "lines": p["lines"]}, true)
	must(tx.SavePoint("before_conflicts").Error)
	must(tx.Exec("UPDATE transactions SET amount=-30 WHERE account_id=? AND kind='flow'", account).Error)
	rejected("same amount on the same day")
	must(tx.Exec("UPDATE transactions SET deleted_at=now(),deleted_by='user' WHERE account_id=? AND kind='flow'", account).Error)
	rejected("same amount on the same day")
	must(tx.RollbackTo("before_conflicts").Error)
	draft := " WHERE user_id=? AND external_id=(SELECT provider_id FROM plaid_source_rows WHERE id=?)"
	res := tx.Exec("UPDATE plaid_transaction_links SET confirmed_new=true"+draft, uid, source)
	must(res.Error)
	if res.RowsAffected != 1 {
		t.Fatal("missing fixture draft")
	}
	rejected("already confirmed as new")
	must(tx.SavePoint("resolve_decision").Error)
	resolve := args{"action": "recover_source", "source_id": source, "resolve_confirmed_new": true}
	selected := []args{resolve}
	resolvePreview := func(bad bool) args { return call("read_correction_preview", args{"items": selected}, bad) }
	// The fixture has an earlier addition and a later bank correction.
	must(tx.Exec("UPDATE plaid_transaction_links SET amount=-30, date=?"+draft, day, uid, source).Error)
	proofPII := repository.NewPIIRepository(tx)
	payload, e := proofPII.Get(ctx, "plaid_source_row", source, "payload")
	must(e)
	for i, amount := range []int{12, -34, -9} {
		var copyRow plaidsource.Row
		must(tx.Take(&copyRow, source).Error)
		provider := fmt.Sprintf("confirmed-%d", i)
		copyRow.ID, copyRow.ProviderID, copyRow.PayloadDigest = 0, provider, provider
		must(tx.Create(&copyRow).Error)
		var fields map[string]json.RawMessage
		must(json.Unmarshal([]byte(payload), &fields))
		fields["amount"] = json.RawMessage(fmt.Sprint(amount))
		fields["transaction_id"] = json.RawMessage(fmt.Sprintf("%q", provider))
		body, err := json.Marshal(fields)
		must(err)
		must(proofPII.Set(ctx, "plaid_source_row", copyRow.ID, "payload", string(body)))
		must(tx.Exec(`INSERT INTO plaid_transaction_links(user_id,account_link_id,external_id,confirmed_new,date,description,amount)
            SELECT user_id,account_link_id,?,true,date,description,? FROM plaid_transaction_links`+draft, provider, -amount, uid, source).Error)
		selected = append(selected, args{"action": "recover_source", "source_id": copyRow.ID, "resolve_confirmed_new": true})
	}
	must(tx.SavePoint("verified_decision").Error)
	decisionPlan := resolvePreview(false)
	if len(decisionPlan["lines"].([]any)) != len(selected) {
		t.Fatal("partial decision preview")
	}
	decisionLine := decisionPlan["lines"].([]any)[0].(args)
	if decisionLine["confirmed_new_link_id"] == nil || decisionLine["delta"] != "-30" {
		t.Fatal("missing decision impact")
	}
	rejected("already confirmed as new")
	linkID := decisionLine["confirmed_new_link_id"]
	edits := []args{{"table": "plaid_transaction_links", "action": "update", "id": linkID, "fields": args{"confirmed_new": "false"}}}
	check := func(want string) {
		state := call("read_records", args{"table": "plaid_transaction_links", "id": linkID}, false)
		if state["values"].(args)["confirmed_new"] != want {
			t.Fatal(state)
		}
	}
	check("true")
	trial := call("read_record_preview", args{"edits": edits}, false)
	check("true")
	saved := call("apply_records", args{"edits": edits, "digest": trial["digest"], "operation_id": "link-edit"}, false)
	check("false")
	back := call("read_record_undo", args{"undo_of": saved["receipt_id"]}, false)
	call("undo_records", args{"undo_of": saved["receipt_id"], "digest": back["digest"], "operation_id": "link-undo"}, false)
	check("true")
	resolveOrder := args{"operation_id": "resolve", "digest": decisionPlan["digest"], "lines": decisionPlan["lines"]}
	must(tx.Exec("UPDATE plaid_transaction_links SET amount=amount+1"+draft, uid, source).Error)
	resolvePreview(true)
	call("recover_bank_entries", resolveOrder, true)
	must(tx.RollbackTo("verified_decision").Error)
	must(tx.Exec("UPDATE transactions SET amount=-30 WHERE account_id=? AND kind='flow'", account).Error)
	if !strings.Contains(resolvePreview(true)["error"].(string), "same amount on the same day") {
		t.Fatal("duplicate not detected")
	}
	must(tx.RollbackTo("verified_decision").Error)
	// Force a late failure on the last link, after the archive writer and earlier matches.
	must(tx.Exec(`CREATE FUNCTION skip_last_match() RETURNS trigger LANGUAGE plpgsql AS $$
        BEGIN RETURN NULL; END $$`).Error)
	must(tx.Exec(`CREATE TRIGGER skip_last_match BEFORE UPDATE ON plaid_transaction_links
        FOR EACH ROW WHEN (OLD.external_id='confirmed-2') EXECUTE FUNCTION skip_last_match()`).Error)
	call("recover_bank_entries", resolveOrder, true)
	if resolvePreview(false)["digest"] != decisionPlan["digest"] {
		t.Fatal("partial write on failed match")
	}
	must(tx.RollbackTo("verified_decision").Error)
	receipt := call("recover_bank_entries", resolveOrder, false)
	id := receipt["receipt_id"]
	if call("recover_bank_entries", resolveOrder, false)["receipt_id"] != id {
		t.Fatal("duplicate recovery")
	}
	if len(receipt["changes"].([]any)) != len(selected) {
		t.Fatal("partial decision recovery")
	}
	bookedID := receipt["changes"].([]any)[0].(args)["transaction_id"]
	var n int64
	must(tx.Raw("SELECT count(*) FROM plaid_transaction_links"+draft+" AND NOT confirmed_new AND transaction_id=?", uid, source, bookedID).Scan(&n).Error)
	if n != 1 {
		t.Fatal("decision not linked")
	}
	reverse := call("read_correction_preview", args{"undo_of": id}, false)
	revOrder := args{"operation_id": "reverse-resolve", "digest": reverse["digest"], "lines": reverse["lines"], "undo_of": id}
	must(tx.SavePoint("linked").Error)
	must(tx.Exec("UPDATE plaid_transaction_links SET transaction_id=NULL"+draft, uid, source).Error)
	call("undo_correction", revOrder, true)
	must(tx.RollbackTo("linked").Error)
	call("undo_correction", revOrder, false)
	must(tx.Raw("SELECT count(*) FROM plaid_transaction_links"+draft+" AND confirmed_new AND transaction_id IS NULL", uid, source).Scan(&n).Error)
	if n != 1 {
		t.Fatal("decision not restored")
	}
	must(tx.RollbackTo("resolve_decision").Error)
	selected = selected[:1]
	denied := call("recover_bank_entries", args{"operation_id": "stale-decision", "digest": withRule["digest"], "lines": withRule["lines"]}, true)
	if !strings.Contains(denied["error"].(string), "obtain a current preview") {
		t.Fatalf("write exposed the preview decision: %v", denied)
	}
	must(tx.Exec("UPDATE plaid_transaction_links SET confirmed_new=false, canonical_id='prior-match'"+draft, uid, source).Error)
	rejected("already has a canonical match")
	must(tx.Exec("UPDATE plaid_transaction_links SET transaction_id=(SELECT min(id) FROM transactions WHERE account_id=?)"+draft, account, uid, source).Error)
	rejected("already matched to a ledger entry")
	must(tx.Exec("UPDATE plaid_transaction_links SET transaction_id=NULL, canonical_id=external_id, external_id='another-id'"+draft, uid, source).Error)
	rejected("as its canonical match")
	must(tx.RollbackTo("before_conflicts").Error)
	must(tx.Exec("DELETE FROM plaid_transaction_links"+draft, uid, source).Error)
	preview(false)
	must(tx.Exec(`DELETE FROM plaid_transaction_links WHERE user_id=? AND account_link_id IN
		(SELECT id FROM plaid_account_links WHERE account_id=? AND retired)`, uid, account).Error)
	preview(false)
	roundTrip := func(activeItem int64) {
		t.Helper()
		must(tx.SavePoint("cycle").Error)
		makeOrder := func(op string, plan args) args {
			return args{"operation_id": op, "digest": plan["digest"], "lines": plan["lines"]}
		}
		call("recover_bank_entries", makeOrder("stale", p), true)
		proposal := preview(false)
		if activeItem == 0 {
			// Book two saved originals in reverse ID order in one retired account.
			var second plaidsource.Row
			must(tx.Take(&second, source).Error)
			second.ID, second.ProviderID, second.PayloadDigest = 0, "second-original", "second"
			must(tx.Create(&second).Error)
			pii := repository.NewPIIRepository(tx)
			raw, err := pii.Get(ctx, "plaid_source_row", source, "payload")
			must(err)
			var data map[string]json.RawMessage
			must(json.Unmarshal([]byte(raw), &data))
			data["amount"], data["transaction_id"] = json.RawMessage("17"), json.RawMessage(`"second-original"`)
			rawBody, err := json.Marshal(data)
			must(err)
			must(pii.Set(ctx, "plaid_source_row", second.ID, "payload", string(rawBody)))
			proposal = call("read_correction_preview", args{"items": []args{{"action": "recover_source", "source_id": second.ID}, item}}, false)
		}
		order := makeOrder("recover", proposal)
		var foreign plaid.CorrectionOrder
		raw, err := json.Marshal(order)
		must(err)
		must(json.Unmarshal(raw, &foreign))
		if _, err := plaid.NewCorrectionReceipts(tx).RecoverBankEntries(ctx, other.ID, foreign); err == nil {
			t.Fatal("foreign recovery")
		}
		receipt := call("recover_bank_entries", order, false)
		id := receipt["receipt_id"]
		if call("recover_bank_entries", order, false)["receipt_id"] != id {
			t.Fatal("retry")
		}
		call("apply_correction", order, true)
		call("recover_bank_entries", makeOrder("again", proposal), true)
		preview(true)
		changes := receipt["changes"].([]any)
		lines := proposal["lines"].([]any)
		if len(changes) != len(lines) {
			t.Fatal("partial recovery")
		}
		for i, change := range changes {
			if change.(args)["source_id"] != lines[i].(args)["source_id"] {
				t.Fatal("source order changed")
			}
		}
		rowID := changes[len(changes)-1].(args)["transaction_id"]
		var row model.Transaction
		must(tx.First(&row, int64(rowID.(float64))).Error)
		if row.HiddenAt == nil || row.ReviewedAt == nil {
			t.Fatal("missed rule")
		}
		booked, e := repository.NewTransactionRepository(tx).FoldQuantity(ctx, uid, account, row.AssetID)
		must(e)
		if booked.String() != proposal["positions"].([]any)[0].(args)["posted_after"] || row.Amount.String() != lines[len(lines)-1].(args)["delta"] {
			t.Fatal("posted amount or position differs from preview", booked, row.Amount)
		}
		lookup := func() args { return call("read_correction_receipt", args{"receipt_id": id}, false) }
		if lookup()["needs_review"] == true {
			t.Fatal("unmodified recovery flagged")
		}
		rev := call("read_correction_preview", args{"undo_of": id}, false)
		undo := makeOrder("undo", rev)
		undo["undo_of"] = id
		must(tx.SavePoint("edits").Error)
		must(tx.Create(&model.TransactionSplit{UserID: uid, TransactionID: row.ID, Amount: row.Amount}).Error)
		call("undo_correction", undo, true)
		must(tx.RollbackTo("edits").Error)
		must(tx.Exec("UPDATE transactions SET transfer_pair_id=(SELECT min(id) FROM transactions WHERE user_id=? AND id<>?) WHERE id=?", uid, row.ID, row.ID).Error)
		call("undo_correction", undo, true)
		must(tx.RollbackTo("edits").Error)
		offset := call("read_correction_preview", args{"items": []args{{"action": "offset", "transaction_id": row.ID}}}, false)
		call("apply_correction", makeOrder("offset-recovery", offset), false)
		call("undo_correction", undo, true)
		must(tx.RollbackTo("edits").Error)
		must(tx.Model(&model.Transaction{}).Where("id=?", row.ID).Update("notes", "later").Error)
		call("undo_correction", undo, true)
		if lookup()["needs_review"] != true {
			t.Fatal("change not flagged")
		}
		must(tx.RollbackTo("edits").Error)
		must(tx.Exec(`INSERT INTO plaid_source_rows(user_id,plaid_item_id,provider_account_id,provider_id,product,event,booked_date,payload_digest,first_request_id,first_seen_at,last_seen_at,outcome,reason)
 SELECT user_id,plaid_item_id,'',provider_id,product,'removed','','gone','later',now(),now(),'removed','no_live_ledger_entry' FROM plaid_source_rows WHERE id=?`, source).Error)
		call("undo_correction", undo, true)
		if lookup()["needs_review"] != true {
			t.Fatal("change not flagged")
		}
		must(tx.RollbackTo("edits").Error)
		undone := call("undo_correction", undo, false)
		if call("undo_correction", undo, false)["receipt_id"] != undone["receipt_id"] {
			t.Fatal("undo retry")
		}
		preview(true)
		qty, e := repository.NewTransactionRepository(tx).FoldQuantity(ctx, uid, account, row.AssetID)
		must(e)
		if call("recover_bank_entries", order, false)["undone_by"] != undone["receipt_id"] {
			t.Fatal("lost reversal link on retry")
		}
		if qty.String() != "4095" {
			t.Fatal(qty)
		}
		if activeItem != 0 {
			var external string
			must(tx.Model(&model.Account{}).Where("id=?", account).Pluck("plaid_account_id", &external).Error)
			retry := func(id, prior string) int64 {
				payload, err := json.Marshal(args{"PlaidTransactionID": id, "PendingTransactionID": prior, "PlaidAccountID": external, "Date": day, "Amount": "31"})
				must(err)
				failed := model.PlaidSyncError{UserID: uid, PlaidItemID: activeItem, RawPayload: payload, ErrorCode: model.PlaidSyncErrorCodeValidation, ErrorMessage: "fixture"}
				must(tx.Create(&failed).Error)
				return failed.ID
			}
			direct := retry("independent-source", "")
			replacement := retry("posted-replay", "independent-source")
			unlinked := retry("posted-replay", "")
			for _, tc := range []struct {
				name     string
				events   []int32
				failedID int64
			}{
				{"added", []int32{replayAdded}, 0},
				{"modified", []int32{replayModified}, 0},
				{"replacement", []int32{replayPending}, 0},
				{"modified replacement", []int32{replayPending, replayPendingModified}, 0},
				{"replacement and modification in one sync", []int32{replaySamePage}, 0},
				{"only modification links the same-sync addition", []int32{replayLinkInUpdate}, unlinked},
				{"later update omits pending ID", []int32{replayPending, replayPostedOnly}, 0},
				{"modified without preceding addition", []int32{replayPendingModified}, 0},
				{"retry", nil, direct},
				{"retry replacement", nil, replacement},
				{"later retry omits pending ID", []int32{replayPending}, unlinked},
			} {
				must(tx.SavePoint("resend").Error)
				for _, variant := range tc.events {
					resend(tx, variant, 0)
				}
				if tc.failedID != 0 {
					resend(tx, 0, tc.failedID)
					var failed model.PlaidSyncError
					must(tx.First(&failed, tc.failedID).Error)
					if failed.ResolvedAt != nil {
						t.Errorf("%s marked resolved", tc.name)
					}
				}
				var count int64
				must(tx.Model(&model.Transaction{}).Where("user_id=? AND plaid_transaction_id IN ('independent-source','posted-replay')", uid).Count(&count).Error)
				after, err := repository.NewTransactionRepository(tx).FoldQuantity(ctx, uid, account, row.AssetID)
				must(err)
				if count != 0 || !after.Equal(qty) {
					t.Errorf("%s reposted an undone entry: live %d, quantity %s to %s", tc.name, count, qty, after)
				}
				must(tx.RollbackTo("resend").Error)
			}
			// The same amount and new ID alone do not establish a replacement.
			resend(tx, replayPostedOnly, 0)
			independent, err := repository.NewTransactionRepository(tx).FoldQuantity(ctx, uid, account, row.AssetID)
			must(err)
			if independent.String() != "4064" {
				t.Fatalf("unrelated update was blocked: %s", independent)
			}
		}
		must(tx.RollbackTo("cycle").Error)
	}
	roundTrip(0)
	must(tx.SavePoint("archived").Error)
	must(tx.Exec(`INSERT INTO plaid_account_links
		(user_id,plaid_item_id,external_id,account_id,institution,name,account_type,currency,retired,relinked_at)
		SELECT user_id,plaid_item_id,external_id || '-ambiguous',account_id,institution,name,account_type,currency,retired,relinked_at
		FROM plaid_account_links WHERE account_id=? AND retired AND relinked_at IS NOT NULL`, account).Error)
	rejected("No single eligible account link")
	must(tx.RollbackTo("archived").Error)
	must(tx.Exec("UPDATE accounts SET is_active=false WHERE id=?", account).Error)
	rejected("No single eligible account link")
	must(tx.RollbackTo("archived").Error)
	// Switch the same synthetic capture to the verified current account.
	var active struct {
		ID         int64
		ExternalID string
	}
	must(tx.Raw(`SELECT l.plaid_item_id AS id,l.external_id FROM plaid_account_links l JOIN accounts a
	 ON a.id=l.account_id AND a.plaid_account_id=l.external_id WHERE a.id=? AND NOT l.retired`, account).Scan(&active).Error)
	pii := repository.NewPIIRepository(tx)
	raw, e := pii.Get(ctx, "plaid_source_row", source, "payload")
	must(e)
	var original map[string]json.RawMessage
	must(json.Unmarshal([]byte(raw), &original))
	save := func() {
		body, e := json.Marshal(original)
		must(e)
		must(pii.Set(ctx, "plaid_source_row", source, "payload", string(body)))
	}
	original["account_id"], err = json.Marshal(active.ExternalID)
	must(err)
	original["amount"] = json.RawMessage("30.000000000000000001")
	save()
	rejected("does not match the saved account")
	must(tx.Exec("UPDATE plaid_source_rows SET plaid_item_id=?,provider_account_id=? WHERE id=?", active.ID, active.ExternalID, source).Error)
	rejected("another connection or source account") // The older revision still belongs to a different connection.
	original["transaction_id"] = json.RawMessage(`"independent-source"`)
	save()
	must(tx.Exec("UPDATE plaid_source_rows SET provider_id='independent-source' WHERE id=?", source).Error)
	current := preview(false)
	if current["lines"].([]any)[0].(args)["delta"] != "-30.000000000000000001" {
		t.Fatal("lost source precision")
	}
	if !strings.Contains(resolvePreview(true)["error"].(string), "Only retired replacements") {
		t.Fatal("accepted active decision")
	}
	roundTrip(active.ID)
	original["iso_currency_code"] = json.RawMessage(`"EUR"`)
	save()
	rejected("does not match the saved account")
	original["iso_currency_code"] = json.RawMessage(`"USD"`)
	original["pending_transaction_id"] = json.RawMessage(`"was-pending"`)
	save()
	rejected("references a pending transaction")
	delete(original, "pending_transaction_id")
	original["pending"] = json.RawMessage("true")
	save()
	rejected("still pending")
	must(tx.RollbackTo("archived").Error)
	must(tx.Exec("UPDATE transactions SET plaid_transaction_id=(SELECT provider_id FROM plaid_source_rows WHERE id=?) WHERE id=(SELECT min(id) FROM transactions WHERE account_id=?)", source, account).Error)
	rejected("ledger already references this bank ID")
	must(tx.RollbackTo("archived").Error)
	var removed plaidsource.Row
	must(tx.Take(&removed, source).Error)
	removed.ID, removed.Event, removed.ProviderAccountID, removed.PayloadDigest = 0, "removed", "", "cancelled"
	must(tx.Create(&removed).Error)
	rejected("bank reported a removal")
	must(tx.RollbackTo("archived").Error)
	must(tx.Exec("UPDATE plaid_source_rows SET event='removed' WHERE id=?", source).Error)
	preview(true)
	var count int64
	must(tx.Table("correction_receipts").Where("user_id=?", uid).Count(&count).Error)
	if count != 0 {
		t.Fatal("preview wrote a receipt")
	}
	must(tx.Table("plaid_source_rows").Where("id=? AND transaction_id IS NULL AND outcome='pending_review'", source).Count(&count).Error)
	if count != 1 {
		t.Fatal("preview changed the source link")
	}
}
