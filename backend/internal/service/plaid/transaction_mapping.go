package plaid

import (
	"errors"
	"fmt"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

var (
	errMissingBankAmount = invalidBankRow{errors.New("plaid: missing transaction amount")}
	errBankAmountRange   = errors.New("plaid: transaction amount exceeds ledger precision")
)

// transactions.amount is numeric(30,18). Reject overflow or a change
// in value at storage precision. Extra trailing zeros are harmless.
func fitsLedgerAmount(v decimal.Decimal) bool {
	if v.IsZero() {
		return true
	}
	digitsBeforePoint := int64(v.NumDigits()) + int64(v.Exponent())
	return digitsBeforePoint <= 12 && digitsBeforePoint >= -17 && v.Equal(v.Truncate(18))
}

// MapPlaidTransaction reshapes a Plaid transaction into our row format.
//
// Sign convention: Plaid returns positive amounts for money LEAVING the
// account (a $5 coffee charge is +5.00). The project's existing manual-
// entry conventions and tests treat negative as outflow / positive as
// inflow. Flip the sign at the boundary so the rest of the codebase
// (budgets, dashboard, etc.) sees a single consistent convention.
//
// Date convention: Plaid surfaces a single `date` (effective/posted) and
// an optional `authorized_date` (when the user initiated). We map:
//   - transaction_date ← Plaid `date`     (effective date — always present)
//   - posted_date      ← Plaid `authorized_date`
//
// This matches issue #61's spec; the framing was a deliberate product
// choice (effective date drives chronology; authorized_date is shown as
// "originally swiped on" metadata).
//
// userID + accountID are supplied by the service after resolving the
// session user and matching the Plaid account_id to a local accounts.id.
// assetID is the parent account's primary_quote_asset_id — every cash
// transaction inherits it. Trade-pair ingestion (#238) will override per
// leg.
//
// service.Filer gives the entry its category.
func MapPlaidTransaction(p PlaidTransaction, userID, accountID, assetID int64) (model.Transaction, error) {
	if p.PlaidTransactionID == "" {
		return model.Transaction{}, invalidBankRow{fmt.Errorf("plaid: transaction_id empty")}
	}
	if p.PlaidAccountID == "" {
		return model.Transaction{}, invalidBankRow{fmt.Errorf("plaid: account_id empty for transaction %s", p.PlaidTransactionID)}
	}

	if p.Amount == nil {
		return model.Transaction{}, errMissingBankAmount
	}
	if !fitsLedgerAmount(*p.Amount) {
		return model.Transaction{}, errBankAmountRange
	}

	txDate, err := time.Parse("2006-01-02", p.Date)
	if err != nil {
		return model.Transaction{}, invalidBankRow{fmt.Errorf("plaid: parse date %q: %w", p.Date, err)}
	}

	var postedDate *time.Time
	if p.AuthorizedDate != nil {
		pd, err := time.Parse("2006-01-02", *p.AuthorizedDate)
		if err != nil {
			return model.Transaction{}, invalidBankRow{fmt.Errorf("plaid: parse authorized_date %q: %w", *p.AuthorizedDate, err)}
		}
		postedDate = &pd
	}

	plaidID := p.PlaidTransactionID
	externalID := plaidID // mirror so the project's external_id dedup index covers this too
	source := "plaid"

	var description *string
	if p.Name != "" {
		v := p.Name
		description = &v
	}

	out := model.Transaction{
		UserID:             userID,
		AccountID:          accountID,
		AssetID:            assetID,
		Amount:             p.Amount.Neg(), // sign flip, see header
		Description:        description,
		MerchantName:       p.MerchantName,
		TransactionDate:    txDate,
		PostedDate:         postedDate,
		Source:             source,
		ExternalID:         &externalID,
		PlaidTransactionID: &plaidID,
		Pending:            p.Pending,
	}

	out.FillDescriptionClean()
	return out, nil
}

// MergePlaidUpdate overlays an incoming /transactions/sync `modified` entry
// onto the existing row. Plaid-controlled fields (amount, description,
// merchant_name, posted_date, transaction_date, pending) are taken from the new
// payload; user-edited fields (notes, category_id, is_transfer, transfer
// pairing) are preserved untouched.
//
// This is what makes "pending → posted" transitions safe: Plaid updates the
// amount and posted_date when a hold clears, but the user's categorization
// and notes survive.
//
// The function is pure — it returns the merged row without writing. Caller
// passes the result to the repo's update method. accountID is supplied
// (rather than re-derived) so the merge stays independent of repo state.
func MergePlaidUpdate(existing model.Transaction, incoming PlaidTransaction, accountID, assetID int64) (model.Transaction, error) {
	mapped, err := MapPlaidTransaction(incoming, existing.UserID, accountID, assetID)
	if err != nil {
		return model.Transaction{}, err
	}
	merged := existing
	// Plaid-owned fields — overwrite.
	merged.AccountID = accountID
	merged.AssetID = mapped.AssetID
	merged.Amount = mapped.Amount
	merged.Description = mapped.Description
	// A merchant the user fixed by hand is pinned (#569).
	if existing.MerchantEditedAt == nil {
		merged.MerchantName = mapped.MerchantName
	}
	merged.TransactionDate = mapped.TransactionDate
	merged.PostedDate = mapped.PostedDate
	merged.Pending = mapped.Pending
	// User-edited fields — preserve. Intentionally not enumerated as
	// "deny-list overlay" because the safer default for unknown future
	// fields is "leave it alone".
	//   existing.Notes, existing.TransferPairID,
	//   existing.MerchantEditedAt remain on `merged`.
	return merged, nil
}

// merge updates an entry with what the bank reports now. An entry without a
// category is filed again. When a hold settles, a rule that fits only the
// final charge applies too. Nothing the owner took off comes back.
func (b *bankImport) merge(old model.Transaction, pt PlaidTransaction, ref accountRef) (model.Transaction, error) {
	next, err := MergePlaidUpdate(old, pt, ref.ID, ref.AssetID)
	if err != nil {
		return next, err
	}
	rule := b.filer.Rule(&next)
	// The bank sends its own name again, so the owner's name for it does too.
	categorization.Decision{RenameMerchant: rule.RenameMerchant}.SetActions(&next)
	posted := old.Pending && !next.Pending
	if service.OwnerCategorized(&old) || old.CategoryID != nil && !posted ||
		old.TransferPairID != nil || old.RestoredAfterUserDeleteAt != nil ||
		(old.DeletedBy != nil && *old.DeletedBy == model.DeletedByUser) {
		return next, nil
	}
	var split bool
	if err := b.tx.Raw("SELECT EXISTS (SELECT 1 FROM transaction_splits WHERE transaction_id = ? AND user_id = ?)", old.ID, old.UserID).Scan(&split).Error; err != nil || split {
		return next, err
	}
	refile := old.CategoryID == nil
	if posted {
		next.DescriptionClean = nil
		next.FillDescriptionClean()
		if now := b.filer.Rule(&next); now.RuleID != b.filer.Rule(&old).RuleID {
			rule = now
			now.Hide, now.RenameMerchant = false, nil
			now.SetActions(&next)
			refile = refile || now.SetsCategory()
		}
	}
	if refile {
		filing := b.filer.Decide(&next, pt.bank(), rule)
		if !posted {
			filing.Tags = nil
		}
		filing.Settle(&next)
	}
	return next, nil
}

// bank is what the bank says this transaction was for.
func (p PlaidTransaction) bank() repository.BankCategory {
	return repository.BankCategory{Primary: p.PFCPrimary, Detailed: p.PFCDetailed, Confidence: p.PFCConfidence}
}

// ReviveSoftDeleted prepares merged (built by MergePlaidUpdate from the
// soft-deleted row existing) to be brought back live by sync (#696).
//
// Policy: a row that
// Plaid removed (or that has no deleted_by, i.e. predates #696) comes back
// exactly as it was, so pending -> posted is seamless.
// A row the *user* deleted also comes back, because the posted charge is real
// money and dropping it would make the balance wrong, but it comes back
// with its category as a guess and stamped with RestoredAfterUserDeleteAt, so
// Organize asks about it with a note that the bank sent it again.
func ReviveSoftDeleted(existing model.Transaction, merged *model.Transaction, now time.Time) {
	merged.DeletedAt = gorm.DeletedAt{}
	merged.DeletedBy = nil
	if existing.DeletedBy != nil && *existing.DeletedBy == model.DeletedByUser {
		merged.CategorizationMethod, merged.CategorizationRuleID = nil, nil
		if merged.CategoryID != nil {
			merged.CategorizationMethod = new(service.MethodGuess)
		}
		t := now.UTC()
		merged.RestoredAfterUserDeleteAt = &t
	}
}

// invalidBankRow is a record the bank sent without something it must have.
type invalidBankRow struct{ error }

func (e invalidBankRow) Unwrap() error { return e.error }
