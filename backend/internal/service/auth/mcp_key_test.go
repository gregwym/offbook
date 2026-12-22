package auth_test

import (
	"encoding/json"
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
	user := &model.User{Email: fmt.Sprintf("mcp-%d@example.test", time.Now().UnixNano()), PasswordHash: "x"}
	if err := users.Create(ctx, user); err != nil {
		t.Fatal(err)
	}
	check := func(key string, want bool) {
		t.Helper()
		id, known, err := keys.Authenticate(ctx, key)
		if err != nil || known != want || known && id != user.ID {
			t.Fatalf("user %d, known %t, %v; want known %t", id, known, err, want)
		}
	}
	active := func(want bool) {
		t.Helper()
		if got, err := keys.Active(ctx, user.ID); err != nil || got != want {
			t.Fatalf("active %t, %v; want %t", got, err, want)
		}
	}
	active(false)
	check("", false)

	first, err := keys.Issue(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	active(true)
	check(first, true)
	stored, err := users.GetByID(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	var hash string
	if err := db.Raw("SELECT mcp_key_hash FROM users WHERE id = ?", user.ID).Scan(&hash).Error; err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(stored)
	if err != nil {
		t.Fatal(err)
	}
	if hash == "" || strings.Contains(first, hash) || strings.Contains(string(encoded), hash) {
		t.Fatal("the key is not stored as a private hash")
	}

	second, err := keys.Issue(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	check(first, false)
	check(second, true)
	if err := keys.Revoke(ctx, user.ID); err != nil {
		t.Fatal(err)
	}
	active(false)
	check(second, false)
}
