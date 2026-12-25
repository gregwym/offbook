package household_test

import (
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/household"
)

func wantErr(t *testing.T, what string, got, want error) {
	t.Helper()
	if !errors.Is(got, want) {
		t.Errorf("%s: got %v, want %v", what, got, want)
	}
}

func TestInvite(t *testing.T) {
	a, ctx := newApp(t), t.Context()
	owner, guest, late := seedUser(t, a.db, "owner"), seedUser(t, a.db, "guest"), seedUser(t, a.db, "late")
	home := a.family(t, owner)

	invite, err := a.households.CreateInvite(ctx, owner, "")
	if err != nil {
		t.Fatal(err)
	}
	if invite.Invite.TokenHash == invite.Token {
		t.Error("the raw token is stored")
	}
	if err := a.households.ValidateInvite(ctx, invite.Token); err != nil {
		t.Fatal(err)
	}
	joined, err := a.households.AcceptInvite(ctx, guest, invite.Token)
	if err != nil || joined.Household.ID != home.ID || joined.Member.Role != model.RoleContributor {
		t.Fatalf("accept: %+v, %v", joined, err)
	}
	user, err := repository.NewUserRepository(a.db).GetByID(ctx, guest)
	if err != nil || user.LastScope != model.ScopeHousehold {
		t.Errorf("a new member should land in the household: %+v, %v", user, err)
	}
	// The same person can open the link again; nobody else can.
	if again, err := a.households.AcceptInvite(ctx, guest, invite.Token); err != nil || again.Member.ID != joined.Member.ID {
		t.Errorf("open the link again: %+v, %v", again, err)
	}
	_, err = a.households.AcceptInvite(ctx, late, invite.Token)
	wantErr(t, "used invite", err, household.ErrInviteAlreadyAccepted)
	wantErr(t, "validate used invite", a.households.ValidateInvite(ctx, invite.Token), household.ErrInviteAlreadyAccepted)
	wantErr(t, "unknown invite", a.households.ValidateInvite(ctx, "nope"), household.ErrInviteNotFound)

	// One household per person.
	_, err = a.households.Create(ctx, guest, "Second")
	wantErr(t, "second household", err, household.ErrAlreadyMember)
	a.family(t, late)
	theirs, err := a.households.CreateInvite(ctx, late, model.RoleViewOnly)
	if err != nil {
		t.Fatal(err)
	}
	_, err = a.households.AcceptInvite(ctx, guest, theirs.Token)
	wantErr(t, "join a second household", err, household.ErrAlreadyMember)
	if err := a.households.ValidateInvite(ctx, theirs.Token); err != nil {
		t.Errorf("a refused join must not use the invite: %v", err)
	}
	a.households.SetClock(func() time.Time { return time.Now().Add(household.InviteTTL + time.Minute) })
	wantErr(t, "old invite", a.households.ValidateInvite(ctx, theirs.Token), household.ErrInviteExpired)
}

// The page tells people apart who opened a used, an old or a broken link.
func TestAcceptInviteAnswers(t *testing.T) {
	a := newApp(t)
	owner, guest, late := seedUser(t, a.db, "owner"), seedUser(t, a.db, "guest"), seedUser(t, a.db, "late")
	a.family(t, owner)
	invite, err := a.households.CreateInvite(t.Context(), owner, "")
	if err != nil {
		t.Fatal(err)
	}
	link := fmt.Sprintf(`{"token":%q}`, invite.Token)
	for _, tc := range []struct {
		what, path, body string
		user             int64
		status           int
		says             string
	}{
		{"no token", "/invites/accept", `{}`, guest, http.StatusBadRequest, "INVALID_REQUEST"},
		{"a broken link", "/invites/accept", `{"token":"nope"}`, guest, http.StatusNotFound, "INVITE_NOT_FOUND"},
		{"already in a household", "/invites/accept", link, owner, http.StatusConflict, "ALREADY_MEMBER"},
		{"the token in the path", "/invites/" + invite.Token + "/accept", "", guest, http.StatusNotFound, ""},
		{"the invited person", "/invites/accept", link, guest, http.StatusOK, `"role":"contributor"`},
		{"someone after them", "/invites/accept", link, late, http.StatusConflict, "INVITE_ACCEPTED"},
	} {
		res := a.send(t, tc.user, http.MethodPost, tc.path, tc.body)
		if res.Code != tc.status || !strings.Contains(res.Body.String(), tc.says) {
			t.Errorf("%s: HTTP %d %s", tc.what, res.Code, res.Body)
		}
	}
}

