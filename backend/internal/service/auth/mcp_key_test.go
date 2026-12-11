package auth_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/auth"
)

func TestMCPReadKeyBindsBookAndRevokes(t *testing.T) {
	g := openTestDB(t).Begin()
	if g.Error != nil {
		t.Fatal(g.Error)
	}
	defer g.Rollback()

	ctx := context.Background()
	users := repository.NewUserRepository(g)
	households := repository.NewHouseholdRepository(g)
	members := repository.NewHouseholdMemberRepository(g)
	keys := auth.NewMCPKeyService(repository.NewMCPKeyRepository(g), members, "integration-test-secret")
	memberUser := &model.User{Email: fmt.Sprintf("mcp-%d@example.invalid", time.Now().UnixNano()), PasswordHash: "x"}
	if err := users.Create(ctx, memberUser); err != nil {
		t.Fatal(err)
	}
	if _, err := keys.Issue(ctx, memberUser.ID, model.ScopeHousehold); !errors.Is(err, auth.ErrMCPHouseholdUnavailable) {
		t.Fatalf("household key without membership: %v", err)
	}

	personalKey, err := keys.Issue(ctx, memberUser.ID, model.ScopePersonal)
	if err != nil {
		t.Fatal(err)
	}
	grant, err := keys.Authenticate(ctx, personalKey)
	if err != nil || grant.UserID != memberUser.ID || grant.HouseholdID != nil {
		t.Fatalf("personal grant or scope: %v", err)
	}
	var storedHash string
	if err := g.Model(&model.User{}).Select("mcp_key_hash").Where("id = ?", memberUser.ID).Scan(&storedHash).Error; err != nil {
		t.Fatal(err)
	}
	if storedHash == personalKey || len(storedHash) != 64 {
		t.Fatal("expected to store only a key digest")
	}
	rawUser, err := users.GetByID(ctx, memberUser.ID)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(rawUser)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), personalKey) || strings.Contains(string(encoded), storedHash) {
		t.Fatal("user JSON included the read key or digest")
	}

	household := &model.Household{Name: "MCP test household"}
	if err := households.Create(ctx, household); err != nil {
		t.Fatal(err)
	}
	membership := &model.HouseholdMember{HouseholdID: household.ID, UserID: memberUser.ID, Role: model.RoleOwner}
	if err := members.Create(ctx, membership); err != nil {
		t.Fatal(err)
	}
	householdKey, err := keys.Issue(ctx, memberUser.ID, model.ScopeHousehold)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := keys.Authenticate(ctx, personalKey); !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Fatalf("old key after rotation: %v", err)
	}
	grant, err = keys.Authenticate(ctx, householdKey)
	if err != nil || grant.UserID != memberUser.ID || grant.HouseholdID == nil || *grant.HouseholdID != household.ID {
		t.Fatalf("household grant or scope: %v", err)
	}
	if err := keys.CheckReadBook(ctx, memberUser.ID, household.ID, grant.KeyHash); err != nil {
		t.Fatalf("authorize household book: %v", err)
	}
	if err := keys.CheckReadBook(ctx, memberUser.ID, 0, grant.KeyHash); !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Fatalf("household grant used for a personal book: %v", err)
	}
	oldHash := grant.KeyHash
	householdKey, err = keys.Issue(ctx, memberUser.ID, model.ScopeHousehold)
	if err != nil {
		t.Fatal(err)
	}
	grant, err = keys.Authenticate(ctx, householdKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := keys.CheckReadBook(ctx, memberUser.ID, household.ID, oldHash); !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Fatal("replaced key could still read its previous book")
	}
	if err := g.Model(membership).Update("left_at", time.Now().UTC()).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := keys.Authenticate(ctx, householdKey); !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Fatalf("household key after member left: %v", err)
	}
	if err := keys.CheckReadBook(ctx, memberUser.ID, household.ID, grant.KeyHash); !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Fatalf("report authorization after member left: %v", err)
	}

	revokable, err := keys.Issue(ctx, memberUser.ID, model.ScopePersonal)
	if err != nil {
		t.Fatal(err)
	}
	grant, err = keys.Authenticate(ctx, revokable)
	if err != nil {
		t.Fatal(err)
	}
	if err := keys.Revoke(ctx, memberUser.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := keys.Authenticate(ctx, revokable); !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Fatalf("revoked key: %v", err)
	}
	if err := keys.CheckReadBook(ctx, memberUser.ID, 0, grant.KeyHash); !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Fatalf("report authorization after revocation: %v", err)
	}
	scope, err := keys.Status(ctx, memberUser.ID)
	if err != nil || scope != "" {
		t.Fatalf("status after revocation: %q, %v", scope, err)
	}
}
