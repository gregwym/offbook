package auth_test

import (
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

func TestMCPKey(t *testing.T) {
	db := openTestDB(t).Begin()
	defer db.Rollback()
	ctx := t.Context()
	users := repository.NewUserRepository(db)
	keys := auth.NewMCPKeyService(repository.NewMCPKeyRepository(db), "integration-test-secret")
	newUser := func(name string) *model.User {
		t.Helper()
		user := &model.User{Email: fmt.Sprintf("mcp-%s-%d@example.test", name, time.Now().UnixNano()), PasswordHash: "x"}
		if err := users.Create(ctx, user); err != nil {
			t.Fatal(err)
		}
		return user
	}
	user, other := newUser("owner"), newUser("other")
	create := func(user *model.User, name string) (string, model.MCPKey) {
		t.Helper()
		full := true
		secret, key, err := keys.Create(ctx, user.ID, name, &full, nil)
		if err != nil {
			t.Fatal(err)
		}
		return secret, key
	}
	check := func(secret string, want *model.User) {
		t.Helper()
		id, scopes, known, err := keys.Authenticate(ctx, secret)
		_ = scopes
		if err != nil || known != (want != nil) || want != nil && id != want.ID {
			t.Fatalf("user %d, known %t, %v", id, known, err)
		}
	}
	list := func(user *model.User) []model.MCPKey {
		t.Helper()
		found, err := keys.List(ctx, user.ID)
		if err != nil {
			t.Fatal(err)
		}
		return found
	}
	used := func(user *model.User) map[int64]bool {
		t.Helper()
		out := map[int64]bool{}
		for _, key := range list(user) {
			out[key.ID] = key.LastUsedAt != nil
		}
		return out
	}

	if len(list(user)) != 0 {
		t.Fatal("a new user has keys")
	}
	check("", nil)

	first, firstKey := create(user, "  Assistant A ")
	second, secondKey := create(user, "Assistant A")
	third, thirdKey := create(user, "")
	fourth, fourthKey := create(user, "   ")
	theirs, theirKey := create(other, "Assistant A")
	if firstKey.Name != "Assistant A" || secondKey.Name != "Assistant A" || firstKey.ID == secondKey.ID {
		t.Fatalf("named keys: names %q and %q, distinct ids %t", firstKey.Name, secondKey.Name, firstKey.ID != secondKey.ID)
	}
	if thirdKey.Name == "" || fourthKey.Name == "" || thirdKey.Name == fourthKey.Name {
		t.Fatalf("default names: both named %t, distinct %t", thirdKey.Name != "" && fourthKey.Name != "", thirdKey.Name != fourthKey.Name)
	}
	if found := list(user); len(found) != 4 {
		t.Fatalf("list: %d keys, want 4", len(found))
	} else if found[0].ID != firstKey.ID || found[0].CreatedAt == nil || found[0].LastUsedAt != nil {
		t.Fatalf("list: first id matches %t, created set %t, last used set %t", found[0].ID == firstKey.ID, found[0].CreatedAt != nil, found[0].LastUsedAt != nil)
	}

	// Each key works, and a use belongs to that key alone.
	check(first, user)
	if got := used(user); !got[firstKey.ID] || got[secondKey.ID] || got[thirdKey.ID] || used(other)[theirKey.ID] {
		t.Fatalf("last use after the first key: %v", got)
	}
	check(second, user)
	check(third, user)
	check(fourth, user)
	check(theirs, other)

	var hashes []string
	if err := db.Raw("SELECT key_hash FROM mcp_keys WHERE user_id = ?", user.ID).Scan(&hashes).Error; err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(list(user))
	if err != nil {
		t.Fatal(err)
	}
	if len(hashes) != 4 {
		t.Fatalf("%d hashes", len(hashes))
	}
	for _, hash := range hashes {
		if hash == "" || strings.Contains(first+second+third+fourth, hash) || strings.Contains(string(encoded), hash) {
			t.Fatal("a key is not stored as a private hash")
		}
	}

	// Another user cannot revoke it.
	if err := keys.Revoke(ctx, other.ID, firstKey.ID); !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("revoking another user's key: %v", err)
	}
	check(first, user)

	if err := keys.Revoke(ctx, user.ID, firstKey.ID); err != nil {
		t.Fatal(err)
	}
	check(first, nil)
	check(second, user)
	// A retry from an old list removes nothing else.
	if err := keys.Revoke(ctx, user.ID, firstKey.ID); !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("revoking twice: %v", err)
	}
	if len(list(user)) != 3 || len(list(other)) != 1 {
		t.Fatal("a retry removed another key")
	}
	again, againKey := create(user, "Assistant A")
	check(again, user)
	check(first, nil)
	if againKey.ID == firstKey.ID {
		t.Fatal("a revoked key's identity came back")
	}
}
