package model

import "time"

// AccountIdentity holds who an account belongs to and its full numbers. It has
// its own table, so reading or changing an account never carries these fields
// along; only the owner's account form asks for them.
type AccountIdentity struct {
	AccountID     int64     `gorm:"primaryKey;autoIncrement:false" json:"-"`
	HolderName    string    `json:"holder_name"`
	AccountNumber string    `json:"account_number"`
	RoutingNumber string    `json:"routing_number"`
	Address       string    `json:"address"`
	UpdatedAt     time.Time `json:"-"`
}

// AccountIdentityChanges names the fields to save. A missing field stays as it
// is, and an empty one is cleared.
type AccountIdentityChanges struct {
	HolderName    *string `json:"holder_name"`
	AccountNumber *string `json:"account_number"`
	RoutingNumber *string `json:"routing_number"`
	Address       *string `json:"address"`
}
