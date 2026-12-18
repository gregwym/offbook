package service

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"gorm.io/gorm/clause"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

// Undo belongs to the evidence being withdrawn. A transaction can outlive
// its creating import, and become removable only when its last source goes.
func (s *TransactionService) withdraw(ctx context.Context, a *model.Account, jobID int64) (*ImportHistoryEntry, error) {
	var result ImportHistoryEntry
	err := s.inTx(ctx, func(ts *TransactionService) error {
		uid, aid := a.UserID, a.ID
		b, err := readBook(ctx, ts.db, uid, aid, true)
		if err != nil {
			return err
		}
		var job model.IngestionJob
		if err := ts.db.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=? AND user_id=? AND account_id=?", jobID, uid, aid).First(&job).Error; err != nil {
			return err
		}
		if job.CompletedAt == nil || job.UndoneAt != nil || job.Status != "completed" {
			return ErrImportNotUndoable
		}
		var later int64
		if err := ts.db.Model(&model.IngestionJob{}).Where("user_id=? AND account_id=? AND status='completed' AND undone_at IS NULL AND (created_at,id)>(?,?)", uid, aid, job.CreatedAt, jobID).
			Where("EXISTS (SELECT FROM account_balance_observations o WHERE o.import_job_id=ingestion_jobs.id AND o.user_id=ingestion_jobs.user_id)").Count(&later).Error; err != nil {
			return err
		}

		result = historyEntry(job)
		var receipt ImportReceipt
		if err := json.Unmarshal(job.Reconciliation, &receipt); err != nil {
			return err
		}
		entries := map[int64]BookedEntry{}
		for _, r := range b.Receipts {
			for _, d := range r.Booked {
				entries[d.ID] = d
			}
		}
		preserved := map[int64]bool{}
		affected := map[int64]bool{}
		for _, e := range b.Links {
			if e.TransactionID == nil {
				continue
			}
			id := *e.TransactionID
			if e.JobID != nil && *e.JobID == jobID {
				affected[id] = true
			} else {
				preserved[id] = true
			}
		}
		for _, t := range b.Rows {
			if t.ImportJobID != nil && *t.ImportJobID == jobID {
				if t.Kind == model.KindAdjustment || t.Kind == model.KindOpeningBalance {
					return ErrDifferenceChanged
				}
				affected[t.ID] = true
			}
			if t.Kind == model.KindTradeLeg && t.TransferPairID != nil && affected[*t.TransferPairID] {
				affected[t.ID] = true
			}
			d, ok := entries[t.ID]
			if !ok || t.ReviewedAt != nil || t.MerchantEditedAt != nil || t.Notes != nil || t.HiddenAt != nil || len(t.Tags) > 0 || !t.UpdatedAt.Truncate(time.Microsecond).Equal(d.Updated.Truncate(time.Microsecond)) || t.IsTransfer || (t.Kind != model.KindTradeLeg && t.TransferPairID != nil) {
				preserved[t.ID] = true
			}
		}
		var splits []int64
		if err := ts.db.Model(&model.TransactionSplit{}).Where("user_id=? AND transaction_id IN (SELECT id FROM transactions WHERE user_id=? AND account_id=?)", uid, uid, aid).Distinct().Pluck("transaction_id", &splits).Error; err != nil {
			return err
		}
		for _, id := range splits {
			preserved[id] = true
		}
		for _, r := range b.Rows {
			if r.TransferPairID != nil && r.Kind == model.KindTradeLeg && (preserved[r.ID] || preserved[*r.TransferPairID]) {
				preserved[r.ID], preserved[*r.TransferPairID] = true, true
			}
		}
		removed := map[int64]bool{}
		touched := map[int64]bool{}
		for _, t := range b.Rows {
			if !affected[t.ID] {
				continue
			}
			if preserved[t.ID] {
				result.Preserved++
				continue
			}
			removed[t.ID] = true
			receipt.Removed = append(receipt.Removed, t.ID)
			touched[t.AssetID] = true
		}
		changes, err := b.reverseChanges(receipt, removed, entries, job)
		if err != nil {
			return err
		}
		if later > 0 && (len(removed) > 0 || len(changes) > 0) {
			return ErrImportNotLatest
		}
		result.Changes = changes
		result.RowsUndone = len(receipt.Removed)
		result.Version = checksum(uid, aid, jobID, b, receipt.Removed, changes)
		if s.review.Preview {
			return nil
		}
		if (s.review.Version != "" || len(changes) > 0) && s.review.Version != result.Version {
			return ErrDifferenceChanged
		}
		now := time.Now().UTC()
		if err := ts.db.Model(&ActivityEvidence{}).Where("user_id=? AND account_id=? AND job_id=? AND withdrawn_at IS NULL", uid, aid, jobID).Update("withdrawn_at", now).Error; err != nil {
			return err
		}
		if len(receipt.Removed) > 0 {
			res := ts.db.Model(&model.Transaction{}).Where("user_id=? AND account_id=? AND id IN ?", uid, aid, receipt.Removed).Updates(map[string]any{"deleted_at": now, "deleted_by": model.DeletedByImportUndo})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected != int64(len(receipt.Removed)) {
				return ErrDifferenceChanged
			}
			if err := repository.RemoveClassificationTransactions(ctx, ts.db, uid, receipt.Removed); err != nil {
				return err
			}
		}
		for _, v := range changes {
			if err := ts.writeRevision(ctx, a, v); err != nil {
				return err
			}
			touched[v.AssetID] = true
		}
		if err := repository.NewBalanceObservationRepository(ts.db).DeleteByImportJob(ctx, uid, jobID); err != nil {
			return err
		}
		for id := range touched {
			if err := ts.refreshPosition(ctx, uid, aid, id); err != nil {
				return err
			}
		}
		receipt.Undo = changes
		job.Reconciliation, err = json.Marshal(receipt)
		if err != nil {
			return err
		}
		job.UndoneAt, job.RowsUndone = &now, &result.RowsUndone
		if err := ts.jobRepo.Update(ctx, &job); err != nil {
			return err
		}
		result.UndoneAt = &now
		return nil
	})
	return &result, err
}

