package household_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service"
)

type txListResponse struct {
	Data                []model.Transaction `json:"data"`
	Total               int64               `json:"total"`
	Limit               int                 `json:"limit"`
	Offset              int                 `json:"offset"`
	ReportsOnlyAccounts *int                `json:"reports_only_accounts"`
	SpendTotal          *string             `json:"spend_total"`
	SpendCurrency       *string             `json:"spend_currency"`
	SpendComplete       *bool               `json:"spend_complete"`
}

type tagListResponse struct {
	Data []struct {
		Name  string `json:"name"`
		Count int64  `json:"count"`
	} `json:"data"`
	Total int `json:"total"`
}

func (r txListResponse) ids() map[int64]bool {
	out := make(map[int64]bool, len(r.Data))
	for _, row := range r.Data {
		out[row.ID] = true
	}
	return out
}

func seedLedgerTxn(t *testing.T, a *app, acct *model.Account, cat *model.Category, merchant string, day time.Time, amount string, tags ...string) *model.Transaction {
	t.Helper()
	row := &model.Transaction{
		UserID: acct.UserID, AccountID: acct.ID, CategoryID: &cat.ID, MerchantName: &merchant,
		Description: &merchant, Kind: model.KindFlow, Source: "manual",
		Amount: decimal.RequireFromString(amount), TransactionDate: day, Tags: model.Tags(tags),
	}
	create(t, a.db, row)
	t.Cleanup(func() { a.db.Unscoped().Delete(&model.Transaction{}, row.ID) })
	return row
}

type ledgerFixture struct {
	a         *app
	ctx       int64 // owner id
	owner     int64
	partner   int64
	home      *model.Household
	dining    *model.Category
	groceries *model.Category
	accts     map[string]*model.Account
	txs       map[string]*model.Transaction
	day       time.Time
}

func newLedgerFixture(t *testing.T) *ledgerFixture {
	t.Helper()
	a := newApp(t)
	db := a.db
	owner, partner, outsider := seedUser(t, db, "tx-owner"), seedUser(t, db, "tx-partner"), seedUser(t, db, "tx-outsider")
	home := a.family(t, owner, partner)
	dining := seedCategory(t, db, "Dining")
	groceries := seedCategory(t, db, "Groceries")

	accts := map[string]*model.Account{
		"ownerFull":      seedAccount(t, db, owner, "Owner Full Checking"),
		"ownerReports":   seedAccount(t, db, owner, "Owner Reports Card"),
		"ownerPrivate":   seedAccount(t, db, owner, "SECRET Owner Private"),
		"partnerFull":    seedAccount(t, db, partner, "Partner Full Checking"),
		"partnerReports": seedAccount(t, db, partner, "Quiet Partner Vault"),
		"partnerPrivate": seedAccount(t, db, partner, "SECRET Partner Private"),
		"outsider":       seedAccount(t, db, outsider, "Outsider Account"),
	}
	a.share(t, accts["ownerFull"], model.VisibilityFullRead)
	a.share(t, accts["ownerReports"], model.VisibilityReportsOnly)
	a.share(t, accts["partnerFull"], model.VisibilityFullRead)
	a.share(t, accts["partnerReports"], model.VisibilityReportsOnly)

	day := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -30)
	txs := map[string]*model.Transaction{
		"ownerFull1":      seedLedgerTxn(t, a, accts["ownerFull"], dining, "Owner Full Cafe", day.AddDate(0, 0, 1), "-10", "trip", "home"),
		"ownerFull2":      seedLedgerTxn(t, a, accts["ownerFull"], groceries, "Owner Full Grocer", day.AddDate(0, 0, 2), "-20", "home"),
		"ownerReports1":   seedLedgerTxn(t, a, accts["ownerReports"], dining, "Owner Reports Lunch", day.AddDate(0, 0, 3), "-30", "ownreport"),
		"ownerReports2":   seedLedgerTxn(t, a, accts["ownerReports"], dining, "Owner Reports Shop", day.AddDate(0, 0, 4), "-40"),
		"ownerPrivate1":   seedLedgerTxn(t, a, accts["ownerPrivate"], dining, "SECRET Owner Private", day.AddDate(0, 0, 5), "-9999", "secretpriv"),
		"partnerFull1":    seedLedgerTxn(t, a, accts["partnerFull"], dining, "Partner Full Cafe", day.AddDate(0, 0, 6), "-50", "trip"),
		"partnerFull2":    seedLedgerTxn(t, a, accts["partnerFull"], groceries, "Partner Full Rent", day.AddDate(0, 0, 7), "-60"),
		"partnerReports1": seedLedgerTxn(t, a, accts["partnerReports"], dining, "QUIET Partner Reports", day.AddDate(0, 0, 8), "-7777", "quietreport"),
		"partnerPrivate1": seedLedgerTxn(t, a, accts["partnerPrivate"], dining, "SECRET Partner Private", day.AddDate(0, 0, 9), "-8888", "secretpartner"),
		"outsider1":       seedLedgerTxn(t, a, accts["outsider"], dining, "OUTSIDER Cafe", day.AddDate(0, 0, 10), "-6666", "outsider"),
	}
	return &ledgerFixture{a: a, ctx: owner, owner: owner, partner: partner, home: home, dining: dining, groceries: groceries, accts: accts, txs: txs, day: day}
}

