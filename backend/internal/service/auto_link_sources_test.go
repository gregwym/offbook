package service_test

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/repository/sources"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
	"github.com/gregwym/offbook/backend/internal/testutil/statementfile"
)

const autoLinkFile = "Date,Description,Amount\n2025-03-10,Coffee,-4.50\n2025-03-10,Coffee,-4.50\n2025-03-10,Refund,20\n"

func deliverPlaid(t *testing.T, g *gorm.DB, uid, aid int64, id, description, amount, day string) bool {
	t.Helper()
	var account model.Account
	if err := g.First(&account, aid).Error; err != nil {
		t.Fatal(err)
	}
	stamp, err := time.Parse(time.DateOnly, day)
	if err != nil {
		t.Fatal(err)
	}
	item := model.PlaidItem{UserID: uid, PlaidItemID: fmt.Sprintf("auto-link-%d", aid), AccessTokenEnc: []byte("x"), Status: "active", LastSyncStatus: "ok"}
	if err := g.Where("plaid_item_id = ?", item.PlaidItemID).FirstOrCreate(&item).Error; err != nil {
		t.Fatal(err)
	}
	desc := description
	row := model.Transaction{
		UserID: uid, AccountID: aid, AssetID: account.PrimaryQuoteAssetID, Kind: model.KindFlow,
		Amount: decimal.RequireFromString(amount), Description: &desc, TransactionDate: stamp,
		Source: "plaid",
	}
	now := time.Now().UTC()
	rec := model.SourceRecord{
		UserID: uid, AccountID: &aid, PlaidItemID: &item.ID, Source: model.SourcePlaid, SourceKey: id, Digest: description,
		Product: "bank", Event: "added", BookedDate: day, FirstSeenAt: now, LastSeenAt: now,
	}
	held, err := service.ReviewProviderActivity(t.Context(), g, &rec, &row, nil, nil, false)
	if err != nil {
		t.Fatalf("review provider activity: %v", err)
	}
	if held == nil {
		if err := g.Create(&row).Error; err != nil {
			t.Fatalf("insert provider row: %v", err)
		}
		rec.Current, rec.Outcome, rec.TransactionID = true, model.SourceBooked, &row.ID
	}
	original, err := json.Marshal(held)
	if err != nil {
		t.Fatal(err)
	}
	if err := sources.New(g).Save(t.Context(), &rec, sources.Saved{Original: string(original)}); err != nil {
		t.Fatal(err)
	}
	return held != nil
}

func autoLinkFlows(t *testing.T, g *gorm.DB, aid int64) int64 {
	t.Helper()
	var count int64
	if err := g.Model(&model.Transaction{}).Where("account_id=? AND kind=?", aid, model.KindFlow).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	return count
}

func importAutoLinkFile(t *testing.T, svc *service.TransactionService, uid, aid int64, name, data string, ext *ingestion.Extraction, commit bool, review service.ImportReview) *service.ImportResult {
	t.Helper()
	extCopy := *ext
	res, err := statementfile.Import(context.Background(), svc, review, uid, aid, ingestion.Document{
		Filename: name, MIME: "application/pdf", Data: []byte(data),
	}, &extCopy, commit, nil)
	if err != nil {
		t.Fatalf("import %s commit=%t: %v", name, commit, err)
	}
	return res
}

func previewAndCommitAutoLink(t *testing.T, svc *service.TransactionService, uid, aid int64, name string, ext *ingestion.Extraction, review service.ImportReview) (*service.ImportResult, *service.ImportResult) {
	t.Helper()
	preview := importAutoLinkFile(t, svc, uid, aid, name, name+"-synthetic", ext, false, review)
	review.Version = preview.Version
	committed := importAutoLinkFile(t, svc, uid, aid, name, name+"-synthetic", ext, true, review)
	return preview, committed
}

