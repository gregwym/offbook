package records

import (
	"encoding/json"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/service"
)

// Table is one kind of record a request can edit.
type Table struct {
	Name    string     `json:"table"`
	About   string     `json:"about"`
	Actions []string   `json:"actions"`
	Fields  []FieldDoc `json:"fields"`

	store   string // database table holding the record itself
	actions map[string]func(s *session, id int64, raw json.RawMessage) error
}

// Tables documents every editable table and its fields.
func Tables() []Table { return tables }

// actions are the operations a table supports; leave out the ones it does not.
type actions[F any] struct {
	create func(*session, F) error
	update func(*session, int64, F) error
	delete func(*session, int64, F) error
}

func define[F any](name, store, about string, do actions[F]) Table {
	t := Table{Name: name, About: about, Fields: fieldDocs[F](), store: store,
		actions: map[string]func(*session, int64, json.RawMessage) error{}}
	add := func(action string, run func(*session, int64, F) error) {
		t.Actions = append(t.Actions, action)
		t.actions[action] = func(s *session, id int64, raw json.RawMessage) error {
			fields, err := decode[F](raw, action)
			if err != nil {
				return err
			}
			return run(s, id, fields)
		}
	}
	if do.create != nil {
		add("create", func(s *session, _ int64, f F) error { return do.create(s, f) })
	}
	if do.update != nil {
		add("update", do.update)
	}
	if do.delete != nil {
		add("delete", do.delete)
	}
	return t
}