func (f *ledgerFixture) list(t *testing.T, userID int64, query string) txListResponse {
	t.Helper()
	return f.listRaw(t, userID, query)
}

func (f *ledgerFixture) listRaw(t *testing.T, userID int64, query string) txListResponse {
	t.Helper()
	res := f.a.send(t, userID, http.MethodGet, "/transactions?scope=household"+query, "")
	if res.Code != http.StatusOK {
		t.Fatalf("GET /transactions?scope=household%s: HTTP %d %s", query, res.Code, res.Body)
	}
	var out txListResponse
	if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode /transactions%s: %v: %s", query, err, res.Body)
	}
	return out
}

func (f *ledgerFixture) listBody(t *testing.T, userID int64, query string) string {
	t.Helper()
	res := f.a.send(t, userID, http.MethodGet, "/transactions?scope=household"+query, "")
	if res.Code != http.StatusOK {
		t.Fatalf("GET /transactions?scope=household%s: HTTP %d %s", query, res.Code, res.Body)
	}
	return res.Body.String()
}

// TestHouseholdTransactions_ListsOnlyListedAccounts checks the sharing table
// on Transactions: own accounts (both levels) and family fully readable
// accounts are listed; family reports-only and everyone's private accounts are
// not, and every row names its account and owner.
func TestHouseholdTransactions_ListsOnlyListedAccounts(t *testing.T) {
	f := newLedgerFixture(t)

	owner := f.list(t, f.owner, "&limit=50")
	if owner.Total != 6 || len(owner.Data) != 6 {
		t.Fatalf("owner household total = %d rows=%d, want 6: %+v", owner.Total, len(owner.Data), owner.Data)
	}
	wantOwner := map[string]bool{"ownerFull1": true, "ownerFull2": true, "ownerReports1": true, "ownerReports2": true, "partnerFull1": true, "partnerFull2": true}
	gotOwner := map[string]bool{}
	for _, row := range owner.Data {
		for name, tx := range f.txs {
			if tx.ID == row.ID {
				gotOwner[name] = true
				if row.AccountID != tx.AccountID || row.UserID != tx.UserID {
					t.Errorf("row %s account/owner = %d/%d, want %d/%d", name, row.AccountID, row.UserID, tx.AccountID, tx.UserID)
				}
			}
		}
	}
	for name := range wantOwner {
		if !gotOwner[name] {
			t.Errorf("owner household is missing %s; got %v", name, gotOwner)
		}
	}
	if len(gotOwner) != len(wantOwner) {
		t.Errorf("owner household rows = %v, want %v", gotOwner, wantOwner)
	}
	if owner.ReportsOnlyAccounts == nil || *owner.ReportsOnlyAccounts != 1 {
		t.Errorf("owner reports_only_accounts = %v, want 1", owner.ReportsOnlyAccounts)
	}
	// Newest first.
	prev := f.txs["partnerFull2"].ID
	if owner.Data[0].ID != prev {
		t.Errorf("first row = %d, want newest partnerFull2 %d", owner.Data[0].ID, prev)
	}
	for i := 1; i < len(owner.Data); i++ {
		if owner.Data[i].TransactionDate.After(owner.Data[i-1].TransactionDate) {
			t.Errorf("rows not sorted newest first at %d", i)
		}
	}
	raw := f.listBody(t, f.owner, "&limit=50")
	for _, forbidden := range []string{"SECRET Owner Private", "SECRET Partner Private", "Quiet Partner Vault", "QUIET Partner Reports", "OUTSIDER Cafe", "9999", "7777", "8888", "6666"} {
		if strings.Contains(raw, forbidden) {
			t.Errorf("owner household response leaks %q: %s", forbidden, raw)
		}
	}

	partner := f.list(t, f.partner, "&limit=50")
	if partner.Total != 5 || len(partner.Data) != 5 {
		t.Fatalf("partner household total = %d rows=%d, want 5", partner.Total, len(partner.Data))
	}
	gotPartner := map[string]bool{}
	for _, row := range partner.Data {
		for name, tx := range f.txs {
			if tx.ID == row.ID {
				gotPartner[name] = true
			}
		}
	}
	wantPartner := map[string]bool{"ownerFull1": true, "ownerFull2": true, "partnerFull1": true, "partnerFull2": true, "partnerReports1": true}
	for name := range wantPartner {
		if !gotPartner[name] {
			t.Errorf("partner household is missing %s; got %v", name, gotPartner)
		}
	}
	if len(gotPartner) != len(wantPartner) {
		t.Errorf("partner household rows = %v, want %v", gotPartner, wantPartner)
	}
	if partner.ReportsOnlyAccounts == nil || *partner.ReportsOnlyAccounts != 1 {
		t.Errorf("partner reports_only_accounts = %v, want 1", partner.ReportsOnlyAccounts)
	}
	partnerRaw := f.listBody(t, f.partner, "&limit=50")
	for _, forbidden := range []string{"Owner Reports Lunch", "Owner Reports Shop", "SECRET", "9999", "8888", "6666"} {
		if strings.Contains(partnerRaw, forbidden) {
			t.Errorf("partner household response leaks %q: %s", forbidden, partnerRaw)
		}
	}
	// Partner's own reports-only account is still listed for them.
	if !strings.Contains(partnerRaw, "QUIET Partner Reports") {
		t.Errorf("partner household should list own reports-only rows: %s", partnerRaw)
	}

	// Old personal links stay personal: all own accounts, no partner rows.
	res := f.a.send(t, f.owner, http.MethodGet, "/transactions?limit=50", "")
	if res.Code != http.StatusOK {
		t.Fatalf("GET /transactions: HTTP %d %s", res.Code, res.Body)
	}
	var personal txListResponse
	if err := json.Unmarshal(res.Body.Bytes(), &personal); err != nil {
		t.Fatal(err)
	}
	if personal.Total != 5 {
		t.Errorf("personal total = %d, want 5 (own full, reports and private)", personal.Total)
	}
	if personal.ReportsOnlyAccounts != nil {
		t.Errorf("personal response should not carry reports_only_accounts: %v", *personal.ReportsOnlyAccounts)
	}
	for _, row := range personal.Data {
		if row.UserID != f.owner {
			t.Errorf("personal list contains other user's row %d (owner %d)", row.ID, row.UserID)
		}
	}
}