func autoLinkPDF(extra bool) *ingestion.Extraction {
	rows := []ingestion.ParsedRow{
		ingestion.NewRow(1, "2025-03-10", "-4.50", "Coffee", 1),
		ingestion.NewRow(2, "2025-03-10", "-4.50", "Coffee", 1),
		ingestion.NewRow(3, "2025-03-10", "20", "Refund", 1),
	}
	if extra {
		rows = append(rows, ingestion.NewRow(4, "2025-03-10", "-4.50", "Coffee", 1))
	}
	return &ingestion.Extraction{Source: "pdf", Rows: rows}
}

func newAutoLinkSvc(t *testing.T) (*service.TransactionService, int64, int64, *gorm.DB) {
	t.Helper()
	svc, uid, aid, g := newImportSvc(t)
	return svc.WithStatementPositions(g, repository.NewAssetRepository(g)), uid, aid, g
}

func TestAutoLinkSources(t *testing.T) {
	t.Run("file first then plaid", func(t *testing.T) {
		svc, uid, aid, g := newAutoLinkSvc(t)
		preview, committed := previewAndCommitAutoLink(t, svc, uid, aid, "statement.csv", mustExtract(t, autoLinkFile), service.ImportReview{})
		if preview.NewCount != 3 || committed.InsertedCount != 3 {
			t.Fatalf("file first preview=%d/%d commit=%d", preview.NewCount, preview.DuplicateCount, committed.InsertedCount)
		}
		plaidRows := []struct {
			id, description, amount string
		}{
			{"fixture-0", "STARBUCKS 123", "-4.50"},
			{"fixture-1", "STARBUCKS 456", "-4.50"},
			{"fixture-2", "REFUND", "20"},
		}
		for _, p := range plaidRows {
			if !deliverPlaid(t, g, uid, aid, p.id, p.description, p.amount, "2025-03-10") {
				t.Fatalf("provider row %s was not linked to the file", p.id)
			}
		}
		if got := autoLinkFlows(t, g, aid); got != 3 {
			t.Fatalf("flows after provider sync = %d, want 3", got)
		}
		checkEvidence := func() {
			t.Helper()
			var links []model.SourceRecord
			if err := g.Where("account_id=? AND current", aid).Find(&links).Error; err != nil {
				t.Fatal(err)
			}
			plaidLinked := 0
			for _, e := range links {
				if e.TransactionID == nil {
					t.Fatalf("active evidence without transaction: %+v", e)
				}
				if e.Source == "plaid" {
					if e.Outcome != model.SourceLinked {
						t.Fatalf("provider evidence decision = %q, want linked", e.Outcome)
					}
					plaidLinked++
				}
			}
			if plaidLinked != 3 {
				t.Fatalf("linked provider evidence = %d, want 3", plaidLinked)
			}
		}
		checkEvidence()
		for _, p := range plaidRows {
			if !deliverPlaid(t, g, uid, aid, p.id, p.description, p.amount, "2025-03-10") {
				t.Fatalf("replayed provider row %s was not held", p.id)
			}
		}
		if got := autoLinkFlows(t, g, aid); got != 3 {
			t.Fatalf("flows after replay = %d, want 3", got)
		}
		checkEvidence()
		if deliverPlaid(t, g, uid, aid, "fixture-3", "STARBUCKS 789", "-4.50", "2025-03-10") {
			t.Fatal("a fourth same-day purchase was linked to an already claimed row")
		}
		if got := autoLinkFlows(t, g, aid); got != 4 {
			t.Fatalf("flows after fourth purchase = %d, want 4", got)
		}
	})

	t.Run("plaid first then file", func(t *testing.T) {
		for _, format := range []string{"pdf", "csv"} {
			t.Run(format, func(t *testing.T) {
				svc, uid, aid, g := newAutoLinkSvc(t)
				plaidRows := []struct{ id, description, amount string }{
					{"fixture-0", "STARBUCKS 123", "-4.50"},
					{"fixture-1", "STARBUCKS 456", "-4.50"},
					{"fixture-2", "REFUND", "20"},
				}
				for _, p := range plaidRows {
					if deliverPlaid(t, g, uid, aid, p.id, p.description, p.amount, "2025-03-10") {
						t.Fatalf("first provider row %s should be inserted", p.id)
					}
				}
				if got := autoLinkFlows(t, g, aid); got != 3 {
					t.Fatalf("flows after provider sync = %d, want 3", got)
				}
				ext, name := autoLinkPDF(false), "statement.pdf"
				if format == "csv" {
					ext, name = mustExtract(t, autoLinkFile), "statement.csv"
				}
				preview, committed := previewAndCommitAutoLink(t, svc, uid, aid, name, ext, service.ImportReview{})
				if preview.DuplicateCount != 3 || preview.NewCount != 0 || preview.ReviewCount != 0 {
					t.Fatalf("preview duplicate=%d new=%d review=%d, want 3/0/0", preview.DuplicateCount, preview.NewCount, preview.ReviewCount)
				}
				for _, r := range preview.Rows {
					if r.Status != service.ImportDuplicate || r.Match == 0 {
						t.Fatalf("row was not auto-linked: %+v", r)
					}
				}
				if committed.InsertedCount != 0 {
					t.Fatalf("commit inserted %d rows, want 0", committed.InsertedCount)
				}
				if got := autoLinkFlows(t, g, aid); got != 3 {
					t.Fatalf("flows after commit = %d, want 3", got)
				}

				extra := autoLinkPDF(true)
				if format == "csv" {
					extra = mustExtract(t, autoLinkFile+"2025-03-10,Coffee,-4.50\n")
				}
				extraPreview := importAutoLinkFile(t, svc, uid, aid, "extra."+format, "extra-"+format+"-synthetic", extra, false, service.ImportReview{})
				if extraPreview.NewCount != 1 || extraPreview.DuplicateCount != 3 {
					t.Fatalf("extra file preview new=%d duplicate=%d, want 1/3", extraPreview.NewCount, extraPreview.DuplicateCount)
				}
			})
		}
	})

	t.Run("csv then pdf same content", func(t *testing.T) {
		svc, uid, aid, g := newAutoLinkSvc(t)
		_, committed := previewAndCommitAutoLink(t, svc, uid, aid, "statement.csv", mustExtract(t, autoLinkFile), service.ImportReview{})
		if committed.InsertedCount != 3 {
			t.Fatalf("csv inserted %d rows, want 3", committed.InsertedCount)
		}
		preview, committed := previewAndCommitAutoLink(t, svc, uid, aid, "statement.pdf", autoLinkPDF(false), service.ImportReview{})
		if preview.NewCount != 0 || preview.DuplicateCount != 3 {
			t.Fatalf("pdf preview new=%d duplicate=%d, want 0/3", preview.NewCount, preview.DuplicateCount)
		}
		for _, r := range preview.Rows {
			if r.Status != service.ImportDuplicate || r.Match == 0 {
				t.Fatalf("pdf row was not linked to the csv entry: %+v", r)
			}
		}
		if committed.InsertedCount != 0 {
			t.Fatalf("pdf commit inserted %d rows, want 0", committed.InsertedCount)
		}
		if got := autoLinkFlows(t, g, aid); got != 3 {
			t.Fatalf("flows after csv then pdf = %d, want 3", got)
		}
	})

	t.Run("explicit override", func(t *testing.T) {
		seedPlaid := func(t *testing.T) (*service.TransactionService, int64, int64, *gorm.DB) {
			t.Helper()
			svc, uid, aid, g := newAutoLinkSvc(t)
			for _, id := range []string{"fixture-0", "fixture-1", "fixture-2"} {
				amount := "-4.50"
				if id == "fixture-2" {
					amount = "20"
				}
				deliverPlaid(t, g, uid, aid, id, "STARBUCKS 123", amount, "2025-03-10")
			}
			if got := autoLinkFlows(t, g, aid); got != 3 {
				t.Fatalf("flows after provider sync = %d, want 3", got)
			}
			return svc, uid, aid, g
		}

		t.Run("separate", func(t *testing.T) {
			svc, uid, aid, g := seedPlaid(t)
			ext := mustExtract(t, autoLinkFile)
			preview := importAutoLinkFile(t, svc, uid, aid, "statement.csv", "separate-synthetic", ext, false, service.ImportReview{})
			if preview.DuplicateCount != 3 {
				t.Fatalf("initial preview duplicate=%d, want 3", preview.DuplicateCount)
			}
			line := preview.Rows[0].Line
			review := service.ImportReview{Matches: map[int]int64{line: -1}}
			revised := importAutoLinkFile(t, svc, uid, aid, "statement.csv", "separate-synthetic", ext, false, review)
			if revised.NewCount != 1 || revised.DuplicateCount != 2 {
				t.Fatalf("separate preview new=%d duplicate=%d, want 1/2", revised.NewCount, revised.DuplicateCount)
			}
			if revised.Rows[0].Status != service.ImportNew {
				t.Fatalf("separate row status = %q, want new", revised.Rows[0].Status)
			}
			review.Version = revised.Version
			committed := importAutoLinkFile(t, svc, uid, aid, "statement.csv", "separate-synthetic", ext, true, review)
			if committed.InsertedCount != 1 || committed.NewCount != 1 {
				t.Fatalf("separate commit inserted=%d new=%d, want 1/1", committed.InsertedCount, committed.NewCount)
			}
			if got := autoLinkFlows(t, g, aid); got != 4 {
				t.Fatalf("flows after separate override = %d, want 4", got)
			}
		})

		t.Run("leave for review", func(t *testing.T) {
			svc, uid, aid, g := seedPlaid(t)
			ext := mustExtract(t, autoLinkFile)
			preview := importAutoLinkFile(t, svc, uid, aid, "statement.csv", "review-synthetic", ext, false, service.ImportReview{})
			if preview.DuplicateCount != 3 {
				t.Fatalf("initial preview duplicate=%d, want 3", preview.DuplicateCount)
			}
			line := preview.Rows[0].Line
			review := service.ImportReview{Matches: map[int]int64{line: 0}}
			revised := importAutoLinkFile(t, svc, uid, aid, "statement.csv", "review-synthetic", ext, false, review)
			if revised.NewCount != 0 || revised.DuplicateCount != 2 {
				t.Fatalf("review preview new=%d duplicate=%d, want 0/2", revised.NewCount, revised.DuplicateCount)
			}
			if revised.Rows[0].Status != service.ImportReviewRow {
				t.Fatalf("deferred row status = %q, want review", revised.Rows[0].Status)
			}
			review.Version = revised.Version
			committed := importAutoLinkFile(t, svc, uid, aid, "statement.csv", "review-synthetic", ext, true, review)
			if committed.InsertedCount != 0 {
				t.Fatalf("review commit inserted %d rows, want 0", committed.InsertedCount)
			}
			if got := autoLinkFlows(t, g, aid); got != 3 {
				t.Fatalf("flows after review deferral = %d, want 3", got)
			}
			var deferred int64
			if err := g.Model(&model.SourceRecord{}).
				Where("account_id=? AND source='csv' AND outcome='pending_review' AND current AND transaction_id IS NULL", aid).
				Count(&deferred).Error; err != nil {
				t.Fatal(err)
			}
			if deferred != 1 {
				t.Fatalf("deferred evidence = %d, want 1", deferred)
			}
		})

		t.Run("later line takes an earlier automatic match", func(t *testing.T) {
			svc, uid, aid, g := seedPlaid(t)
			ext := mustExtract(t, autoLinkFile)
			preview := importAutoLinkFile(t, svc, uid, aid, "statement.csv", "swap-synthetic", ext, false, service.ImportReview{})
			first, second := preview.Rows[0], preview.Rows[1]
			if first.Match == 0 || second.Match == 0 || first.Match == second.Match {
				t.Fatalf("initial matches %d and %d", first.Match, second.Match)
			}
			review := service.ImportReview{Matches: map[int]int64{second.Line: first.Match}}
			revised := importAutoLinkFile(t, svc, uid, aid, "statement.csv", "swap-synthetic", ext, false, review)
			if revised.Rows[1].Match != first.Match || revised.Rows[0].Match != second.Match {
				t.Fatalf("swapped matches %d and %d, want %d and %d", revised.Rows[0].Match, revised.Rows[1].Match, second.Match, first.Match)
			}
			if revised.NewCount != 0 || revised.DuplicateCount != 3 {
				t.Fatalf("swap preview new=%d duplicate=%d, want 0/3", revised.NewCount, revised.DuplicateCount)
			}
			review.Version = revised.Version
			if committed := importAutoLinkFile(t, svc, uid, aid, "statement.csv", "swap-synthetic", ext, true, review); committed.InsertedCount != 0 {
				t.Fatalf("swap commit inserted %d rows, want 0", committed.InsertedCount)
			}
			if got := autoLinkFlows(t, g, aid); got != 3 {
				t.Fatalf("flows after swap = %d, want 3", got)
			}
		})
	})

	t.Run("plaid modified keeps auto-link", func(t *testing.T) {
		svc, uid, aid, g := newAutoLinkSvc(t)
		_, committed := previewAndCommitAutoLink(t, svc, uid, aid, "statement.csv", mustExtract(t, autoLinkFile), service.ImportReview{})
		if committed.InsertedCount != 3 {
			t.Fatalf("file inserted %d rows, want 3", committed.InsertedCount)
		}
		plaidRows := []struct{ id, description, amount string }{
			{"fixture-0", "STARBUCKS 123", "-4.50"},
			{"fixture-1", "STARBUCKS 456", "-4.50"},
			{"fixture-2", "REFUND", "20"},
		}
		for _, p := range plaidRows {
			if !deliverPlaid(t, g, uid, aid, p.id, p.description, p.amount, "2025-03-10") {
				t.Fatalf("provider row %s was not linked", p.id)
			}
		}
		var before model.SourceRecord
		if err := g.Where("account_id=? AND source='plaid' AND source_key=? AND current", aid, "fixture-0").Take(&before).Error; err != nil {
			t.Fatal(err)
		}
		if before.TransactionID == nil {
			t.Fatalf("provider row was not linked: %+v", before)
		}
		if !deliverPlaid(t, g, uid, aid, "fixture-0", "STARBUCKS RENAMED", "-4.50", "2025-03-10") {
			t.Fatal("renamed provider row lost its link")
		}
		if got := autoLinkFlows(t, g, aid); got != 3 {
			t.Fatalf("flows after rename = %d, want 3", got)
		}
		var conflicts int64
		if err := g.Model(&model.SourceRecord{}).
			Where("account_id=? AND source='plaid' AND reason='conflict' AND current", aid).
			Count(&conflicts).Error; err != nil {
			t.Fatal(err)
		}
		if conflicts != 0 {
			t.Fatalf("renamed auto-linked row produced %d conflicts", conflicts)
		}
		var after model.SourceRecord
		if err := g.Where("account_id=? AND source='plaid' AND source_key=? AND current", aid, "fixture-0").Take(&after).Error; err != nil {
			t.Fatal(err)
		}
		if after.Outcome != model.SourceLinked || after.TransactionID == nil || *after.TransactionID != *before.TransactionID {
			t.Fatalf("renamed evidence = %+v, want linked to %d", after, *before.TransactionID)
		}
	})
}
