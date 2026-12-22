package ai_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ai"
)

// homes says which household each user is in.
type homes map[int64]int64

func (h homes) book(_ context.Context, userID int64) (repository.Book, error) {
	id, ok := h[userID]
	if !ok {
		return repository.Book{}, service.ErrNoHousehold
	}
	return repository.Book{Plans: repository.HouseholdOwner(id)}, nil
}

// TestSharedThread: everybody in the household reads and writes a shared
// conversation, nobody else does, and each question names who asked it.
func TestSharedThread(t *testing.T) {
	ctx := context.Background()
	members := homes{1: 7, 2: 7, 3: 8}
	msgs := newStubMessageRepo()
	prov := &stubProvider{deltas: []ai.Delta{{Text: "Hi"}, {Done: true, FinishReason: "end_turn"}}}
	var asked string
	resolve := func(_ context.Context, useCase string) (ai.Provider, error) {
		asked = useCase
		return prov, nil
	}
	svc := ai.NewService(newStubThreadRepo(), msgs, ai.NewContextBuilder(nil, nil, nil, nil), resolve, members.book)

	home, _ := members.book(ctx, 1)
	title := "Family goals"
	shared, err := svc.CreateThread(ctx, 1, home, &title)
	if err != nil {
		t.Fatal(err)
	}
	if !shared.SharedWithHousehold || shared.HouseholdID == nil || *shared.HouseholdID != 7 || shared.UserID != 1 {
		t.Fatalf("thread = %+v, want user 1's thread shared in household 7", shared)
	}
	own, err := svc.CreateThread(ctx, 1, repository.PersonalBook(1), nil)
	if err != nil {
		t.Fatal(err)
	}

	for name, tc := range map[string]struct {
		book repository.Book
		want int64
	}{
		"household": {home, shared.ID},
		"personal":  {repository.PersonalBook(1), own.ID},
	} {
		list, err := svc.ListThreads(ctx, tc.book)
		if err != nil || len(list) != 1 || list[0].ID != tc.want {
			t.Errorf("%s threads = %+v, %v, want only %d", name, list, err, tc.want)
		}
	}

	events, err := svc.SendMessage(ctx, 2, shared.ID, "What can we afford?")
	if err != nil {
		t.Fatal(err)
	}
	for range events {
	}
	if asked != ai.UseCaseHousehold || !strings.Contains(prov.lastReq.System, "Household context") {
		t.Errorf("asked for %q with system prompt %q, want the household's", asked, prov.lastReq.System)
	}
	saved, err := svc.ListMessages(ctx, 1, shared.ID)
	if err != nil || len(saved) != 2 {
		t.Fatalf("saved = %+v, %v, want a question and an answer", saved, err)
	}
	if saved[0].UserID == nil || *saved[0].UserID != 2 || saved[1].UserID != nil {
		t.Errorf("authors = %v, %v, want user 2 and nobody", saved[0].UserID, saved[1].UserID)
	}

	for name, tc := range map[string]struct{ user, thread int64 }{
		"another household":          {3, shared.ID},
		"no household":               {4, shared.ID},
		"member's own conversation":  {2, own.ID},
		"conversation never existed": {1, 999},
	} {
		if _, err := svc.ListMessages(ctx, tc.user, tc.thread); !errors.Is(err, ai.ErrThreadNotFound) {
			t.Errorf("%s: read = %v, want ErrThreadNotFound", name, err)
		}
		if _, err := svc.SendMessage(ctx, tc.user, tc.thread, "let me in"); !errors.Is(err, ai.ErrThreadNotFound) {
			t.Errorf("%s: write = %v, want ErrThreadNotFound", name, err)
		}
	}
	if len(msgs.msgs) != 2 {
		t.Errorf("a refused message was saved: %+v", msgs.msgs)
	}

	delete(members, 2)
	if _, err := svc.ListMessages(ctx, 2, shared.ID); !errors.Is(err, ai.ErrThreadNotFound) {
		t.Errorf("after leaving: %v, want ErrThreadNotFound", err)
	}
}
