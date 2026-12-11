// Package mcpservertest has in-memory credentials and synthetic reports for
// testing the MCP endpoint without a database or real financial data.
package mcpservertest

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/gregwym/offbook/backend/internal/mcpserver"
)

// Grants is an in-memory mcpserver.Grants. Like a real store, it keeps only
// the SHA-256 of each secret.
type Grants struct {
	mu         sync.Mutex
	nextID     int64
	bySum      map[[32]byte]int64
	grants     map[int64]mcpserver.Grant
	revoked    map[int64]bool
	forbidden  map[mcpserver.Ledger]bool
	resolveErr error
}

// NewGrants returns an empty credential store.
func NewGrants() *Grants {
	return &Grants{
		bySum:     map[[32]byte]int64{},
		grants:    map[int64]mcpserver.Grant{},
		revoked:   map[int64]bool{},
		forbidden: map[mcpserver.Ledger]bool{},
	}
}

// Issue creates a credential for one ledger and returns its secret, which
// the store does not keep.
func (g *Grants) Issue(l mcpserver.Ledger) (secret string, id int64) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		panic(err)
	}
	secret = "obk_mcp_" + base64.RawURLEncoding.EncodeToString(raw)
	g.mu.Lock()
	defer g.mu.Unlock()
	g.nextID++
	id = g.nextID
	g.bySum[sha256.Sum256([]byte(secret))] = id
	g.grants[id] = mcpserver.Grant{CredentialID: id, Ledger: l}
	return secret, id
}

// Revoke makes a credential invalid from the next request on.
func (g *Grants) Revoke(id int64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.revoked[id] = true
}

// SetAllowed sets whether credentials for l may still read it, as when a
// user leaves or rejoins a household.
func (g *Grants) SetAllowed(l mcpserver.Ledger, allowed bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.forbidden[l] = !allowed
}

// FailResolve makes Resolve return err, as when the store is down. nil
// restores normal behavior.
func (g *Grants) FailResolve(err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.resolveErr = err
}

// Resolve implements mcpserver.Grants.
func (g *Grants) Resolve(_ context.Context, secret string) (mcpserver.Grant, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.resolveErr != nil {
		return mcpserver.Grant{}, g.resolveErr
	}
	id, ok := g.bySum[sha256.Sum256([]byte(secret))]
	if !ok || g.revoked[id] {
		return mcpserver.Grant{}, mcpserver.ErrInvalidCredential
	}
	return g.grants[id], nil
}

// Authorize implements mcpserver.Grants.
func (g *Grants) Authorize(_ context.Context, gr mcpserver.Grant) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.revoked[gr.CredentialID] || g.forbidden[gr.Ledger] {
		return mcpserver.ErrNotAllowed
	}
	return nil
}

// Overview is a synthetic overview report.
type Overview struct {
	Ledger           string `json:"ledger"`
	Currency         string `json:"currency"`
	NetWorth         string `json:"net_worth"`
	NetWorthComplete bool   `json:"net_worth_complete"`
	Income           string `json:"income"`
	Spending         string `json:"spending"`
	AccountCount     int64  `json:"account_count"`
}

// Budgets is a synthetic month of budgets.
type Budgets struct {
	Month      string       `json:"month"`
	Budgets    []BudgetLine `json:"budgets"`
	TotalLimit string       `json:"total_limit"`
	TotalSpent string       `json:"total_spent"`
}

// BudgetLine is one category budget.
type BudgetLine struct {
	Category  string `json:"category"`
	Limit     string `json:"limit"`
	Spent     string `json:"spent"`
	Remaining string `json:"remaining"`
}

// Holdings is a synthetic set of positions.
type Holdings struct {
	Positions []Position `json:"positions"`
	Total     string     `json:"total"`
	Complete  bool       `json:"complete"`
}

// Position is one holding. Value is empty when Priced is false.
type Position struct {
	Symbol   string `json:"symbol"`
	Kind     string `json:"kind"`
	Quantity string `json:"quantity"`
	Value    string `json:"value"`
	Priced   bool   `json:"priced"`
}

// DataHealth is a synthetic data-health report.
type DataHealth struct {
	Accounts       []AccountHealth `json:"accounts"`
	UnpricedAssets []string        `json:"unpriced_assets"`
	NeedsAttention int             `json:"needs_attention"`
}

// AccountHealth is one account's freshness.
type AccountHealth struct {
	Account        string `json:"account"`
	LastSyncedOn   string `json:"last_synced_on"`
	NeedsAttention bool   `json:"needs_attention"`
}

// Book is every synthetic report of one ledger.
type Book struct {
	Overview   Overview
	Budgets    map[string]Budgets // keyed by YYYY-MM
	Holdings   Holdings
	DataHealth DataHealth
}