var tables = []Table{
	define("accounts", "accounts", "Your accounts. Balances follow from their entries; use balance_reports to report one.", actions[accountFields]{
		create: func(s *session, f accountFields) error {
			_, err := s.accounts.Create(s.ctx, s.userID, service.CreateAccountInput{
				Name: f.Name.Or(""), InstitutionSlug: f.Institution.Or(""), AccountType: f.Type.Or(""), Currency: f.Currency.Or(""),
				LastFour: f.LastFour.Value, IsActive: f.Active.Value, OpeningBalance: f.Opening.Or(Amount{}).Decimal,
			})
			return err
		},
		update: func(s *session, id int64, f accountFields) error {
			if f.LastFour.Cleared() {
				f.LastFour.Value = new("")
			}
			_, err := s.accounts.Update(s.ctx, s.userID, id, service.UpdateAccountInput{
				Name: f.Name.Value, InstitutionSlug: f.Institution.Value, AccountType: f.Type.Value, Currency: f.Currency.Value,
				LastFour: f.LastFour.Value, IsActive: f.Active.Value,
			})
			return err
		},
		delete: func(s *session, id int64, _ accountFields) error { return s.accounts.SoftDelete(s.ctx, s.userID, id) },
	}),
	define("transactions", "transactions", "Every ledger entry, including openings, adjustments and both sides of a trade. "+
		"To explain a difference in the reconciliation view, create an adjustment for that amount with its observation_id. "+
		"Bank sync keeps an opening you set, but can replace the amount or dates of an entry the bank still reports.", actions[transactionFields]{
		create: func(s *session, f transactionFields) error {
			row, err := s.transactions.Create(s.ctx, s.userID, service.CreateTransactionInput{
				AccountID: f.AccountID.Or(0), AssetID: f.AssetID.Value, Kind: f.Kind.Or(""), ObservationID: f.ObservationID.Value,
				CategoryID: f.CategoryID.Value, Amount: f.Amount.Or(Amount{}).Decimal, Description: f.Description.Value,
				MerchantName: f.Merchant.Value, TransactionDate: f.Date.Or(Date{}).Time, PostedDate: day(f.Posted), Notes: f.Notes.Value,
			})
			if err != nil {
				return err
			}
			rest := transactionFields{Tags: f.Tags, Hidden: f.Hidden, Splits: f.Splits}
			return updateTransaction(s, row.ID, rest)
		},
		update: updateTransaction,
		delete: func(s *session, id int64, _ transactionFields) error {
			return s.transactions.SoftDelete(s.ctx, s.userID, id)
		},
	}),
	define("trades", "transactions", "A purchase or sale: one entry for the security and one for the cash. Deleting either side deletes the trade.", actions[tradeFields]{
		create: func(s *session, f tradeFields) error {
			_, err := s.trades.Record(s.ctx, s.userID, f.AccountID.Or(0), service.RecordTradeInput{
				Kind: f.Side.Or(""), AssetID: f.AssetID.Or(0), Quantity: f.Quantity.Or(Amount{}).Decimal,
				Price: f.Price.Or(Amount{}).Decimal, TradeDate: f.Date.Or(Date{}).Time, Notes: f.Notes.Value,
			})
			return err
		},
		delete: func(s *session, id int64, _ tradeFields) error { return s.trades.Delete(s.ctx, s.userID, id) },
	}),
	define("balance_reports", "account_balance_observations", "What an account held at a moment, used to check the ledger. The first report also sets the opening balance.", actions[reportFields]{
		create: func(s *session, f reportFields) error {
			_, err := s.accounts.UpdateBalance(s.ctx, s.userID, f.AccountID.Or(0), service.UpdateBalanceInput{
				Balance: f.Balance.Or(Amount{}).Decimal, AsOf: day(f.AsOf),
			})
			return err
		},
		update: func(s *session, id int64, f reportFields) error {
			set := map[string]any{}
			if f.Balance.Set {
				set["observed_quantity"] = f.Balance.Value.Decimal
			}
			if f.AsOf.Set {
				set["as_of"] = f.AsOf.Value.Time
			}
			if len(set) == 0 {
				return nil
			}
			if err := one(s.owned("account_balance_observations", id).Updates(set)); err != nil {
				return err
			}
			o, err := s.report(id)
			if err != nil {
				return err
			}
			return s.settle(balanceKey{o.UserID, o.AccountID, o.AssetID})
		},
		delete: func(s *session, id int64, _ reportFields) error {
			o, err := s.report(id)
			if err != nil {
				return err
			}
			return service.RemoveReport(s.ctx, s.tx, s.userID, o)
		},
	}),
	define("categories", "categories", "The shared category list. Only an administrator can change it.", actions[categoryFields]{
		create: func(s *session, f categoryFields) error {
			_, err := s.categories.Create(s.ctx, s.userID, service.CreateCategoryInput{Name: f.Name.Or(""), ParentID: f.ParentID.Value})
			return err
		},
		update: func(s *session, id int64, f categoryFields) error {
			_, err := s.categories.Update(s.ctx, s.userID, id, service.UpdateCategoryInput{Name: f.Name.Value, SetParent: f.ParentID.Set, ParentID: f.ParentID.Value})
			return err
		},
		delete: func(s *session, id int64, f categoryFields) error {
			_, err := s.categories.Delete(s.ctx, s.userID, id, f.ReplaceWith.Value)
			return err
		},
	}),
	define("categorization_rules", "categorization_rules", "Rules for new entries. Give a pattern or an asset, and at least one thing to do.", actions[ruleFields]{
		create: func(s *session, f ruleFields) error {
			_, err := s.rules.Create(s.ctx, s.userID, service.CreateRuleInput{
				Pattern: f.Pattern.Or(""), MatchType: f.MatchType.Or("contains"), CategoryID: f.CategoryID.Value, AssetID: f.AssetID.Value,
				RenameMerchant: f.Rename.Value, HideMatches: f.Hide.Or(false), AddTags: f.Tags.Or(nil),
				AccountID: f.AccountID.Value, AmountMin: exact(f.Min), AmountMax: exact(f.Max), Priority: f.Priority.Or(0), IsActive: f.Active.Value,
			})
			return err
		},
		update: func(s *session, id int64, f ruleFields) error {
			if f.Rename.Cleared() {
				f.Rename.Value = new("")
			}
			_, err := s.rules.Update(s.ctx, s.userID, id, service.UpdateRuleInput{
				Pattern: f.Pattern.Value, MatchType: f.MatchType.Value,
				CategoryID: f.CategoryID.Value, ClearCategoryID: f.CategoryID.Cleared(),
				AssetID: f.AssetID.Value, ClearAssetID: f.AssetID.Cleared(),
				RenameMerchant: f.Rename.Value, HideMatches: f.Hide.Value, AddTags: f.Tags.Value,
				AccountID: f.AccountID.Value, ClearAccountID: f.AccountID.Cleared(),
				AmountMin: exact(f.Min), ClearAmountMin: f.Min.Cleared(), AmountMax: exact(f.Max), ClearAmountMax: f.Max.Cleared(),
				Priority: f.Priority.Value, IsActive: f.Active.Value,
			})
			return err
		},
		delete: func(s *session, id int64, _ ruleFields) error { return s.rules.SoftDelete(s.ctx, s.userID, id) },
	}),
	define("budgets", "budgets", "Your budgets and the ones your household shares. A new amount applies from the current period on.", actions[budgetFields]{
		create: func(s *session, f budgetFields) error {
			owner, err := s.newPlan(f.Shared.Or(false))
			if err != nil {
				return err
			}
			_, err = s.budgets.Create(s.ctx, owner, service.CreateBudgetInput{
				CategoryID: f.CategoryID.Or(0), Period: f.Period.Or("monthly"), Amount: f.Amount.Or(Amount{}).Decimal,
				Rollover: f.Rollover.Value, RolloverStart: exact(f.RolloverStart), IsActive: f.Active.Value,
			})
			return err
		},
		update: func(s *session, id int64, f budgetFields) error {
			owner, err := s.plan("budgets", id)
			if err != nil {
				return err
			}
			_, err = s.budgets.Update(s.ctx, owner, id, service.UpdateBudgetInput{
				CategoryID: f.CategoryID.Value, Period: f.Period.Value, Amount: exact(f.Amount),
				Rollover: f.Rollover.Value, RolloverStart: exact(f.RolloverStart), IsActive: f.Active.Value,
			})
			return err
		},
		delete: func(s *session, id int64, _ budgetFields) error {
			owner, err := s.plan("budgets", id)
			if err != nil {
				return err
			}
			return s.budgets.SoftDelete(s.ctx, owner, id)
		},
	}),
	define("savings_goals", "savings_goals", "Your savings goals and the ones your household shares.", actions[goalFields]{
		create: func(s *session, f goalFields) error {
			owner, err := s.newPlan(f.Shared.Or(false))
			if err != nil {
				return err
			}
			row, err := s.goals.Create(s.ctx, owner, service.CreateGoalInput{
				Name: f.Name.Or(""), TargetAmount: f.Target.Or(Amount{}).Decimal, TargetDate: day(f.Date), AccountID: f.AccountID.Value,
			})
			if err != nil || !f.Contribute.Set {
				return err
			}
			_, err = s.goals.Contribute(s.ctx, owner, row.ID, f.Contribute.Value.Decimal, s.userID)
			return err
		},
		update: func(s *session, id int64, f goalFields) error {
			owner, err := s.plan("savings_goals", id)
			if err != nil {
				return err
			}
			_, err = s.goals.Update(s.ctx, owner, id, service.UpdateGoalInput{
				Name: f.Name.Value, TargetAmount: exact(f.Target), TargetDate: day(f.Date), ClearTargetDate: f.Date.Cleared(),
				AccountID: f.AccountID.Value, ClearAccountID: f.AccountID.Cleared(),
			})
			if err != nil || !f.Contribute.Set {
				return err
			}
			_, err = s.goals.Contribute(s.ctx, owner, id, f.Contribute.Value.Decimal, s.userID)
			return err
		},
		delete: func(s *session, id int64, _ goalFields) error {
			owner, err := s.plan("savings_goals", id)
			if err != nil {
				return err
			}
			return s.goals.SoftDelete(s.ctx, owner, id)
		},
	}),
}