func TestOnlyTheOwnerManagesTheHousehold(t *testing.T) {
	a, ctx := newApp(t), t.Context()
	owner, partner, outsider := seedUser(t, a.db, "owner"), seedUser(t, a.db, "partner"), seedUser(t, a.db, "outsider")
	home := a.family(t, owner, partner).ID
	svc := a.households

	manage := func(userID int64) map[string]error {
		_, rename := svc.Rename(ctx, userID, "Ours")
		_, invite := svc.CreateInvite(ctx, userID, "")
		_, role := svc.UpdateMemberRole(ctx, userID, outsider, model.RoleViewOnly)
		return map[string]error{
			"rename": rename, "invite": invite, "role": role,
			"remove":   svc.RemoveMember(ctx, userID, outsider),
			"transfer": svc.TransferOwner(ctx, userID, outsider),
		}
	}
	for what, err := range manage(partner) {
		wantErr(t, "contributor "+what, err, household.ErrForbidden)
	}
	for what, err := range manage(outsider) {
		wantErr(t, "outsider "+what, err, service.ErrNoHousehold)
	}
	neighbor := seedUser(t, a.db, "neighbor")
	a.family(t, neighbor)
	_, err := svc.UpdateMemberRole(ctx, owner, neighbor, model.RoleViewOnly)
	for what, err := range map[string]error{"role": err, "remove": svc.RemoveMember(ctx, owner, neighbor), "transfer": svc.TransferOwner(ctx, owner, neighbor)} {
		wantErr(t, "another household's member: "+what, err, household.ErrMemberNotFound)
	}
	wantErr(t, "contributor dissolve", svc.Dissolve(ctx, partner, home), household.ErrForbidden)
	_, err = svc.Get(ctx, outsider)
	wantErr(t, "outsider reads the household", err, service.ErrNoHousehold)

	_, err = svc.UpdateMemberRole(ctx, owner, partner, model.RoleOwner)
	wantErr(t, "second owner", err, household.ErrCannotPromoteToOwner)
	_, err = svc.UpdateMemberRole(ctx, owner, partner, "boss")
	wantErr(t, "unknown role", err, household.ErrInvalidRole)
	_, err = svc.UpdateMemberRole(ctx, owner, owner, model.RoleViewOnly)
	wantErr(t, "own role", err, household.ErrCannotModifySelf)
	wantErr(t, "remove oneself", svc.RemoveMember(ctx, owner, owner), household.ErrCannotModifySelf)
	wantErr(t, "transfer to a stranger", svc.TransferOwner(ctx, owner, outsider), household.ErrMemberNotFound)
	wantErr(t, "owner leaves", svc.Leave(ctx, owner, home), household.ErrLastOwner)

	if m, err := svc.UpdateMemberRole(ctx, owner, partner, model.RoleViewOnly); err != nil || m.Role != model.RoleViewOnly {
		t.Fatalf("change role: %+v, %v", m, err)
	}
	if err := svc.TransferOwner(ctx, owner, partner); err != nil {
		t.Fatal(err)
	}
	detail, err := svc.Get(ctx, partner)
	if err != nil || detail.Role != model.RoleOwner || len(detail.Members) != 2 ||
		detail.Members[0].UserID != partner || detail.Members[1].Role != model.RoleContributor {
		t.Fatalf("after transfer: %+v, %v", detail, err)
	}
	// The former owner may leave now.
	if err := svc.Leave(ctx, owner, home); err != nil {
		t.Fatal(err)
	}
}

