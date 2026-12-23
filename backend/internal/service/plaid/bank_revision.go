package plaid

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"slices"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository/sources"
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

func (s *sourceCapture) matchesRevision(ctx context.Context, repo *sources.Repository, old model.SourceRecord, digest string) (bool, error) {
	if digest == old.Digest {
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
func matchBankSources(ctx context.Context, tx *gorm.DB, item *model.PlaidItem, captures []*sourceCapture) error {
	ids := make([]string, 0, len(captures))
	for _, src := range captures {
		if src.row.Product == "bank" && src.row.Event != "removed" {
			ids = append(ids, src.row.SourceKey)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	revisions := make(map[bankProviderKey][]model.SourceRecord)
	slices.Sort(ids)
	for chunk := range slices.Chunk(slices.Compact(ids), 500) {
		var rows []model.SourceRecord
		if err := tx.WithContext(ctx).Where("user_id = ? AND plaid_item_id = ? AND product = 'bank' AND source_key IN ? AND digest <> 'no_original'", item.UserID, item.ID, chunk).
			Order("COALESCE(replay_seen_at, first_seen_at) DESC, id DESC").Find(&rows).Error; err != nil {
			return err
		}
		for _, row := range rows {
			key := bankProviderKey{row.ProviderAccountID, row.SourceKey}
			revisions[key] = append(revisions[key], row)
		}
	}
	repo := sources.New(tx)
	changed := make(map[bankProviderKey]bool)
	for _, src := range captures {
		if src.row.Product != "bank" || src.row.Event == "removed" {
			continue
		}
		key := bankProviderKey{src.row.ProviderAccountID, src.row.SourceKey}
		if len(revisions[key]) == 0 {
			continue
		}
		incoming, err := src.digest()
		if err != nil {
			return err
		}
		src.revised = true
		for i, old := range revisions[key] {
			match, err := src.matchesRevision(ctx, repo, old, incoming)
			if err != nil {
				return err
			}
			if !match {
				continue
			}
			src.row.Digest = old.Digest
			src.prior = &old
			src.revised = false
			src.unchanged = i == 0 && old.Outcome == model.SourceBooked && old.TransactionID != nil && !changed[key]
			break
		}
		// After an actual correction, returning to the opening revision
		// within this drain is another correction.
		if src.row.Event == "modified" && !src.unchanged {
			changed[key] = true
		}
	}
	return nil
}

func (s *sourceCapture) alreadyBooked(entry model.Transaction) bool {
	return s.unchanged && *s.prior.TransactionID == entry.ID && !entry.DeletedAt.Valid
}

func (s *sourceCapture) digest() (string, error) {
	if s.row.Digest != "" {
		return s.row.Digest, nil
	}
	return providerPayloadDigest(s.payload, s.security)
}
