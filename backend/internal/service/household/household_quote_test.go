package household_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/gregwym/offbook/backend/internal/handler"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/auth"
	"github.com/gregwym/offbook/backend/internal/service/household"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

func TestHouseholdDashboard_MemberCurrency(t *testing.T) {
	ctx := context.Background()
	agg, db := newAggregator(t)
	owner, member := seedUser(t, db, "usd-owner"), seedUser(t, db, "jpy-member")
	family := seedHouseholdRow(t, db, owner, "Two currencies", 30)
	addMember(t, db, family.ID, owner, model.RoleOwner, nil)
	addMember(t, db, family.ID, member, model.RoleContributor, nil)
	usd := testutil.LookupUSDAssetID(t, db)
	var jpy model.Asset
	if err := db.Where("symbol = ? AND kind = ?", "JPY", model.AssetKindFiat).First(&jpy).Error; err != nil {
		t.Fatal(err)
	}
	setCurrency := func(user, asset int64) {
		t.Helper()
		if err := db.Model(&model.User{}).Where("id = ?", user).Update("primary_currency_asset_id", asset).Error; err != nil {
			t.Fatal(err)
		}
	}
	setCurrency(member, jpy.ID)
	dollars, yen := seedAccount(t, db, owner, "Dollar account"), seedAccount(t, db, member, "Yen account")
	setShare(t, db, dollars.ID, family.ID, model.VisibilityBalanceOnly)
	setShare(t, db, yen.ID, family.ID, model.VisibilityBalanceOnly)
	upsertPosition(t, db, owner, dollars.ID, usd, "100")
	upsertPosition(t, db, member, yen.ID, jpy.ID, "1000")
	private := seedAccount(t, db, member, "Private")
	upsertPosition(t, db, member, private.ID, usd, "9000")
	router := gin.New()
	handler.NewHouseholdAggregatorHandler(agg, repository.NewHouseholdMemberRepository(db)).Register(router.Group("/api/v1"))

	check := func(reader int64, total, currency, memberValue string, complete bool) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/h/dashboard", nil)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req.WithContext(auth.WithUser(ctx, reader)))
		var resp struct{ Data household.HouseholdDashboard }
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil || w.Code != http.StatusOK {
			t.Fatalf("dashboard: status %d, %v", w.Code, err)
		}
		d := resp.Data
		if d.NetWorth != total || d.NetWorthCurrency != currency || d.NetWorthComplete != complete || d.AccountCount != 2 {
			t.Fatalf("dashboard: %+v", d)
		}
		if len(d.Members) != 2 || d.Members[1].UserID != member || d.Members[1].NetWorthContribution != memberValue {
			t.Fatalf("members: %+v", d.Members)
		}
		if !complete && (len(d.NetWorthUnpriced) != 1 || d.NetWorthUnpriced[0].Symbol != "JPY" || d.NetWorthUnpriced[0].Quote != currency) {
			t.Fatalf("missing price: %+v", d.NetWorthUnpriced)
		}
		alloc, err := agg.Allocation(ctx, family.ID)
		if err != nil || len(alloc) != 1 || alloc[0].Value != total || alloc[0].Complete != complete {
			t.Fatalf("allocation: %+v, %v", alloc, err)
		}
		t.Logf("reader %d: dashboard and allocation = %s %s, complete=%t; contributor = %s %s", reader, total, currency, complete, memberValue, currency)
	}
	now := time.Date(2001, 1, 15, 12, 0, 0, 0, time.UTC)
	agg.SetClock(func() time.Time { return now })
	check(member, "100", "USD", "0", false)
	insertPrice(t, db, jpy.ID, usd, "0.02", now.Add(-30*24*time.Hour))
	insertPrice(t, db, jpy.ID, usd, "0.03", now.Add(24*time.Hour))
	check(member, "100", "USD", "0", false)
	insertPrice(t, db, jpy.ID, usd, "0.01", now.Add(-time.Minute))
	check(owner, "110", "USD", "10", true)
	check(member, "110", "USD", "10", true)

	setCurrency(owner, jpy.ID)
	insertPrice(t, db, usd, jpy.ID, "100", now.Add(-time.Minute))
	check(member, "11000", "JPY", "1000", true)
}
