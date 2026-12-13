package plaidsource

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

const HistoryCapture = "history_capture"

type BankDescription struct {
	Text       string    `json:"text"`
	ReceivedAt time.Time `json:"received_at"`
}

func OriginalDescription(payload string) (string, error) {
	var original struct {
		Description string `json:"original_description"`
	}
	if err := json.Unmarshal([]byte(payload), &original); err != nil {
		return "", err
	}
	if strings.TrimSpace(original.Description) == "" {
		return "", nil
	}
	return original.Description, nil
}

func (r *Repository) BankPayload(ctx context.Context, userID, rowID int64) (string, error) {
	var row Row
	if err := r.db.WithContext(ctx).Select("id").Where("user_id = ? AND id = ? AND product = 'bank'", userID, rowID).Take(&row).Error; err != nil {
		return "", err
	}
	return r.pii.Get(ctx, piiEntity, row.ID, "payload")
}

// FillDescription runs under the owner's ledger lock. Keep the exact bytes
// used to book the transaction and its correction receipt together.
func (r *Repository) FillDescription(ctx context.Context, userID, accountID, rowID int64, text string, write bool) (bool, error) {
	if strings.TrimSpace(text) == "" {
		return false, nil
	}
	var row Row
	err := r.db.WithContext(ctx).Where("user_id = ? AND account_id = ? AND id = ? AND product = 'bank' AND event IN ('added','modified')",
		userID, accountID, rowID).Take(&row).Error
	if err != nil {
		return false, err
	}
	fields, err := r.pii.GetAll(ctx, piiEntity, row.ID)
	if err != nil {
		return false, err
	}
	if fields["payload"] == "" {
		return false, errors.New("missing original bank payload")
	}
	old, err := OriginalDescription(fields["payload"])
	if err != nil || old != "" || fields["original_description"] != "" {
		return false, err
	}
	if write {
		err = r.pii.Set(ctx, piiEntity, row.ID, "original_description", text)
	}
	return true, err
}