func TestHouseholdTransactions_FiltersPaginationTagsAndNoLeak(t *testing.T) {
	f := newLedgerFixture(t)

	// Search finds visible rows only and never a reports-only or private row.
	visible := f.list(t, f.owner, "&search=Cafe&limit=50")
	if visible.Total != 2 || !visible.ids()[f.txs["ownerFull1"].ID] || !visible.ids()[f.txs["partnerFull1"].ID] {
		t.Errorf("search Cafe = total %d ids %v", visible.Total, visible.ids())
	}
	for _, term := range []string{"QUIET", "Quiet Partner", "SECRET", "OUTSIDER"} {
		got := f.list(t, f.owner, "&search="+url.QueryEscape(term))
		if got.Total != 0 || len(got.Data) != 0 {
			t.Errorf("search %q found %d rows: %+v", term, got.Total, got.Data)
		}
		if got.ReportsOnlyAccounts == nil || *got.ReportsOnlyAccounts != 1 {
			t.Errorf("search %q reports_only_accounts = %v, want 1", term, got.ReportsOnlyAccounts)
		}
	}

	// Account filter: visible account returns its rows; reports-only, private
	// and unknown IDs all produce the exact same response.
	accountQuery := func(id int64) string {
		return fmt.Sprintf("&account_id=%d", id)
	}
	partnerFull := f.list(t, f.owner, accountQuery(f.accts["partnerFull"].ID)+"&limit=50")
	if partnerFull.Total != 2 || !partnerFull.ids()[f.txs["partnerFull1"].ID] || !partnerFull.ids()[f.txs["partnerFull2"].ID] {
		t.Errorf("partnerFull account filter = total %d ids %v", partnerFull.Total, partnerFull.ids())
	}
	ownerFull := f.list(t, f.owner, accountQuery(f.accts["ownerFull"].ID)+"&limit=50")
	if ownerFull.Total != 2 || !ownerFull.ids()[f.txs["ownerFull1"].ID] || !ownerFull.ids()[f.txs["ownerFull2"].ID] {
		t.Errorf("ownerFull account filter = total %d ids %v", ownerFull.Total, ownerFull.ids())
	}
	bodyReports := f.listBody(t, f.owner, accountQuery(f.accts["partnerReports"].ID))
	bodyPrivate := f.listBody(t, f.owner, accountQuery(f.accts["partnerPrivate"].ID))
	bodyOwnPrivate := f.listBody(t, f.owner, accountQuery(f.accts["ownerPrivate"].ID))
	bodyMissing := f.listBody(t, f.owner, accountQuery(987654321))
	for name, body := range map[string]string{"private": bodyPrivate, "own private": bodyOwnPrivate, "missing": bodyMissing} {
		if body != bodyReports {
			t.Errorf("account filter %s differs from reports-only:\n reports: %s\n %s: %s", name, bodyReports, name, body)
		}
	}
	for _, forbidden := range []string{"QUIET", "SECRET", "7777", "8888", "9999"} {
		if strings.Contains(bodyReports, forbidden) {
			t.Errorf("not-listed account response leaks %q: %s", forbidden, bodyReports)
		}
	}

	// Tag, category and date filters.
	byTag := f.list(t, f.owner, "&tag=trip&limit=50")
	if byTag.Total != 2 || !byTag.ids()[f.txs["ownerFull1"].ID] || !byTag.ids()[f.txs["partnerFull1"].ID] {
		t.Errorf("tag trip = total %d ids %v", byTag.Total, byTag.ids())
	}
	byCat := f.list(t, f.owner, fmt.Sprintf("&category_id=%d&limit=50", f.dining.ID))
	if byCat.Total != 4 {
		t.Errorf("dining total = %d, want 4: %v", byCat.Total, byCat.ids())
	}
	for name, tx := range f.txs {
		if name == "partnerReports1" || name == "ownerPrivate1" || name == "partnerPrivate1" || name == "outsider1" {
			if byCat.ids()[tx.ID] {
				t.Errorf("category filter leaked %s", name)
			}
		}
	}
	from := f.day.AddDate(0, 0, 1).Format("2006-01-02")
	to := f.day.AddDate(0, 0, 3).Format("2006-01-02")
	byDate := f.list(t, f.owner, "&from="+from+"&to="+to+"&limit=50")
	if byDate.Total != 3 || !byDate.ids()[f.txs["ownerFull1"].ID] || !byDate.ids()[f.txs["ownerFull2"].ID] || !byDate.ids()[f.txs["ownerReports1"].ID] {
		t.Errorf("date filter = total %d ids %v", byDate.Total, byDate.ids())
	}

	// Pagination works and total stays the filtered total.
	page1 := f.list(t, f.owner, "&limit=2&offset=0")
	page2 := f.list(t, f.owner, "&limit=2&offset=2")
	page3 := f.list(t, f.owner, "&limit=2&offset=4")
	page4 := f.list(t, f.owner, "&limit=2&offset=6")
	if page1.Total != 6 || page2.Total != 6 || page3.Total != 6 || page4.Total != 6 {
		t.Errorf("paged totals = %d %d %d %d, want 6", page1.Total, page2.Total, page3.Total, page4.Total)
	}
	if len(page1.Data) != 2 || len(page2.Data) != 2 || len(page3.Data) != 2 || len(page4.Data) != 0 {
		t.Errorf("paged lengths = %d %d %d %d", len(page1.Data), len(page2.Data), len(page3.Data), len(page4.Data))
	}
	seen := map[int64]bool{}
	for _, p := range []txListResponse{page1, page2, page3} {
		if p.ReportsOnlyAccounts == nil || *p.ReportsOnlyAccounts != 1 {
			t.Errorf("paged reports_only_accounts = %v, want 1", p.ReportsOnlyAccounts)
		}
		for _, row := range p.Data {
			if seen[row.ID] {
				t.Errorf("row %d repeated across pages", row.ID)
			}
			seen[row.ID] = true
		}
	}
	if len(seen) != 6 {
		t.Errorf("paged rows union = %d, want 6", len(seen))
	}

	// Tags list only listed accounts and counts only their rows.
	tagsRes := f.a.send(t, f.owner, http.MethodGet, "/transactions/tags?scope=household", "")
	if tagsRes.Code != http.StatusOK {
		t.Fatalf("GET /transactions/tags?scope=household: HTTP %d %s", tagsRes.Code, tagsRes.Body)
	}
	var tags tagListResponse
	if err := json.Unmarshal(tagsRes.Body.Bytes(), &tags); err != nil {
		t.Fatal(err)
	}
	gotTags := map[string]int64{}
	for _, tag := range tags.Data {
		gotTags[tag.Name] = tag.Count
	}
	wantTags := map[string]int64{"home": 2, "trip": 2, "ownreport": 1}
	if fmt.Sprint(gotTags) != fmt.Sprint(wantTags) {
		t.Errorf("owner household tags = %v, want %v", gotTags, wantTags)
	}
	for _, forbidden := range []string{"quietreport", "secretpriv", "secretpartner", "outsider"} {
		if strings.Contains(tagsRes.Body.String(), forbidden) {
			t.Errorf("tags response leaks %q: %s", forbidden, tagsRes.Body)
		}
	}
	partnerTags := f.a.send(t, f.partner, http.MethodGet, "/transactions/tags?scope=household", "")
	var ptags tagListResponse
	if err := json.Unmarshal(partnerTags.Body.Bytes(), &ptags); err != nil {
		t.Fatal(err)
	}
	gotPTags := map[string]int64{}
	for _, tag := range ptags.Data {
		gotPTags[tag.Name] = tag.Count
	}
	wantPTags := map[string]int64{"home": 2, "trip": 2, "quietreport": 1}
	if fmt.Sprint(gotPTags) != fmt.Sprint(wantPTags) {
		t.Errorf("partner household tags = %v, want %v", gotPTags, wantPTags)
	}
	if strings.Contains(partnerTags.Body.String(), "ownreport") {
		t.Errorf("partner tags leak owner reports-only tag: %s", partnerTags.Body)
	}
	// Personal tags still cover all own accounts.
	personalTags := f.a.send(t, f.owner, http.MethodGet, "/transactions/tags", "")
	var personal tagListResponse
	if err := json.Unmarshal(personalTags.Body.Bytes(), &personal); err != nil {
		t.Fatal(err)
	}
	gotPersonal := map[string]int64{}
	for _, tag := range personal.Data {
		gotPersonal[tag.Name] = tag.Count
	}
	if gotPersonal["secretpriv"] != 1 || gotPersonal["ownreport"] != 1 || gotPersonal["home"] != 2 {
		t.Errorf("personal tags = %v", gotPersonal)
	}

	// Spending lens total counts exactly the listed rows' spending.
	spend := f.list(t, f.owner, "&spending=true&limit=50")
	if spend.SpendTotal == nil {
		t.Fatalf("spending list missing spend_total")
	}
	// Visible expenses: ownerFull1 -10 + ownerFull2 -20 + ownerReports1 -30 +
	// ownerReports2 -40 + partnerFull1 -50 + partnerFull2 -60 = 210. Any
	// reports-only or private row added here would change the figure.
	if got, want := decimal.RequireFromString(*spend.SpendTotal), decimal.RequireFromString("210"); !got.Equal(want) {
		t.Errorf("spending spend_total = %s, want %s (visible accounts only)", got, want)
	}
	if spend.Total != 6 {
		t.Errorf("spending list total = %d, want 6", spend.Total)
	}
	rawSpend := f.listBody(t, f.owner, "&spending=true&limit=50")
	for _, forbidden := range []string{"QUIET", "SECRET", "7777", "8888", "9999"} {
		if strings.Contains(rawSpend, forbidden) {
			t.Errorf("spending list leaks %q: %s", forbidden, rawSpend)
		}
	}
}

