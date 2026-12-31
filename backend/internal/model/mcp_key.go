package model

import (
	"database/sql/driver"
	"encoding/json"
	"time"

	"github.com/lib/pq"
)

// MCPKey is one key that lets an AI client act as its user. Only the digest of
// the key is stored. CreatedAt is empty for a key from before keys had names.
type MCPKey struct {
	ID         int64      `json:"id"`
	UserID     int64      `json:"-"`
	Name       string     `json:"name"`
	KeyHash    string     `json:"-"`
	Scopes     Scopes     `gorm:"type:text[]" json:"scopes"`
	CreatedAt  *time.Time `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
}

func (MCPKey) TableName() string { return "mcp_keys" }

// Scopes are the "<book>:<category>" grants of a limited key, stored as
// Postgres TEXT[]. Empty is full access, stored as SQL NULL and shown as [].
type Scopes []string

func (s Scopes) Value() (driver.Value, error) {
	if len(s) == 0 {
		return nil, nil
	}
	return pq.StringArray(s).Value()
}

func (s *Scopes) Scan(src any) error {
	if src == nil {
		*s = nil
		return nil
	}
	var a pq.StringArray
	if err := a.Scan(src); err != nil {
		return err
	}
	*s = Scopes(a)
	return nil
}

func (s Scopes) MarshalJSON() ([]byte, error) {
	if len(s) == 0 {
		return []byte("[]"), nil
	}
	return json.Marshal([]string(s))
}