// CurrentMonth is the month Budgets reads when none is given.
const CurrentMonth = "2026-11"

// Reports serves fixed books by ledger and counts reads.
type Reports struct {
	Books map[mcpserver.Ledger]Book
	reads atomic.Int64
}

// Reads is how many reports were read.
func (r *Reports) Reads() int64 { return r.reads.Load() }

func (r *Reports) book(l mcpserver.Ledger) (Book, error) {
	r.reads.Add(1)
	b, ok := r.Books[l]
	if !ok {
		return Book{}, fmt.Errorf("no synthetic book for ledger %+v", l)
	}
	return b, nil
}

// Overview implements mcpserver.Reports.
func (r *Reports) Overview(_ context.Context, l mcpserver.Ledger) (Overview, error) {
	b, err := r.book(l)
	return b.Overview, err
}

// Budgets implements mcpserver.Reports.
func (r *Reports) Budgets(_ context.Context, l mcpserver.Ledger, month string) (Budgets, error) {
	b, err := r.book(l)
	if err != nil {
		return Budgets{}, err
	}
	if month == "" {
		month = CurrentMonth
	}
	if m, ok := b.Budgets[month]; ok {
		return m, nil
	}
	return Budgets{Month: month, Budgets: []BudgetLine{}, TotalLimit: "0.00", TotalSpent: "0.00"}, nil
}

// Holdings implements mcpserver.Reports.
func (r *Reports) Holdings(_ context.Context, l mcpserver.Ledger) (Holdings, error) {
	b, err := r.book(l)
	return b.Holdings, err
}

// DataHealth implements mcpserver.Reports.
func (r *Reports) DataHealth(_ context.Context, l mcpserver.Ledger) (DataHealth, error) {
	b, err := r.book(l)
	return b.DataHealth, err
}

// Personal and Household are the ledgers of the synthetic books.
var (
	Personal  = mcpserver.Ledger{UserID: 101}
	Household = mcpserver.Ledger{UserID: 101, HouseholdID: 7}
)

// NewReports returns synthetic books for Personal and Household. All values
// are made up.
func NewReports() *Reports {
	return &Reports{Books: map[mcpserver.Ledger]Book{
		Personal: {
			Overview: Overview{Ledger: "personal", Currency: "USD", NetWorth: "48210.55", NetWorthComplete: true,
				Income: "6200.00", Spending: "3187.25", AccountCount: 3},
			Budgets: map[string]Budgets{CurrentMonth: {Month: CurrentMonth, TotalLimit: "1300.00", TotalSpent: "1137.25",
				Budgets: []BudgetLine{
					{Category: "Groceries", Limit: "700.00", Spent: "612.35", Remaining: "87.65"},
					{Category: "Dining", Limit: "600.00", Spent: "524.90", Remaining: "75.10"},
				}}},
			Holdings: Holdings{Total: "30480.00", Complete: false, Positions: []Position{
				{Symbol: "SYNTH-ETF", Kind: "fund", Quantity: "120.5", Value: "30480.00", Priced: true},
				{Symbol: "SYNTH-COIN", Kind: "crypto", Quantity: "0.051234567890123456", Value: "", Priced: false},
			}},
			DataHealth: DataHealth{NeedsAttention: 1, UnpricedAssets: []string{"SYNTH-COIN"}, Accounts: []AccountHealth{
				{Account: "Synthetic Checking", LastSyncedOn: "2026-11-30", NeedsAttention: false},
				{Account: "Synthetic Card", LastSyncedOn: "2026-10-31", NeedsAttention: true},
			}},
		},
		Household: {
			Overview: Overview{Ledger: "household", Currency: "USD", NetWorth: "152004.10", NetWorthComplete: true,
				Income: "14100.00", Spending: "8020.40", AccountCount: 5},
			Budgets: map[string]Budgets{CurrentMonth: {Month: CurrentMonth, TotalLimit: "2500.00", TotalSpent: "2290.40",
				Budgets: []BudgetLine{
					{Category: "Groceries", Limit: "1400.00", Spent: "1311.15", Remaining: "88.85"},
					{Category: "Utilities", Limit: "1100.00", Spent: "979.25", Remaining: "120.75"},
				}}},
			Holdings: Holdings{Total: "91200.00", Complete: true, Positions: []Position{
				{Symbol: "SYNTH-INDEX", Kind: "fund", Quantity: "300", Value: "91200.00", Priced: true},
			}},
			DataHealth: DataHealth{NeedsAttention: 0, UnpricedAssets: []string{}, Accounts: []AccountHealth{
				{Account: "Shared Synthetic Checking", LastSyncedOn: "2026-11-30", NeedsAttention: false},
			}},
		},
	}}
}