func TestHouseholdTransactions_TransferVisibleSideDoesNotLeakHiddenAccount(t *testing.T) {
	a := newApp(t)
	db := a.db
	owner, partner := seedUser(t, db, "xfer-owner"), seedUser(t, db, "xfer-partner")
	a.family(t, owner, partner)
	visible := seedAccount(t, db, owner, "Visible Checking")
	quiet := seedAccount(t, db, partner, "Quiet Vault")
	a.share(t, visible, model.VisibilityFullRead)
	a.share(t, quiet, model.VisibilityReportsOnly)
	var transfer model.Category
	if err := db.Where("slug = ? AND deleted_at IS NULL", "transfer").First(&transfer).Error; err != nil {
		t.Fatalf("transfer category: %v", err)
	}
	day := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -3)
	fullSide := &model.Transaction{UserID: owner, AccountID: visible.ID, CategoryID: &transfer.ID, Kind: model.KindFlow, Source: "manual",
		Amount: decimal.RequireFromString("-100"), Description: new("Move to savings"), TransactionDate: day}
	quietSide := &model.Transaction{UserID: partner, AccountID: quiet.ID, CategoryID: &transfer.ID, Kind: model.KindFlow, Source: "manual",
		Amount: decimal.RequireFromString("100"), Description: new("Move from checking"), TransactionDate: day}
	create(t, db, fullSide)
	create(t, db, quietSide)
	if err := db.Model(fullSide).Update("transfer_pair_id", quietSide.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(quietSide).Update("transfer_pair_id", fullSide.ID).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Unscoped().Where("id IN ?", []int64{fullSide.ID, quietSide.ID}).Delete(&model.Transaction{})
	})

	res := a.send(t, owner, http.MethodGet, "/transactions?scope=household&limit=50", "")
	if res.Code != http.StatusOK {
		t.Fatalf("household list: HTTP %d %s", res.Code, res.Body)
	}
	var out txListResponse
	if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Total != 1 || len(out.Data) != 1 || out.Data[0].ID != fullSide.ID || out.Data[0].AccountID != visible.ID || out.Data[0].UserID != owner {
		t.Fatalf("visible transfer side = total %d rows %+v", out.Total, out.Data)
	}
	body := res.Body.String()
	for _, forbidden := range []string{quiet.Name, fmt.Sprintf(`"account_id":%d`, quiet.ID), fmt.Sprintf(`"user_id":%d`, partner), "Move from checking", "Quiet Vault"} {
		if strings.Contains(body, forbidden) {
			t.Errorf("visible transfer leaks hidden side %q: %s", forbidden, body)
		}
	}
}