type accountFields struct {
	Name        Field[string] `json:"name" use:"create update required"`
	Institution Field[string] `json:"institution_slug" use:"create update required" about:"Short lowercase bank name, such as chase."`
	Type        Field[string] `json:"account_type" use:"create update required" about:"checking, savings, credit_card, loan, investment, crypto, cash or other."`
	Currency    Field[string] `json:"currency" about:"Three-letter code; USD when left out."`
	LastFour    Field[string] `json:"last_four" use:"create update null"`
	Active      Field[bool]   `json:"is_active" about:"false hides the account from every view and total while its bank keeps syncing; true shows it again."`
	Opening     Field[Amount] `json:"opening_balance" use:"create" about:"What the account holds today. Debts are negative."`
}

type transactionFields struct {
	AccountID     Field[int64]    `json:"account_id" use:"create update required"`
	Amount        Field[Amount]   `json:"amount" use:"create update required" about:"Money or units in are positive, out are negative."`
	Date          Field[Date]     `json:"transaction_date" use:"create update required"`
	Posted        Field[Date]     `json:"posted_date" use:"create update null"`
	Kind          Field[string]   `json:"kind" about:"flow (the default), adjustment or opening_balance."`
	AssetID       Field[int64]    `json:"asset_id" about:"Defaults to the account's currency."`
	Merchant      Field[string]   `json:"merchant_name" use:"create update null" about:"Null returns to the bank's name."`
	Description   Field[string]   `json:"description"`
	Notes         Field[string]   `json:"notes" use:"create update null"`
	Tags          Field[[]string] `json:"tags" about:"Replaces all tags."`
	CategoryID    Field[int64]    `json:"category_id" use:"create update null"`
	Splits        Field[[]Split]  `json:"splits" about:"Replaces all splits; they add up to the amount. An empty list removes them."`
	Hidden        Field[bool]     `json:"hidden" about:"Leaves the entry out of spending and income."`
	ObservationID Field[int64]    `json:"observation_id" use:"create update null" about:"The balance report this opening or adjustment explains."`
}

