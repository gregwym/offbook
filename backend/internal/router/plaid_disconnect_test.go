package router_test

import (
	"strings"
	"testing"

	"github.com/gregwym/offbook/backend/internal/model"
)

func (b *relinkBank) listed() map[string]fields {
	b.Helper()
	var out struct{ Data []fields }
	b.call("GET", "/plaid/items", nil, 200, &out)
	items := map[string]fields{}
	for _, item := range out.Data {
		items[item["plaid_item_id"].(string)] = item
	}
	return items
}

// book lists the user's accounts with what they hold, and their entries.
func (b *relinkBank) book() []string {
	b.Helper()
	var lines []string
	b.ok(b.db.Raw(`
		SELECT concat_ws(' ', a.name, a.is_active, (SELECT string_agg(concat_ws(' ', s.symbol, p.quantity), ', ' ORDER BY s.symbol)
			FROM positions p JOIN assets s ON s.id = p.asset_id WHERE p.account_id = a.id))
		FROM accounts a WHERE a.user_id = @user AND a.deleted_at IS NULL
		UNION ALL SELECT concat_ws(' ', id, account_id, transaction_date, description, amount)
		FROM transactions WHERE user_id = @user AND source = 'plaid' AND deleted_at IS NULL
		ORDER BY 1`, map[string]any{"user": b.user.ID}).Scan(&lines).Error)
	return lines
}

func (b *relinkBank) stored(c *connection) model.PlaidItem {
	b.Helper()
	var item model.PlaidItem
	b.ok(b.db.Unscoped().Where("plaid_item_id = ?", c.id).Take(&item).Error)
	return item
}

// disconnectedHere is a connection from before Offbook told Plaid (#731): its
// row was only soft-deleted.
func (b *relinkBank) disconnectedHere(c *connection) {
	b.Helper()
	b.ok(b.db.Where("plaid_item_id = ?", c.id).Delete(&model.PlaidItem{}).Error)
}

func TestDisconnect(t *testing.T) {
	b := newRelinkBank(t)
	c := b.connect(firstConnection())
	path := "/plaid/items/" + c.id
	before := b.book()
	if len(before) != 10 { // three accounts, five bank entries, a trade and its cash
		t.Fatalf("the bank left %v", before)
	}

	for _, code := range []string{"INTERNAL_SERVER_ERROR", "INVALID_ACCESS_TOKEN"} {
		b.refuse = code
		var failed struct{ Error, Code string }
		b.call("DELETE", path, nil, 502, &failed)
		if failed.Code != "PLAID_UPSTREAM" || !strings.Contains(failed.Error, "Try again") || !strings.Contains(failed.Error, code) || strings.Contains(failed.Error, "private") {
			t.Errorf("%s said %+v", code, failed)
		}
		if item := b.stored(c); item.DeletedAt.Valid || len(item.AccessTokenEnc) == 0 || b.listed()[c.id]["status"] != "active" {
			t.Errorf("%s changed the connection: %+v", code, item)
		}
	}
	b.refuse = ""
	b.sync(c) // still works

	b.call("DELETE", path, nil, 204, nil)
	if item := b.stored(c); !c.gone || !item.DeletedAt.Valid || len(item.AccessTokenEnc) != 0 || len(b.listed()) != 0 {
		t.Errorf("removed at Plaid: %v, stored as %+v", c.gone, item)
	}
	same(t, "the book", b.book(), before)
	b.call("DELETE", path, nil, 204, nil) // a lost answer, asked again
	b.call("DELETE", "/plaid/items/unknown", nil, 404, nil)
}

// Plaid can have removed the connection while Offbook failed to record it.
func TestDisconnectWhenPlaidNoLongerHasIt(t *testing.T) {
	b := newRelinkBank(t)
	c := b.connect(firstConnection())
	c.gone = true
	b.call("DELETE", "/plaid/items/"+c.id, nil, 204, nil)
	if item := b.stored(c); !item.DeletedAt.Valid || len(item.AccessTokenEnc) != 0 {
		t.Errorf("stored as %+v", item)
	}
}

func TestFinishAnOldDisconnect(t *testing.T) {
	b := newRelinkBank(t)
	c := b.connect(firstConnection())
	b.ok(b.db.Model(&model.PlaidItem{}).Where("plaid_item_id = ?", c.id).Updates(fields{"last_sync_status": "reauth_required", "last_sync_error": "ITEM_LOGIN_REQUIRED"}).Error)
	b.disconnectedHere(c)
	before := b.stored(c).DeletedAt.Time
	path := "/plaid/items/" + c.id

	item := b.listed()[c.id]
	if item["status"] != "disconnected" || item["last_sync_status"] != "disconnected" || item["last_sync_error"] != nil {
		t.Errorf("listed as %v", item)
	}
	b.call("POST", path+"/sync", nil, 404, nil)

	other := newRelinkBank(t)
	other.connections[c.id] = c
	if len(other.listed()) != 0 {
		t.Error("another user sees the connection")
	}
	other.call("DELETE", path, nil, 404, nil)
	if c.gone {
		t.Fatal("another user ended the connection")
	}

	b.refuse = "INTERNAL_SERVER_ERROR"
	b.call("DELETE", path, nil, 502, nil)
	if len(b.listed()) != 1 {
		t.Error("a failed attempt hid the connection")
	}
	b.refuse = ""
	b.call("DELETE", path, nil, 204, nil)
	if after := b.stored(c); !c.gone || len(after.AccessTokenEnc) != 0 || !after.DeletedAt.Time.Equal(before) || len(b.listed()) != 0 {
		t.Errorf("removed at Plaid: %v, stored as %+v", c.gone, after)
	}
	if n := len(b.entries(checking)); n != 4 {
		t.Errorf("checking has %d entries", n)
	}
}

// A live connection wins over an old row for the same Item.
func TestOldRowOfALiveConnection(t *testing.T) {
	b := newRelinkBank(t)
	c := b.connect(firstConnection())
	b.disconnectedHere(c)
	b.call("POST", "/plaid/link/exchange", fields{"public_token": c.id}, 201, nil)
	if items := b.listed(); len(items) != 1 || items[c.id]["status"] != "active" {
		t.Fatalf("listed %v", items)
	}
	b.call("DELETE", "/plaid/items/"+c.id, nil, 204, nil)
	if len(b.listed()) != 0 {
		t.Error("the old row came back")
	}
}