func TestHouseholdTransactions_ChangesTakeEffectOnNextRead(t *testing.T) {
	a := newApp(t)
	db := a.db
	ctx := t.Context()
	owner, partner := seedUser(t, db, "chg-owner"), seedUser(t, db, "chg-partner")
	home := a.family(t, owner, partner)
	cat := seedCategory(t, db, "Dining")
	ownerAcct := seedAccount(t, db, owner, "Owner Shared")
	partnerAcct := seedAccount(t, db, partner, "Partner Card")
	a.share(t, ownerAcct, model.VisibilityFullRead)
	a.share(t, partnerAcct, model.VisibilityFullRead)
	day := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -5)
	ownerTx := seedLedgerTxn(t, a, ownerAcct, cat, "Owner Visible", day, "-10")
	partnerTx1 := seedLedgerTxn(t, a, partnerAcct, cat, "Partner Visible One", day.AddDate(0, 0, 1), "-20")
	partnerTx2 := seedLedgerTxn(t, a, partnerAcct, cat, "Partner Visible Two", day.AddDate(0, 0, 2), "-30")

	list := func() txListResponse {
		t.Helper()
		res := a.send(t, owner, http.MethodGet, "/transactions?scope=household&limit=2", "")
		if res.Code != http.StatusOK {
			t.Fatalf("household list: HTTP %d %s", res.Code, res.Body)
		}
		var out txListResponse
		if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	before := list()
	if before.Total != 3 || before.Data[0].ID != partnerTx2.ID || *before.ReportsOnlyAccounts != 0 {
		t.Fatalf("before change = total %d first %d reports_only %v", before.Total, before.Data[0].ID, before.ReportsOnlyAccounts)
	}

	if _, err := a.households.SetShare(ctx, partner, partnerAcct.ID, home.ID, model.VisibilityReportsOnly); err != nil {
		t.Fatal(err)
	}
	after := list()
	raw := a.send(t, owner, http.MethodGet, "/transactions?scope=household&limit=2", "").Body.String()
	if after.Total != 1 || len(after.Data) != 1 || after.Data[0].ID != ownerTx.ID {
		t.Errorf("after reports_only = total %d rows %+v, want only owner tx %d", after.Total, after.Data, ownerTx.ID)
	}
	if after.ReportsOnlyAccounts == nil || *after.ReportsOnlyAccounts != 1 {
		t.Errorf("after reports_only reports_only_accounts = %v, want 1", after.ReportsOnlyAccounts)
	}
	for _, forbidden := range []string{"Partner Visible", "-20", "-30"} {
		if strings.Contains(raw, forbidden) {
			t.Errorf("next read after lowering visibility leaks %q: %s", forbidden, raw)
		}
	}
	// Changing a filter also reflects the new level.
	filtered := a.send(t, owner, http.MethodGet, "/transactions?scope=household&account_id="+fmt.Sprint(partnerAcct.ID), "")
	if !strings.Contains(filtered.Body.String(), `"total":0`) {
		t.Errorf("filter after reports_only still finds rows: %s", filtered.Body)
	}

	// Private removes it entirely and the reports-only note goes away.
	if _, err := a.households.SetShare(ctx, partner, partnerAcct.ID, home.ID, model.VisibilityPrivate); err != nil {
		t.Fatal(err)
	}
	priv := list()
	if priv.Total != 1 || *priv.ReportsOnlyAccounts != 0 {
		t.Errorf("after private = total %d reports_only %v, want 1 / 0", priv.Total, *priv.ReportsOnlyAccounts)
	}

	// Share again, then hide: the hidden account disappears too.
	if _, err := a.households.SetShare(ctx, partner, partnerAcct.ID, home.ID, model.VisibilityFullRead); err != nil {
		t.Fatal(err)
	}
	if got := list(); got.Total != 3 {
		t.Fatalf("reshared total = %d, want 3", got.Total)
	}
	if err := db.Model(&model.Account{}).Where("id = ?", partnerAcct.ID).Update("is_active", false).Error; err != nil {
		t.Fatal(err)
	}
	hidden := list()
	if hidden.Total != 1 || *hidden.ReportsOnlyAccounts != 0 {
		t.Errorf("after hide = total %d reports_only %v, want 1 / 0", hidden.Total, *hidden.ReportsOnlyAccounts)
	}
	if err := db.Model(&model.Account{}).Where("id = ?", partnerAcct.ID).Update("is_active", true).Error; err != nil {
		t.Fatal(err)
	}

	// Leaving the household removes their transactions on the next read.
	if got := list(); got.Total != 3 {
		t.Fatalf("unhidden total = %d, want 3", got.Total)
	}
	if err := a.households.Leave(ctx, partner, home.ID); err != nil {
		t.Fatal(err)
	}
	left := list()
	if left.Total != 1 || left.Data[0].ID != ownerTx.ID {
		t.Errorf("after partner leaves = total %d rows %+v", left.Total, left.Data)
	}
	_ = partnerTx1
}