func TestSharing(t *testing.T) {
	a, ctx := newApp(t), t.Context()
	owner, partner := seedUser(t, a.db, "owner"), seedUser(t, a.db, "partner")
	home := a.family(t, owner, partner).ID
	acct := seedAccount(t, a.db, partner, "Checking")

	for _, visibility := range []string{model.VisibilityBalanceOnly, model.VisibilityBalanceAndTxns, model.VisibilityPrivate, model.VisibilityPrivate} {
		a.share(t, acct, visibility)
		shares, err := a.households.ListShares(ctx, partner, acct.ID)
		if err != nil {
			t.Fatal(err)
		}
		seen := model.VisibilityPrivate
		if len(shares) == 1 {
			seen = shares[0].Visibility
		}
		if seen != visibility || len(shares) > 1 {
			t.Errorf("set %s, got %+v", visibility, shares)
		}
	}
	_, err := a.households.SetShare(ctx, partner, acct.ID, home, "everything")
	wantErr(t, "unknown visibility", err, household.ErrInvalidVisibility)
	_, err = a.households.SetShare(ctx, owner, acct.ID, home, model.VisibilityBalanceOnly)
	wantErr(t, "share another's account", err, household.ErrAccountNotOwned)
	_, err = a.households.ListShares(ctx, owner, acct.ID)
	wantErr(t, "read another's shares", err, household.ErrAccountNotOwned)
	single := seedUser(t, a.db, "single")
	_, err = a.households.SetShare(ctx, single, seedAccount(t, a.db, single, "Alone").ID, home, model.VisibilityBalanceOnly)
	wantErr(t, "share without a household", err, service.ErrNoHousehold)
}

// Leaving, being removed and dissolving all end sharing at once, and joining
// again starts private.
func TestSharingEndsWithMembership(t *testing.T) {
	for name, end := range map[string]func(a *app, t *testing.T, owner, partner, home int64) error{
		"leave": func(a *app, t *testing.T, _, partner, home int64) error {
			return a.households.Leave(t.Context(), partner, home)
		},
		"removed": func(a *app, t *testing.T, owner, partner, _ int64) error {
			return a.households.RemoveMember(t.Context(), owner, partner)
		},
		"dissolved": func(a *app, t *testing.T, owner, _, home int64) error {
			return a.households.Dissolve(t.Context(), owner, home)
		},
	} {
		t.Run(name, func(t *testing.T) {
			a, ctx := newApp(t), t.Context()
			owner, partner := seedUser(t, a.db, "owner"), seedUser(t, a.db, "partner")
			home := a.family(t, owner, partner).ID
			mine, theirs := seedAccount(t, a.db, owner, "Mine"), seedAccount(t, a.db, partner, "Theirs")
			a.share(t, mine, model.VisibilityBalanceAndTxns)
			a.share(t, theirs, model.VisibilityBalanceAndTxns)
			if err := end(a, t, owner, partner, home); err != nil {
				t.Fatal(err)
			}
			_, err := a.households.Book(ctx, partner)
			wantErr(t, "former member reads", err, service.ErrNoHousehold)
			if shares, err := a.households.ListShares(ctx, partner, theirs.ID); err != nil || len(shares) != 0 {
				t.Errorf("still shared: %+v, %v", shares, err)
			}
			if name == "dissolved" {
				_, err := a.households.Book(ctx, owner)
				wantErr(t, "former owner reads", err, service.ErrNoHousehold)
				a.family(t, owner, partner)
				return
			}
			var rows []service.AccountBalance
			a.get(t, owner, "/dashboard/accounts?scope=household", &rows)
			if !slices.EqualFunc(rows, []int64{mine.ID}, func(r service.AccountBalance, id int64) bool { return r.AccountID == id }) {
				t.Errorf("the household still sees %+v", rows)
			}
			a.join(t, owner, partner, model.RoleContributor)
			a.get(t, owner, "/dashboard/accounts?scope=household", &rows)
			if len(rows) != 1 {
				t.Errorf("joining again must start private: %+v", rows)
			}
		})
	}
}