// Split gives part of an entry its own category.
type Split struct {
	CategoryID *int64  `json:"category_id"`
	Amount     Amount  `json:"amount"`
	Note       *string `json:"note"`
}

type tradeFields struct {
	AccountID Field[int64]  `json:"account_id" use:"create required"`
	Side      Field[string] `json:"side" use:"create required" about:"buy or sell."`
	AssetID   Field[int64]  `json:"asset_id" use:"create required" about:"The security. IDs are in the assets view."`
	Quantity  Field[Amount] `json:"quantity" use:"create required" about:"Always positive."`
	Price     Field[Amount] `json:"price" use:"create required" about:"Per unit, in the account's currency."`
	Date      Field[Date]   `json:"trade_date" use:"create required"`
	Notes     Field[string] `json:"notes" use:"create"`
}

type reportFields struct {
	AccountID Field[int64]  `json:"account_id" use:"create required"`
	Balance   Field[Amount] `json:"balance" use:"create update required" about:"Debts are negative."`
	AsOf      Field[Date]   `json:"as_of" about:"Today when left out."`
}

type categoryFields struct {
	Name        Field[string] `json:"name" use:"create update required"`
	ParentID    Field[int64]  `json:"parent_id" use:"create update null" about:"A top-level category; null makes this one top-level."`
	ReplaceWith Field[int64]  `json:"replace_with" use:"delete null" about:"Moves everything in the deleted category here; without it, entries become uncategorized."`
}