func TestHouseholdTransactions_WritePermissionsAndViewOnlyMember(t *testing.T) {
	a := newApp(t)
	db := a.db
	owner, partner, viewer := seedUser(t, db, "wr-owner"), seedUser(t, db, "wr-partner"), seedUser(t, db, "wr-viewer")
	a.family(t, owner, partner)
	a.join(t, owner, viewer, model.RoleViewOnly)
	cat := seedCategory(t, db, "Dining")
	ownerAcct := seedAccount(t, db, owner, "Owner Full")
	partnerAcct := seedAccount(t, db, partner, "Partner Full")
	viewerAcct := seedAccount(t, db, viewer, "Viewer Own")
	a.share(t, ownerAcct, model.VisibilityFullRead)
	a.share(t, partnerAcct, model.VisibilityFullRead)
	a.share(t, viewerAcct, model.VisibilityReportsOnly)
	day := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -4)
	ownerTx := seedLedgerTxn(t, a, ownerAcct, cat, "Owner Row", day, "-10")
	partnerTx := seedLedgerTxn(t, a, partnerAcct, cat, "Partner Row", day.AddDate(0, 0, 1), "-20")
	viewerTx := seedLedgerTxn(t, a, viewerAcct, cat, "Viewer Row", day.AddDate(0, 0, 2), "-30")

	// The view-only member sees the household ledger, including own row.
	res := a.send(t, viewer, http.MethodGet, "/transactions?scope=household&limit=50", "")
	if res.Code != http.StatusOK {
		t.Fatalf("viewer household list: HTTP %d %s", res.Code, res.Body)
	}
	var listed txListResponse
	if err := json.Unmarshal(res.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	if listed.Total != 3 || !listed.ids()[ownerTx.ID] || !listed.ids()[partnerTx.ID] || !listed.ids()[viewerTx.ID] {
		t.Fatalf("viewer household rows = total %d ids %v", listed.Total, listed.ids())
	}
	if listed.ReportsOnlyAccounts == nil || *listed.ReportsOnlyAccounts != 0 {
		t.Errorf("viewer reports_only_accounts = %v, want 0 (nobody else has a reports-only account)", listed.ReportsOnlyAccounts)
	}

	// Own row can be edited.
	patchOwn := a.send(t, viewer, http.MethodPatch, fmt.Sprintf("/transactions/%d", viewerTx.ID), `{"description":"Viewer Edited"}`)
	if patchOwn.Code != http.StatusOK {
		t.Errorf("viewer edit own row: HTTP %d %s", patchOwn.Code, patchOwn.Body)
	}
	// Family rows cannot be edited, deleted, split or bulk-edited with their IDs.
	patchFamily := a.send(t, viewer, http.MethodPatch, fmt.Sprintf("/transactions/%d", partnerTx.ID), `{"description":"Hacked"}`)
	if patchFamily.Code != http.StatusNotFound {
		t.Errorf("viewer edit family row: HTTP %d %s, want 404", patchFamily.Code, patchFamily.Body)
	}
	deleteFamily := a.send(t, viewer, http.MethodDelete, fmt.Sprintf("/transactions/%d", partnerTx.ID), "")
	if deleteFamily.Code != http.StatusNotFound {
		t.Errorf("viewer delete family row: HTTP %d %s, want 404", deleteFamily.Code, deleteFamily.Body)
	}
	splitFamily := a.send(t, viewer, http.MethodPut, fmt.Sprintf("/transactions/%d/splits", partnerTx.ID), fmt.Sprintf(`{"splits":[{"category_id":%d,"amount":"-20"}]}`, cat.ID))
	if splitFamily.Code != http.StatusNotFound {
		t.Errorf("viewer split family row: HTTP %d %s, want 404", splitFamily.Code, splitFamily.Body)
	}
	bulkFamily := a.send(t, viewer, http.MethodPost, "/transactions/bulk-edit", fmt.Sprintf(`{"ids":[%d],"hidden":true}`, partnerTx.ID))
	if bulkFamily.Code == http.StatusOK && strings.Contains(bulkFamily.Body.String(), fmt.Sprintf(`"id":%d`, partnerTx.ID)) {
		t.Errorf("bulk edit matched family row: %s", bulkFamily.Body)
	}
	var unchanged model.Transaction
	if err := db.First(&unchanged, partnerTx.ID).Error; err != nil {
		t.Fatal(err)
	}
	if unchanged.Description == nil || *unchanged.Description != "Partner Row" || unchanged.HiddenAt != nil {
		t.Errorf("family row changed: %+v", unchanged)
	}
	// Owner can edit their own row too.
	patchFamilyOwner := a.send(t, viewer, http.MethodPatch, fmt.Sprintf("/transactions/%d", ownerTx.ID), `{"description":"Hacked"}`)
	if patchFamilyOwner.Code != http.StatusNotFound {
		t.Errorf("viewer edit owner row: HTTP %d %s, want 404", patchFamilyOwner.Code, patchFamilyOwner.Body)
	}
}

