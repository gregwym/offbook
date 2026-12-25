package plaid_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	plaidsvc "github.com/gregwym/offbook/backend/internal/service/plaid"
)

// Plaid can accept the connection and never answer. The owner gets the same
// "try again" as for any other failure, not a dialog that hangs.
func TestRemoveItem_NoAnswer(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer server.Close()
	defer close(release)
	client, err := plaidsvc.NewSDKClient(plaidsvc.Config{ClientID: "fixture", Secret: "fixture", Env: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	client.SetRemoveTimeout(50 * time.Millisecond)

	done := make(chan error, 1)
	go func() { done <- client.RemoveItem(context.Background(), "private-token") }()
	select {
	case err = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("still waiting for Plaid")
	}
	if err == nil || !strings.Contains(err.Error(), "nothing changed in Offbook. Try again.") || strings.Contains(err.Error(), "private-token") {
		t.Errorf("said %v", err)
	}
}
