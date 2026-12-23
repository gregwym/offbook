package sources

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
	var row record
	err := r.db.WithContext(ctx).Model(&record{}).Select("payload").Where("user_id = ? AND id = ? AND product = 'bank'", userID, rowID).Take(&row).Error
	return row.Payload, err
}

// FillDescription runs under the owner's ledger lock. The stored
// payload stays exactly as Plaid sent it.
func (r *Repository) FillDescription(ctx context.Context, userID, accountID, rowID int64, text string) (bool, error) {
	if strings.TrimSpace(text) == "" {
		return false, nil
	}
	var row record
	err := r.db.WithContext(ctx).Where("user_id = ? AND account_id = ? AND id = ? AND product = 'bank' AND event IN ('added','modified')",
		userID, accountID, rowID).Take(&row).Error
	if err != nil {
		return false, err
	}
	if row.Payload == "" {
		return false, errors.New("missing original bank payload")
	}
	old, err := OriginalDescription(row.Payload)
	if err != nil || old != "" || row.OriginalDescription != nil {
		return false, err
	}
	return true, r.db.WithContext(ctx).Model(&record{}).Where("id = ?", row.ID).
		Updates(map[string]any{"original_description": text, "original_description_at": time.Now().UTC()}).Error
}