func TestHouseholdTransactions_OtherEntryPointsUnchanged(t *testing.T) {
	f := newLedgerFixture(t)

	accountsBody := func(user int64) string {
		t.Helper()
		res := f.a.send(t, user, http.MethodGet, "/dashboard/accounts?scope=household", "")
		if res.Code != http.StatusOK {
			t.Fatalf("GET /dashboard/accounts: HTTP %d %s", res.Code, res.Body)
		}
		return res.Body.String()
	}
	accountTotals := func(user int64) map[int64]string {
		t.Helper()
		res := f.a.send(t, user, http.MethodGet, "/dashboard/accounts?scope=household", "")
		if res.Code != http.StatusOK {
			t.Fatalf("GET /dashboard/accounts: HTTP %d %s", res.Code, res.Body)
		}
		var out struct {
			Data []service.AccountBalance `json:"data"`
		}
		if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		got := map[int64]string{}
		for _, row := range out.Data {
			got[row.AccountID] = row.Balance + "|" + row.Name + "|" + fmt.Sprint(row.OwnerUserID)
		}
		return got
	}
	ownerAccounts, partnerAccounts := accountsBody(f.owner), accountsBody(f.partner)
	if fmt.Sprint(accountTotals(f.owner)) != fmt.Sprint(accountTotals(f.partner)) {
		t.Errorf("members see different household account totals:\nowner: %v\npartner: %v", accountTotals(f.owner), accountTotals(f.partner))
	}
	if len(accountTotals(f.owner)) != 4 {
		t.Errorf("household accounts count = %d, want 4", len(accountTotals(f.owner)))
	}
	if strings.Contains(ownerAccounts, "SECRET") || strings.Contains(ownerAccounts, "Outsider") {
		t.Errorf("household accounts leaks private accounts: %s", ownerAccounts)
	}

	summary := func(user int64) string {
		t.Helper()
		res := f.a.send(t, user, http.MethodGet, "/dashboard/summary?scope=household", "")
		if res.Code != http.StatusOK {
			t.Fatalf("GET /dashboard/summary: HTTP %d %s", res.Code, res.Body)
		}
		return res.Body.String()
	}
	ownerSummary, partnerSummary := summary(f.owner), summary(f.partner)
	if ownerSummary != partnerSummary {
		t.Errorf("members see different household summaries:\nowner: %s\npartner: %s", ownerSummary, partnerSummary)
	}
	personal := func() string {
		t.Helper()
		res := f.a.send(t, f.owner, http.MethodGet, "/transactions?limit=50", "")
		if res.Code != http.StatusOK {
			t.Fatalf("GET personal /transactions: HTTP %d %s", res.Code, res.Body)
		}
		return res.Body.String()
	}
	personalBefore := personal()
	// Call the new household read; other reads must stay the same.
	_ = f.listBody(t, f.owner, "&limit=50")
	if got := summary(f.owner); got != ownerSummary {
		t.Errorf("household summary changed after reading household transactions:\nbefore: %s\nafter: %s", ownerSummary, got)
	}
	if got := accountsBody(f.owner); got != ownerAccounts {
		t.Errorf("household accounts changed after reading household transactions")
	}
	_ = partnerAccounts
	if got := personal(); got != personalBefore {
		t.Errorf("personal transactions changed after household read:\nbefore: %s\nafter: %s", personalBefore, got)
	}
}

