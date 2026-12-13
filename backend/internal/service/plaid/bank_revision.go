package plaid

import (
	"context"
	"encoding/json"
	"slices"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository/plaidsource"
)

// Legacy payloads can represent a missing description three ways. Check
// each against the retained digest without changing any original bytes.
func matchesBankRevision(payload json.RawMessage, saved string) (bool, error) {
	digest, err := providerPayloadDigest(payload, nil)
	if err != nil || digest == saved {
		return digest == saved, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(payload, &fields); err != nil {
		return false, err
	}
	for _, missing := range []string{"", "null", `""`} {
		if missing == "" {
			delete(fields, "original_description")
		} else {
			fields["original_description"] = json.RawMessage(missing)
		}
		candidate, err := json.Marshal(fields)
		if err != nil {
			return false, err
		}
		digest, err := providerPayloadDigest(candidate, nil)
		if err != nil || digest == saved {
			return digest == saved, err
		}
	}
	return false, nil
}

// Keep failed-row retries and the stored source on the same digest. Only
// the effective booking may suppress a modification. Returning to a prior
// amount after a correction is a real update.
func matchBankSources(ctx context.Context, tx *gorm.DB, item *model.PlaidItem, sources []*sourceCapture) error {
	ids := make([]string, 0, len(sources))
	modifications := make(map[bankProviderKey]int)
	for _, src := range sources {
		if src.row.Product == "bank" && src.row.Event != "removed" {
			ids = append(ids, src.row.ProviderID)
			if src.row.Event == "modified" {
				modifications[bankProviderKey{src.row.ProviderAccountID, src.row.ProviderID}]++
			}
		}
	}
	if len(ids) == 0 {
		return nil
	}
	revisions := make(map[bankProviderKey][]plaidsource.Row)
	slices.Sort(ids)
	for chunk := range slices.Chunk(slices.Compact(ids), 500) {
		var rows []plaidsource.Row
		if err := tx.WithContext(ctx).Where("user_id = ? AND plaid_item_id = ? AND product = 'bank' AND provider_id IN ?", item.UserID, item.ID, chunk).
			Order("COALESCE(replay_seen_at, first_seen_at) DESC, id DESC").Find(&rows).Error; err != nil {
			return err
		}
		for _, row := range rows {
			key := bankProviderKey{row.ProviderAccountID, row.ProviderID}
			revisions[key] = append(revisions[key], row)
		}
	}
	for _, src := range sources {
		if src.row.Product != "bank" || src.row.Event == "removed" {
			continue
		}
		key := bankProviderKey{src.row.ProviderAccountID, src.row.ProviderID}
		if len(revisions[key]) == 0 {
			continue
		}
		incoming, err := src.digest()
		if err != nil {
			return err
		}
		for i, old := range revisions[key] {
			match, err := matchesBankRevision(src.payload, old.PayloadDigest)
			if err != nil {
				return err
			}
			if !match {
				continue
			}
			if incoming == old.PayloadDigest && old.Reason != plaidsource.HistoryCapture {
				break
			}
			src.row.PayloadDigest = old.PayloadDigest
			src.prior = &old
			// If this drain changes the same transaction more than once,
			// a return to the starting revision must still be applied.
			src.current = i == 0 && old.Outcome == "booked" && old.TransactionID != nil && modifications[key] <= 1
			break
		}
	}
	return nil
}

func (s *sourceCapture) alreadyBooked(entry model.Transaction) bool {
	return s != nil && s.current && s.prior.AccountID != nil && *s.prior.AccountID == entry.AccountID &&
		*s.prior.TransactionID == entry.ID && !entry.DeletedAt.Valid
}

func (s *sourceCapture) digest() (string, error) {
	if s.row.PayloadDigest != "" {
		return s.row.PayloadDigest, nil
	}
	return providerPayloadDigest(s.payload, s.security)
}
