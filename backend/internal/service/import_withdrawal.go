package service

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// Undo belongs to the evidence being withdrawn. A transaction can outlive
// its creating import, and become removable only when its last source goes.
func (s *TransactionService) withdraw(ctx context.Context, a *model.Account, jobID int64) (*ImportHistoryEntry, error) {
	var result ImportHistoryEntry
	err := s.changeLedger(ctx, a.UserID, func(ts *TransactionService) error {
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
		settled := !model.IsPortfolioAccountType(a.AccountType)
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
		var vestingRefs []statementVestingRef
		if len(job.Extraction) > 0 {
			var ext ingestion.Extraction
			if err := json.Unmarshal(job.Extraction, &ext); err != nil {
				return err
			}
			if vestingRefs, err = statementVestingRefs(ctx, ts.db, uid, aid, jobID, ext); err != nil {
				return err
			}
		}
		entries := map[int64]BookedEntry{}
		for _, r := range b.Receipts {
			for _, d := range r.Booked {
				entries[d.ID] = d
			}
		}
		preserved := map[int64]bool{}
		affected := map[int64]bool{}
		holders := map[int64][]int64{} // the other imports that list an entry
		touched := map[int64]bool{}
		for _, e := range b.Links {
			for _, id := range e.Entries() {
				if e.JobID != nil && *e.JobID == jobID {
					affected[id] = true
				} else {
					preserved[id] = true
					if e.JobID != nil && !slices.Contains(holders[id], *e.JobID) {
						holders[id] = append(holders[id], *e.JobID)
					}
				}
			}
		}
		stated := map[int64]bool{}
		for _, o := range b.Reports {
			if o.ImportJobID != nil && *o.ImportJobID == jobID {
				stated[o.ID], touched[o.AssetID] = true, true
			}
		}
		for _, t := range b.Rows {
			if settled && t.Kind == model.KindAdjustment {
				continue // follows the statements that remain
			}
			if t.ImportJobID != nil && *t.ImportJobID == jobID {
				if t.Kind == model.KindAdjustment || t.Kind == model.KindOpeningBalance {
					return ErrDifferenceChanged
				}
				affected[t.ID] = true
			}
			if t.Kind == model.KindTradeLeg && t.TransferPairID != nil && affected[*t.TransferPairID] {
				affected[t.ID] = true
			}
			// What the owner did to an entry since then keeps it.
			d, ok := entries[t.ID]
			if !ok || !d.unedited(t) || (t.Kind != model.KindTradeLeg && t.TransferPairID != nil) {
				preserved[t.ID] = true
			}
		}
		// An entry a statement set aside still belongs to the import that made
		// it; withdrawing that import retires it instead of leaving the
		// statement to bring it back later.
		for _, t := range b.Aside {
			if t.ImportJobID != nil && *t.ImportJobID == jobID {
				affected[t.ID] = true
			}
			d, ok := entries[t.ID]
			if !ok || !d.unedited(t) || (t.Kind != model.KindTradeLeg && t.TransferPairID != nil) {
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
		for _, t := range b.Aside {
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
		var changes []OpeningChange
		if !settled {
			if changes, err = b.reverseChanges(receipt, removed, entries, job); err != nil {
				return err
			}
		}
		if !settled && later > 0 && (len(removed) > 0 || len(changes) > 0) {
			return ErrImportNotLatest
		}
		result.Changes = changes
		result.RowsUndone = len(receipt.Removed)
		result.Version = checksum(uid, aid, jobID, b, receipt.Removed, changes)
		preview := s.review.Preview
		if preview && !settled {
			return nil
		}
		if !preview && (s.review.Version != "" || len(changes) > 0) && s.review.Version != result.Version {
			return ErrDifferenceChanged
		}
		before, err := ts.repo.FoldQuantity(ctx, uid, aid, a.PrimaryQuoteAssetID)
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		if err := ts.db.Model(&model.SourceRecord{}).Where("user_id=? AND account_id=? AND job_id=?", uid, aid, jobID).Update("current", false).Error; err != nil {
			return err
		}
		if len(receipt.Removed) > 0 {
			res := ts.db.Unscoped().Model(&model.Transaction{}).Where("user_id=? AND account_id=? AND id IN ?", uid, aid, receipt.Removed).Updates(map[string]any{"deleted_at": now, "deleted_by": model.DeletedByImportUndo})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected != int64(len(receipt.Removed)) {
				return ErrDifferenceChanged
			}
		}
		for _, v := range changes {
			if err := ts.writeRevision(ctx, a, v); err != nil {
				return err
			}
			touched[v.AssetID] = true
		}
		if settled {
			// What only this statement called for goes with it.
			if err := dropEntries(ctx, ts.db, uid, slices.Collect(maps.Keys(stated)), model.DeletedByImportUndo); err != nil {
				return err
			}
		}
		if err := repository.NewBalanceObservationRepository(ts.db).DeleteByImportJob(ctx, uid, jobID); err != nil {
			return err
		}
		if loanAssets, err := deleteLoanImport(ctx, ts.db, uid, aid, jobID, holders); err != nil {
			return err
		} else {
			for _, id := range loanAssets {
				touched[id] = true
			}
		}
		if settled {
			if err := restoreOpening(ctx, ts.db, uid, aid, receipt.OpeningBefore); err != nil {
				return err
			}
		}
		standing := slices.DeleteFunc(slices.Clone(b.Receipts), func(r ImportReceipt) bool { return r.JobID == jobID })
		if len(vestingRefs) > 0 {
			keptVesting, err := standingStatementVesting(ctx, ts.db, uid, aid, jobID)
			if err != nil {
				return err
			}
			for _, v := range vestingRefs {
				if keptVesting[v] {
					continue
				}
				if err := ts.db.Where("user_id = ? AND account_id = ? AND asset_id = ? AND source = ? AND as_of = ?",
					uid, aid, v.AssetID, v.Source, v.AsOf).Delete(&model.HoldingVestingEvidence{}).Error; err != nil {
					return err
				}
			}
		}
		assets, err := settleAside(ctx, ts.db, uid, aid, standing)
		if err != nil {
			return err
		}
		for _, id := range assets {
			touched[id] = true
		}
		for id := range touched {
			if err := ts.refreshPosition(ctx, uid, aid, id); err != nil {
				return err
			}
		}
		if settled {
			// Without a file or a statement, the account is back to what the
			// bank and the owner report.
			if err := ts.db.Where(`user_id=? AND account_id=?
				AND NOT EXISTS (SELECT FROM ingestion_jobs j WHERE j.user_id=balance_anchors.user_id AND j.account_id=balance_anchors.account_id AND j.status='completed' AND j.undone_at IS NULL AND j.id<>?)
				AND NOT EXISTS (SELECT FROM account_balance_observations o WHERE o.account_id=balance_anchors.account_id AND o.asset_id=balance_anchors.asset_id AND o.source='statement')`,
				uid, aid, jobID).Delete(&model.BalanceAnchor{}).Error; err != nil {
				return err
			}
			if err := ts.db.Where(`user_id=? AND account_id=? AND source='manual' AND report_kind='opening'
				AND NOT EXISTS (SELECT FROM balance_anchors n WHERE n.observation_id=account_balance_observations.id)`,
				uid, aid).Delete(&model.AccountBalanceObservation{}).Error; err != nil {
				return err
			}
		}
		if preview {
			// The statements that remain decide the rest, so try it and see.
			after, err := ts.repo.FoldQuantity(ctx, uid, aid, a.PrimaryQuoteAssetID)
			if err != nil {
				return err
			}
			result.Balance = &BalanceChange{Before: before, After: after}
			return errPreviewed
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
	if errors.Is(err, errPreviewed) {
		err = nil
	}
	return &result, err
}

// unedited reports whether an entry is still as the import booked it.
func (d BookedEntry) unedited(t model.Transaction) bool {
	return t.UpdatedAt.Truncate(time.Microsecond).Equal(d.Updated.Truncate(time.Microsecond))
}

// errPreviewed takes back what a preview wrote.
var errPreviewed = errors.New("previewed")

func (b accountBook) reverseChanges(receipt ImportReceipt, removed map[int64]bool, entries map[int64]BookedEntry, job model.IngestionJob) ([]OpeningChange, error) {
	var changes []OpeningChange
	for _, o := range b.Rows {
		if o.Kind != model.KindOpeningBalance {
			continue
		}
		v := OpeningChange{Revision: revision(o), AssetID: o.AssetID, Symbol: b.Symbols[o.AssetID]}
		_, anchor, protected := b.opening(o.AssetID)
		v.Start, v.Anchor = b.openedOn(o), anchor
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
			for _, e := range b.Links {
				if e.AssetID == o.AssetID && e.Outcome == model.SourceReport && e.JobID != nil && *e.JobID != job.ID && e.BookedDate == c.Start.Format(time.DateOnly) && e.Amount.Equal(c.After) {
					return nil, ErrDifferenceChanged
				}
			}
			changed = true
			v.After, v.Start, v.Proof = c.Before, c.Day, c.Proof
			for _, d := range receipt.Booked {
				if d.OpeningID != o.ID || removed[d.ID] {
					continue
				}
				// The earlier opening held these shares. The bank reports them
				// too, so the entry stays and its amount comes off again.
				t := b.row(d.ID)
				if t == nil || !d.unedited(*t) {
					return nil, ErrDifferenceChanged
				}
				v.After = v.After.Sub(t.Amount)
				if beforeDay(t.TransactionDate, v.Start) {
					v.Start = t.TransactionDate
				}
			}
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

// statementVestingRef is the evidence key a statement import wrote for one
// reported asset and period end. Undo derives it from the staged extraction and
// that job's position observations, so the persisted import receipt format is
// unchanged.
type statementVestingRef struct {
	AssetID int64
	AsOf    time.Time
	Source  string
}

func statementVestingRefs(ctx context.Context, db *gorm.DB, uid, aid, jobID int64, ext ingestion.Extraction) ([]statementVestingRef, error) {
	if len(ext.Vesting) == 0 {
		return nil, nil
	}
	refs := []statementVestingRef{}
	for _, v := range ext.Vesting {
		for _, p := range ext.Positions {
			if p.Symbol != v.Symbol {
				continue
			}
			var assetIDs []int64
			if err := db.WithContext(ctx).Model(&model.AccountBalanceObservation{}).
				Where("user_id = ? AND account_id = ? AND import_job_id = ? AND source = ? AND report_kind = ? AND observed_quantity = ? AND as_of = ?",
					uid, aid, jobID, "statement", "position", p.Quantity, p.AsOf).
				Distinct().Pluck("asset_id", &assetIDs).Error; err != nil {
				return nil, err
			}
			for _, id := range assetIDs {
				refs = append(refs, statementVestingRef{AssetID: id, AsOf: v.AsOf.UTC(), Source: model.VestingSourceStatement})
			}
		}
	}
	return refs, nil
}

// standingStatementVesting lists evidence keys still backed by another
// completed import that has not been undone.
func standingStatementVesting(ctx context.Context, db *gorm.DB, uid, aid, jobID int64) (map[statementVestingRef]bool, error) {
	var jobs []model.IngestionJob
	if err := db.WithContext(ctx).Where("user_id = ? AND account_id = ? AND status = 'completed' AND undone_at IS NULL AND id <> ?", uid, aid, jobID).
		Find(&jobs).Error; err != nil {
		return nil, err
	}
	kept := map[statementVestingRef]bool{}
	for _, other := range jobs {
		if len(other.Extraction) == 0 {
			continue
		}
		var ext ingestion.Extraction
		if err := json.Unmarshal(other.Extraction, &ext); err != nil || len(ext.Vesting) == 0 {
			continue
		}
		refs, err := statementVestingRefs(ctx, db, uid, aid, other.ID, ext)
		if err != nil {
			return nil, err
		}
		for _, r := range refs {
			kept[r] = true
		}
	}
	return kept, nil
}