// TestHouseholdTransactions_SpendTotalFollowsVisibilityChange checks that a
// lowering share removes that account's spending from the household total on
// the next read, while the owner's personal spending total stays the same.
func TestHouseholdTransactions_SpendTotalFollowsVisibilityChange(t *testing.T) {
	f := newLedgerFixture(t)
	ctx := t.Context()

	before := f.list(t, f.owner, "&spending=true&limit=50")
	if before.SpendTotal == nil {
		t.Fatalf("household spending missing spend_total")
	}
	if got, want := decimal.RequireFromString(*before.SpendTotal), decimal.RequireFromString("210"); !got.Equal(want) {
		t.Fatalf("before change spend_total = %s, want 210", got)
	}

	personalBefore := f.a.send(t, f.partner, http.MethodGet, "/transactions?spending=true&limit=50", "")
	if personalBefore.Code != http.StatusOK {
		t.Fatalf("partner personal spending: HTTP %d %s", personalBefore.Code, personalBefore.Body)
	}
	var personal txListResponse
	if err := json.Unmarshal(personalBefore.Body.Bytes(), &personal); err != nil {
		t.Fatal(err)
	}
	if personal.SpendTotal == nil || !decimal.RequireFromString(*personal.SpendTotal).Equal(decimal.RequireFromString("16775")) {
		t.Fatalf("partner personal spend_total = %v, want 16775", personal.SpendTotal)
	}

	if _, err := f.a.households.SetShare(ctx, f.partner, f.accts["partnerFull"].ID, f.home.ID, model.VisibilityReportsOnly); err != nil {
		t.Fatal(err)
	}
	after := f.list(t, f.owner, "&spending=true&limit=50")
	if after.SpendTotal == nil {
		t.Fatalf("after change spending missing spend_total")
	}
	// partnerFull's -50 and -60 drop out: 10+20+30+40 = 100.
	if got, want := decimal.RequireFromString(*after.SpendTotal), decimal.RequireFromString("100"); !got.Equal(want) {
		t.Errorf("after lowering share spend_total = %s, want 100", got)
	}
	if after.Total != 4 {
		t.Errorf("after lowering share spending total = %d, want 4", after.Total)
	}
	if after.ReportsOnlyAccounts == nil || *after.ReportsOnlyAccounts != 2 {
		t.Errorf("after lowering share reports_only_accounts = %v, want 2", after.ReportsOnlyAccounts)
	}

	personalAfter := f.a.send(t, f.partner, http.MethodGet, "/transactions?spending=true&limit=50", "")
	if personalAfter.Code != http.StatusOK {
		t.Fatalf("partner personal spending after change: HTTP %d %s", personalAfter.Code, personalAfter.Body)
	}
	var personal2 txListResponse
	if err := json.Unmarshal(personalAfter.Body.Bytes(), &personal2); err != nil {
		t.Fatal(err)
	}
	if personal2.SpendTotal == nil || !decimal.RequireFromString(*personal2.SpendTotal).Equal(decimal.RequireFromString("16775")) {
		t.Errorf("personal spend_total after lowering share = %v, want unchanged 16775", personal2.SpendTotal)
	}
}
