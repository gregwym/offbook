package router_test

import (
	"testing"

	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// A new connection reports both records of a purchase under other IDs. The one
// that a statement took out stays out, and undo still brings it back.
func TestLeftOutEntryAfterReconnect(t *testing.T) {
	again := purchase("old-card", "old-dinner-again", "2026-11-08", "Dinner", 60)
	for name, update := range map[string]fields{
		"nothing new": nil, "sent again": again, "corrected": purchase("old-card", "old-dinner-again", "2026-11-08", "Dinner Place", 60),
	} {
		t.Run(name, func(t *testing.T) { leftOutThenReconnect(t, again, update) })
	}
}

func leftOutThenReconnect(t *testing.T, again, update fields) {
	b := newRelinkBank(t)
	c := firstConnection()
	c.history = append(c.history, again)
	first := b.connect(c)
	both := []string{"2026-11-05 Dinner -60", "2026-11-08 Dinner -60"}
	same(t, "before the statement", b.ledger(card), both)

	accounts := repository.NewAccountRepository(b.db)
	files := service.NewTransactionService(repository.NewTransactionRepository(b.db), accounts, repository.NewCategoryRepository(b.db)).
		WithJobRepo(repository.NewIngestionJobRepository(b.db)).WithStatementPositions(b.db, repository.NewAssetRepository(b.db))
	closing, day, _ := ingestion.ParseClosingBalance("-60", "2026-11-30")
	read := func() *ingestion.Extraction {
		return &ingestion.Extraction{Source: "pdf", ClosingBalance: &closing, ClosingBalanceAt: &day,
			Rows:      []ingestion.ParsedRow{ingestion.NewRow(1, "2026-11-05", "-60", "Dinner", 1)},
			Statement: &ingestion.StatementMetadata{AccountType: "credit_card", PeriodStart: "2026-11-01", Summary: ingestion.StatementSummary{Net: "-60"}}}
	}
	doc := ingestion.Document{Filename: "november.pdf", MIME: "application/pdf", Data: []byte("synthetic november")}
	preview, err := files.ImportDocument(t.Context(), b.user.ID, b.account(card).ID, doc, read(), false)
	b.ok(err)
	done, err := files.Reviewing(service.ImportReview{Version: preview.Version}).ImportDocument(t.Context(), b.user.ID, b.account(card).ID, doc, read(), true)
	b.ok(err)
	same(t, "after the statement", b.ledger(card), both[:1])
	if update != nil {
		first.modified = []fields{update}
		b.sync(first)
		same(t, "after an update", b.ledger(card), both[:1])
	}

	next := secondConnection()
	next.history = append(next.history, purchase("new-card", "new-dinner-again", "2026-11-08", "Dinner", 60))
	second := b.connect(next)
	same(t, "after reconnecting", b.ledger(card), both[:1])
	b.sync(second)
	same(t, "after another sync", b.ledger(card), both[:1])
	_, err = files.UndoImport(t.Context(), b.user.ID, *done.JobID)
	b.ok(err)
	same(t, "after undo", b.ledger(card), both)
}
