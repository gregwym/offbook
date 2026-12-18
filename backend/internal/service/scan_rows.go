package service

import (
	"context"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

// ScanRow is local to the owner response. IDs are never included in model input.
// Keep both legs so the reader can check pairing independently of display groups.
type ScanRow struct {
	ID          int64   `json:"transaction_id"`
	Pair        *int64  `json:"pair_id,omitempty"`
	Status      string  `json:"status"`
	Current     string  `json:"current,omitempty"`
	Proposed    string  `json:"proposed,omitempty"`
	Reason      string  `json:"reason,omitempty"`
	Model       *string `json:"model,omitempty"`
	ModelReason string  `json:"model_reason,omitempty"`
}

func (b *patternBook) categoryPath(id int64) string {
	c := b.cats[id]
	if id == 0 {
		return ""
	}
	if parent := value(c.ParentID); parent != 0 {
		return b.cats[parent].Name + " › " + c.Name
	}
	return c.Name
}

func (b *patternBook) evaluatedRows() map[int64]ScanRow {
	out := map[int64]ScanRow{}
	for _, g := range b.groups {
		row := ScanRow{Status: "retained"}
		if v := g.verdict; v != nil {
			name := b.categoryPath(b.slugs[v.CategorySlug])
			if v.NewName != "" {
				name = v.NewName
				if v.Parent != "" {
					parent := v.Parent
					if id := b.slugs[parent]; id != 0 {
						parent = b.categoryPath(id)
					}
					name = parent + " › " + name
				}
			}
			row.Model = &name
			row.ModelReason = v.Reason
			if name == "" {
				row.Status = "no_model_suggestion"
			}
		} else if !g.eligible {
			row.Status = "not_eligible"
		}
		for _, r := range g.rows {
			out[r.before.ID] = row
		}
	}
	return out
}

func (s *CategorizationRuleService) finishScan(ctx context.Context, uid int64, b *patternBook, evaluated map[int64]ScanRow, res *ApplyResult) error {
	for _, g := range b.groups {
		for _, r := range g.rows {
			x := evaluated[r.before.ID]
			x.Reason = g.Reason
			switch {
			case g.ReviewOnly:
				x.Status = "review_only"
			case g.NoSuggestion:
				x.Status = "no_suggestion"
			case g.Create:
				x.Status = "proposed"
				x.Proposed = g.To
				if g.Parent != "" {
					x.Proposed = g.Parent + " › " + g.To
				}
			case g.ChangesCategory:
				x.Status = "proposed"
				x.Proposed = g.To
				if id, ok := b.findCategoryByName(g.To); ok {
					x.Proposed = b.categoryPath(id)
				}
			case x.Status == "":
				x.Status = "not_eligible"
			}
			evaluated[r.before.ID] = x
		}
	}
	var after int64
	for {
		page, err := s.txRepo.ListForCategorizationScope(ctx, uid, repository.CategorizationScopeAll, after, 1000)
		if err != nil {
			return err
		}
		if len(page) == 0 {
			return nil
		}
		for _, t := range page {
			x, ok := evaluated[t.ID]
			x.ID = t.ID
			x.Pair = t.TransferPairID
			x.Current = b.categoryPath(value(t.CategoryID))
			if !ok {
				switch {
				case t.Kind == model.KindOpeningBalance || t.Kind == model.KindAdjustment:
					x.Status = "system"
					x.Reason = "Opening balance or adjustment · not a classification flow"
				case b.transfer(value(t.CategoryID)):
					x.Status = "transfer"
					x.Reason = "Already filed under Transfer · excluded from spending and income"
				case t.HiddenAt != nil:
					x.Status = "hidden"
					x.Reason = "Hidden from reports"
				case t.RestoredAfterUserDeleteAt != nil:
					x.Status = "restored"
					x.Reason = "Restored after user delete · excluded from active scope"
				case t.Pending:
					x.Status = "pending_excluded"
					x.Reason = "Pending row without an analyzable name or outside active scope"
				case t.Kind == model.KindTradeLeg:
					x.Status = "unmatched_trade"
					x.Reason = "Unpaired or unscoped trade leg"
				default:
					x.Status = "outside_scope"
					x.Reason = "Outside active organization scope"
				}
			}
			res.ScanRows = append(res.ScanRows, x)
		}
		after = page[len(page)-1].ID
	}
}