func (b accountBook) reverseChanges(receipt ImportReceipt, removed map[int64]bool, entries map[int64]BookedEntry, job model.IngestionJob) ([]OpeningChange, error) {
	var changes []OpeningChange
	for _, o := range b.Rows {
		if o.Kind != model.KindOpeningBalance {
			continue
		}
		v := OpeningChange{Revision: revision(o), AssetID: o.AssetID}
		_, anchor, protected := b.opening(o.AssetID)
		v.Start, v.Anchor = anchor, anchor
		changed := false
		for _, t := range b.Rows {
			if entries[t.ID].OpeningID != o.ID {
				// A sync may have extended the same opening after import.
				if t.AssetID == o.AssetID && t.Source == "plaid" && !t.Pending && beforeDay(t.TransactionDate, v.Start) {
					v.Start = t.TransactionDate
				}
				continue
			}
			if removed[t.ID] {
				v.After = v.After.Add(t.Amount)
				changed = true
			} else if beforeDay(t.TransactionDate, v.Start) {
				v.Start = t.TransactionDate
			}
		}
		for _, c := range receipt.Changes {
			if c.ID != o.ID || c.Proof == "" {
				continue
			}
			if o.UpdatedAt.After(*job.CompletedAt) || !o.Amount.Equal(c.After) || !o.TransactionDate.Equal(c.Start) {
				return nil, ErrDifferenceChanged
			}
			for _, d := range receipt.Booked {
				if d.OpeningID == o.ID && !removed[d.ID] {
					return nil, ErrDifferenceChanged
				}
			}
			for _, e := range b.Links {
				if e.AssetID == o.AssetID && e.Decision == "report" && e.JobID != nil && *e.JobID != job.ID && e.Posted.Equal(c.Start) && e.Amount.Equal(c.After) {
					return nil, ErrDifferenceChanged
				}
			}
			changed = true
			v.After, v.Start, v.Proof = c.Before, c.Day, c.Proof
			for _, adj := range c.Adjustments {
				if adj.Before.Equal(adj.After) {
					continue
				}
				t := b.row(adj.ID)
				if t == nil || !t.Amount.Equal(adj.After) || !t.TransactionDate.Equal(adj.Day) || t.UpdatedAt.After(*job.CompletedAt) {
					return nil, ErrDifferenceChanged
				}
				adj.Before, adj.After = adj.After, adj.Before
				v.Adjustments = append(v.Adjustments, adj)
			}
		}
		if !changed {
			continue
		}
		if protected && v.Proof == "" {
			return nil, ErrDifferenceChanged
		}

		for _, r := range b.Receipts {
			if r.Undone || r.JobID <= job.ID {
				continue
			}
			for _, c := range r.Changes {
				if c.ID == o.ID && c.Proof != "" {
					return nil, ErrDifferenceChanged
				}
			}
		}
		old := b.byAsset(o.AssetID)
		next := slices.DeleteFunc(slices.Clone(old), func(t model.Transaction) bool { return removed[t.ID] })
		for _, t := range old {
			v.Current = v.Current.Add(t.Amount)
		}
		for i, t := range next {
			if t.ID == o.ID {
				next[i].Amount, next[i].TransactionDate = v.After, v.Start
			}
			for _, adj := range v.Adjustments {
				if t.ID == adj.ID {
					next[i].Amount = adj.After
				}
			}
			v.Proposed = v.Proposed.Add(next[i].Amount)
		}
		for _, r := range b.Reports {
			if r.AssetID != o.AssetID {
				continue
			}
			var excluded []int64
			if r.CardResolution != nil {
				if r.CreatedAt.After(*job.CompletedAt) {
					return nil, ErrDifferenceChanged
				}
				excluded = r.CardResolution.Excluded
			}
			day := r.AsOf.UTC().Format(time.DateOnly)
			current, future := closedLedger(old, day, excluded), closedLedger(next, day, excluded)
			v.Effects = append(v.Effects, StatementEffect{Revision: Revision{ID: r.ID, Day: r.AsOf, Before: current, After: future}, Reported: r.ObservedQuantity, BeforeDifference: r.ObservedQuantity.Sub(current), Difference: r.ObservedQuantity.Sub(future)})
		}
		changes = append(changes, v)
	}
	return changes, nil
}