type ruleFields struct {
	Pattern    Field[string]   `json:"pattern"`
	MatchType  Field[string]   `json:"match_type" about:"contains (the default), exact or regex."`
	AssetID    Field[int64]    `json:"asset_id" use:"create update null"`
	AccountID  Field[int64]    `json:"account_id" use:"create update null"`
	Min        Field[Amount]   `json:"amount_min" use:"create update null" about:"Compared with the amount without its sign."`
	Max        Field[Amount]   `json:"amount_max" use:"create update null"`
	CategoryID Field[int64]    `json:"category_id" use:"create update null"`
	Rename     Field[string]   `json:"rename_merchant" use:"create update null"`
	Tags       Field[[]string] `json:"add_tags"`
	Hide       Field[bool]     `json:"hide_matches"`
	Priority   Field[int]      `json:"priority" about:"Higher runs first."`
	Active     Field[bool]     `json:"is_active"`
}

type budgetFields struct {
	Shared        Field[bool]   `json:"shared" use:"create" about:"For the whole household instead of only you."`
	CategoryID    Field[int64]  `json:"category_id" use:"create update required"`
	Amount        Field[Amount] `json:"amount" use:"create update required"`
	Period        Field[string] `json:"period" about:"monthly (the default), weekly or annual."`
	Rollover      Field[bool]   `json:"rollover" about:"Carries unspent money into the next period."`
	RolloverStart Field[Amount] `json:"rollover_start"`
	Active        Field[bool]   `json:"is_active"`
}

type goalFields struct {
	Shared     Field[bool]   `json:"shared" use:"create" about:"For the whole household instead of only you."`
	Name       Field[string] `json:"name" use:"create update required"`
	Target     Field[Amount] `json:"target_amount" use:"create update required"`
	Date       Field[Date]   `json:"target_date" use:"create update null"`
	AccountID  Field[int64]  `json:"account_id" use:"create update null"`
	Contribute Field[Amount] `json:"contribute" about:"Adds to the saved amount, or takes out when negative."`
}

// updateTransaction removes the old splits first, because they have to match
// the old amount, and writes the new ones last.
func updateTransaction(s *session, id int64, f transactionFields) error {
	if f.Splits.Set {
		if _, err := s.transactions.ReplaceSplits(s.ctx, s.userID, id, nil); err != nil {
			return err
		}
	}
	in := service.UpdateTransactionInput{
		AccountID: f.AccountID.Value, AssetID: f.AssetID.Value, Kind: f.Kind.Value, ObservationID: f.ObservationID.Value,
		CategoryID: f.CategoryID.Value, ClearCategory: f.CategoryID.Cleared(), Amount: exact(f.Amount), Description: f.Description.Value,
		MerchantName: f.Merchant.Value, TransactionDate: day(f.Date), PostedDate: day(f.Posted), Notes: f.Notes.Value,
		Hidden: f.Hidden.Value, Tags: f.Tags.Value,
	}
	// The service spells "clear" as an empty value.
	if f.Merchant.Cleared() {
		in.MerchantName = new("")
	}
	if f.Notes.Cleared() {
		in.Notes = new("")
	}
	if f.Posted.Cleared() {
		in.PostedDate = new(time.Time{})
	}
	if f.ObservationID.Cleared() {
		in.ObservationID = new(int64(0))
	}
	if _, err := s.transactions.Update(s.ctx, s.userID, id, in); err != nil {
		return err
	}
	if len(f.Splits.Or(nil)) == 0 {
		return nil
	}
	lines := make([]service.SplitInput, 0, len(*f.Splits.Value))
	for _, line := range *f.Splits.Value {
		lines = append(lines, service.SplitInput{CategoryID: line.CategoryID, Amount: line.Amount.Decimal, Note: line.Note})
	}
	_, err := s.transactions.ReplaceSplits(s.ctx, s.userID, id, lines)
	return err
}

func day(f Field[Date]) *time.Time {
	if f.Value == nil {
		return nil
	}
	return &f.Value.Time
}

func exact(f Field[Amount]) *decimal.Decimal {
	if f.Value == nil {
		return nil
	}
	return &f.Value.Decimal
}
