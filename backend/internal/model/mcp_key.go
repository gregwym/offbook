package model

import "time"

// MCPKey is one key that lets an AI client act as its user. Only the digest of
// the key is stored. CreatedAt is empty for a key from before keys had names.
type MCPKey struct {
	ID         int64      `json:"id"`
	UserID     int64      `json:"-"`
	Name       string     `json:"name"`
	KeyHash    string     `json:"-"`
	CreatedAt  *time.Time `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
}

func (MCPKey) TableName() string { return "mcp_keys" }
