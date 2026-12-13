package plaid

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"slices"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository/plaidsource"
)

// Compare both versions without the optional memo. Keep exact decimals
// and all other fields, including nested provider data.
func matchesBankRevision(payload, saved json.RawMessage) (bool, error) {
	var versions [2]map[string]any
	for i, raw := range []json.RawMessage{payload, saved} {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		if err := dec.Decode(&versions[i]); err != nil {
			return false, err
		}
		delete(versions[i], "original_description")
	}
	return reflect.DeepEqual(versions[0], versions[1]), nil
}

func (s *sourceCapture) matchesRevision(ctx context.Context, repo *plaidsource.Repository, old plaidsource.Row, digest string) (bool, error) {
	if digest == old.PayloadDigest {
		return true, nil
	}
	saved, err := repo.BankPayload(ctx, old.UserID, old.ID)
	if err != nil {
		return false, err
	}
	return matchesBankRevision(s.payload, json.RawMessage(saved))
}

// Keep failed-row retries and the stored source on the same digest. Only
// the effective booking may suppress a modification. Returning to a prior
// amount after a correction is a real update.
func matchBankSources(ctx context.Context, tx *gorm.DB, item *model.PlaidItem, sources []*sourceCapture) error {
	ids := make([]string, 0, len(sources))
	for _, src := range sources {
		if src.row.Product == "bank" && src.row.Event != "removed" {
			ids = append(ids, src.row.ProviderID)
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
	repo := plaidsource.New(tx)
	changed := make(map[bankProviderKey]bool)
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
			match, err := src.matchesRevision(ctx, repo, old, incoming)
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
			src.current = i == 0 && old.Outcome == "booked" && old.TransactionID != nil && !changed[key]
			break
		}
		// After an actual correction, returning to the opening revision
		// within this drain is another correction.
		if src.row.Event == "modified" && !src.current {
			changed[key] = true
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