// A share belongs to a membership. One that is saved while its owner leaves is
// refused, and one that outlived a membership shows nothing.
func TestShareNeedsAMember(t *testing.T) {
	a, ctx := newApp(t), t.Context()
	owner, partner := seedUser(t, a.db, "owner"), seedUser(t, a.db, "partner")
	home := a.family(t, owner, partner)
	acct := seedAccount(t, a.db, partner, "Theirs")

	leaving := a.db.Begin()
	defer leaving.Rollback()
	repo := repository.NewHouseholdRepository(leaving)
	member, err := repo.MemberByUser(ctx, partner)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.RemoveMember(ctx, member); err != nil {
		t.Fatal(err)
	}
	saved := make(chan error, 1)
	go func() {
		_, err := a.households.SetShare(ctx, partner, acct.ID, home.ID, model.VisibilityBalanceAndTxns)
		saved <- err
	}()
	select {
	case err := <-saved:
		t.Fatalf("saved before the member had left: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	if err := leaving.Commit().Error; err != nil {
		t.Fatal(err)
	}
	wantErr(t, "share while leaving", <-saved, service.ErrNoHousehold)

	create(t, a.db, &model.AccountShare{AccountID: acct.ID, HouseholdID: home.ID, Visibility: model.VisibilityBalanceAndTxns})
	book, err := a.households.Book(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	if none := repository.Accounts(); !reflect.DeepEqual(book.Balances, none) || !reflect.DeepEqual(book.Flows, none) {
		t.Errorf("the household still sees %+v", book)
	}
}

// A page can stay open while the person moves to another household. What it
// asks for then must not reach the people in the new one.
func TestAnOldPageCannotReachAnotherHousehold(t *testing.T) {
	a, ctx := newApp(t), t.Context()
	mover, partner := seedUser(t, a.db, "mover"), seedUser(t, a.db, "partner")
	acct := seedAccount(t, a.db, mover, "Checking")
	old := a.family(t, mover).ID
	if err := a.households.Dissolve(ctx, mover, old); err != nil {
		t.Fatal(err)
	}
	a.family(t, mover, partner)
	a.share(t, acct, model.VisibilityBalanceOnly)

	share := fmt.Sprintf("/accounts/%d/shares", acct.ID)
	for _, page := range []struct {
		user               int64
		method, path, body string
		want               int
	}{
		{mover, http.MethodPut, share, fmt.Sprintf(`{"household_id":%d,"visibility":"balance_and_txns"}`, old), http.StatusConflict},
		{mover, http.MethodPut, share, fmt.Sprintf(`{"household_id":%d,"visibility":"private"}`, old), http.StatusConflict},
		{mover, http.MethodDelete, fmt.Sprintf("/household?household_id=%d", old), "", http.StatusConflict},
		{partner, http.MethodDelete, fmt.Sprintf("/household/members/me?household_id=%d", old), "", http.StatusConflict},
		{mover, http.MethodPut, share, `{"visibility":"private"}`, http.StatusBadRequest},
		{mover, http.MethodDelete, "/household", "", http.StatusBadRequest},
	} {
		if res := a.send(t, page.user, page.method, page.path, page.body); res.Code != page.want {
			t.Errorf("%s %s %s: HTTP %d, want %d: %s", page.method, page.path, page.body, res.Code, page.want, res.Body)
		}
	}

	detail, err := a.households.Get(ctx, partner)
	if err != nil || len(detail.Members) != 2 {
		t.Fatalf("the new household: %+v, %v", detail, err)
	}
	shares, err := a.households.ListShares(ctx, mover, acct.ID)
	if err != nil || len(shares) != 1 || shares[0].Visibility != model.VisibilityBalanceOnly {
		t.Fatalf("shares: %+v, %v", shares, err)
	}
}
