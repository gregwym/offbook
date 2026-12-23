package plaid

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/gregwym/offbook/backend/internal/repository/sources"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

type SavedOriginal struct {
	sources.Listed
	Fields   any             `json:"fields,omitempty"`
	Security *sourceSecurity `json:"security,omitempty"`
	Entries  []sources.Entry `json:"offbook_entries"`
}

// Original projects the authorized saved original into source-only fields.
// The same stored evidence remains the source of truth for the web details.
func (s *SourceService) Original(ctx context.Context, userID, accountID, rowID int64) (SavedOriginal, error) {
	detail, err := s.Find(ctx, userID, accountID, rowID)
	if err != nil {
		return SavedOriginal{}, err
	}
	detail.FirstSeenAt = detail.FirstSeenAt.UTC()
	detail.LastSeenAt = detail.LastSeenAt.UTC()
	out := SavedOriginal{Listed: detail.Listed, Entries: detail.Entries}
	if detail.Payload == "" {
		return out, nil
	}
	switch detail.Product {
	case "": // one line of a file
		out.Fields = &ingestion.ParsedRow{}
	case "bank":
		if detail.Event == "removed" {
			out.Fields = &struct {
				AccountID     string `json:"account_id"`
				TransactionID string `json:"transaction_id"`
			}{}
		} else {
			out.Fields = &sourceTransaction{}
		}
	case "investment":
		out.Fields = &sourceInvestmentTransaction{}
	default:
		return SavedOriginal{}, errors.New("unrecognized source product")
	}
	if err := json.Unmarshal([]byte(detail.Payload), out.Fields); err != nil {
		return SavedOriginal{}, err
	}
	if detail.Security != "" {
		var security sourceSecurity
		if err := json.Unmarshal([]byte(detail.Security), &security); err != nil {
			return SavedOriginal{}, err
		}
		out.Security = &security
	}
	return out, nil
}
