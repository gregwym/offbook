package service

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// importReads is the snapshot of one request's account reads. Reading the
// whole ledger for a list of waiting statements used to repeat the same
// queries for every file; here each account is read once and every preview
// gets its own copy, so a preview can never change what the next one sees.
// The snapshot lives only as long as the service call and is dropped inside a
// write transaction, which reads the ledger again on its own.
type importReads struct {
	accounts      map[importAccountKey]importAccountResult
	books         map[importAccountKey]importBookResult
	balances      map[importBalanceKey]importBalanceResult
	assetByID     map[int64]importAssetResult
	assetBySymbol map[string]importAssetResult
	ledgerLists   map[importBalanceKey]importLedgerListResult
	filers        map[int64]importFilerResult
	undone        map[importAccountKey]importUndoneResult
	accountAssets map[importAccountAssetsKey]importAssetsResult
	mayInclude    map[importAccountKey]importBoolResult
	loanTerms     map[importAccountKey]importLoanTermsResult
	loanOwner     map[importAccountKey]importLoanOwnerResult
	loanManual    map[importAccountKey]importTransactionsResult
	loanCategory  map[importLoanCategoryKey]importInt64Result
}

type importAccountKey struct {
	userID, accountID int64
}

type importBalanceKey struct {
	userID, accountID, assetID int64
}

type importAccountAssetsKey struct {
	userID, accountID int64
	nonzero           bool
}

type importLoanCategoryKey struct {
	userID, accountID int64
	part              string
}

type importAccountResult struct {
	account model.Account
	err     error
}

type importBookResult struct {
	book accountBook
	err  error
}

type importBalanceResult struct {
	book *balanceBook
	err  error
}

type importAssetResult struct {
	asset model.Asset
	err   error
}

type importLedgerListResult struct {
	rows []model.Transaction
	err  error
}

type importFilerResult struct {
	filer *Filer
	err   error
}

type importUndoneResult struct {
	rows []model.SourceRecord
	err  error
}

type importAssetsResult struct {
	assets []model.Asset
	err    error
}

type importBoolResult struct {
	value bool
	err   error
}

type importLoanTermsResult struct {
	terms []model.LoanTerm
	err   error
}

type importLoanOwnerResult struct {
	payments []ingestion.LoanPayment
	err      error
}

type importTransactionsResult struct {
	rows []model.Transaction
	err  error
}

type importInt64Result struct {
	value int64
	err   error
}

func newImportReads() *importReads {
	return &importReads{
		accounts:      map[importAccountKey]importAccountResult{},
		books:         map[importAccountKey]importBookResult{},
		balances:      map[importBalanceKey]importBalanceResult{},
		assetByID:     map[int64]importAssetResult{},
		assetBySymbol: map[string]importAssetResult{},
		ledgerLists:   map[importBalanceKey]importLedgerListResult{},
		filers:        map[int64]importFilerResult{},
		undone:        map[importAccountKey]importUndoneResult{},
		accountAssets: map[importAccountAssetsKey]importAssetsResult{},
		mayInclude:    map[importAccountKey]importBoolResult{},
		loanTerms:     map[importAccountKey]importLoanTermsResult{},
		loanOwner:     map[importAccountKey]importLoanOwnerResult{},
		loanManual:    map[importAccountKey]importTransactionsResult{},
		loanCategory:  map[importLoanCategoryKey]importInt64Result{},
	}
}

// withReads returns a copy of the service that keeps one request's reads.
// A service that already has a snapshot keeps it, so nested calls share it.
func (s *TransactionService) withReads() *TransactionService {
	cp := *s
	if cp.reads == nil {
		cp.reads = newImportReads()
	}
	return &cp
}

func (b *balanceBook) clone() *balanceBook {
	if b == nil {
		return nil
	}
	out := *b
	// A preview reassigns rows, appends reports and lists its own entries;
	// the template's row elements and other files' entry lists are only read.
	out.reports = slices.Clone(b.reports)
	if b.anchor != nil {
		a := *b.anchor
		out.anchor = &a
	}
	out.listed = maps.Clone(b.listed)
	out.exports = maps.Clone(b.exports)
	return &out
}

func (s *TransactionService) accountFor(ctx context.Context, userID, accountID int64, allowHidden bool) (*model.Account, error) {
	if s.reads == nil {
		if allowHidden {
			return s.accountRepo.GetWithHidden(ctx, userID, accountID)
		}
		return s.accountRepo.GetByID(ctx, userID, accountID)
	}
	key := importAccountKey{userID, accountID}
	res, ok := s.reads.accounts[key]
	if !ok {
		a, err := s.accountRepo.GetWithHidden(ctx, userID, accountID)
		if err == nil && a == nil {
			err = repository.ErrNotFound
		}
		if err == nil {
			res = importAccountResult{account: *a}
		} else {
			res = importAccountResult{err: err}
		}
		s.reads.accounts[key] = res
	}
	if res.err != nil {
		return nil, res.err
	}
	if !allowHidden && !res.account.IsActive {
		return nil, repository.ErrNotFound
	}
	cp := res.account
	return &cp, nil
}

func (s *TransactionService) assetByID(ctx context.Context, id int64) (*model.Asset, error) {
	if s.reads == nil {
		return s.assetRepo.GetByID(ctx, id)
	}
	res, ok := s.reads.assetByID[id]
	if !ok {
		a, err := s.assetRepo.GetByID(ctx, id)
		res = importAssetResult{err: err}
		if err == nil && a != nil {
			res.asset = *a
		}
		s.reads.assetByID[id] = res
	}
	if res.err != nil {
		return nil, res.err
	}
	cp := res.asset
	return &cp, nil
}

func (s *TransactionService) assetBySymbolKind(ctx context.Context, symbol, kind string) (*model.Asset, error) {
	if s.reads == nil {
		return s.assetRepo.GetBySymbolKind(ctx, symbol, kind)
	}
	key := symbol + "\x00" + kind
	res, ok := s.reads.assetBySymbol[key]
	if !ok {
		a, err := s.assetRepo.GetBySymbolKind(ctx, symbol, kind)
		res = importAssetResult{err: err}
		if err == nil && a != nil {
			res.asset = *a
		}
		s.reads.assetBySymbol[key] = res
	}
	if res.err != nil {
		return nil, res.err
	}
	cp := res.asset
	return &cp, nil
}

func (s *TransactionService) readAccountBook(ctx context.Context, userID, accountID int64, lock bool) (accountBook, error) {
	if lock || s.reads == nil {
		return readBook(ctx, s.db, userID, accountID, lock)
	}
	key := importAccountKey{userID, accountID}
	res, ok := s.reads.books[key]
	if !ok {
		b, err := readBook(ctx, s.db, userID, accountID, false)
		if err != nil {
			res = importBookResult{err: err}
		} else {
			// The book is read-only after loading: previews only read it, and
			// the balance book that previews do change is copied per file.
			b.encoded, _ = json.Marshal(b)
			res = importBookResult{book: b}
		}
		s.reads.books[key] = res
	}
	if res.err != nil {
		return accountBook{}, res.err
	}
	return res.book, nil
}

func (s *TransactionService) listByAccountAndAsset(ctx context.Context, userID, accountID, assetID int64) ([]model.Transaction, error) {
	if s.reads == nil {
		return s.repo.ListByAccountAndAsset(ctx, userID, accountID, assetID)
	}
	key := importBalanceKey{userID, accountID, assetID}
	res, ok := s.reads.ledgerLists[key]
	if !ok {
		rows, err := s.repo.ListByAccountAndAsset(ctx, userID, accountID, assetID)
		if err != nil {
			res = importLedgerListResult{err: err}
		} else {
			res = importLedgerListResult{rows: slices.Clone(rows)}
		}
		s.reads.ledgerLists[key] = res
	}
	if res.err != nil {
		return nil, res.err
	}
	return slices.Clone(res.rows), nil
}

func (s *TransactionService) readPreviewBalanceBook(ctx context.Context, account *model.Account, asset int64) (*balanceBook, error) {
	if s.reads == nil {
		return readBalanceBook(ctx, s.db, account, asset)
	}
	key := importBalanceKey{account.UserID, account.ID, asset}
	res, ok := s.reads.balances[key]
	if !ok {
		rows, err := s.listByAccountAndAsset(ctx, account.UserID, account.ID, asset)
		if err != nil {
			res = importBalanceResult{err: err}
		} else {
			b, err := readBalanceBookWithRows(ctx, s.db, account, asset, rows)
			if err != nil {
				res = importBalanceResult{err: err}
			} else {
				res = importBalanceResult{book: b.clone()}
			}
		}
		s.reads.balances[key] = res
	}
	if res.err != nil {
		return nil, res.err
	}
	return res.book.clone(), nil
}

func (s *TransactionService) filerSnapshot(ctx context.Context, userID int64) (*Filer, error) {
	if s.reads == nil {
		return LoadFiler(ctx, s.db, userID, repository.ShownAccounts(userID))
	}
	res, ok := s.reads.filers[userID]
	if !ok {
		f, err := LoadFiler(ctx, s.db, userID, repository.ShownAccounts(userID))
		res = importFilerResult{filer: f, err: err}
		s.reads.filers[userID] = res
	}
	return res.filer, res.err
}

func (s *TransactionService) undoneRecords(ctx context.Context, userID, accountID int64) ([]model.SourceRecord, error) {
	if s.reads == nil {
		return nil, nil // callers fall back to the keyed query
	}
	key := importAccountKey{userID, accountID}
	res, ok := s.reads.undone[key]
	if !ok {
		var rows []model.SourceRecord
		err := s.db.WithContext(ctx).
			Select("source", "source_key", "digest", "transaction_id").
			Where("user_id = ? AND account_id = ? AND NOT current AND outcome = ?", userID, accountID, model.SourceBooked).
			Find(&rows).Error
		res = importUndoneResult{rows: rows, err: err}
		s.reads.undone[key] = res
	}
	return res.rows, res.err
}

func (s *TransactionService) accountAssets(ctx context.Context, account *model.Account, nonzeroOnly bool) ([]model.Asset, error) {
	if s.reads == nil {
		return s.queryAccountAssets(ctx, account, nonzeroOnly)
	}
	key := importAccountAssetsKey{account.UserID, account.ID, nonzeroOnly}
	res, ok := s.reads.accountAssets[key]
	if !ok {
		assets, err := s.queryAccountAssets(ctx, account, nonzeroOnly)
		if err != nil {
			res = importAssetsResult{err: err}
		} else {
			res = importAssetsResult{assets: slices.Clone(assets)}
		}
		s.reads.accountAssets[key] = res
	}
	if res.err != nil {
		return nil, res.err
	}
	return slices.Clone(res.assets), nil
}

func (s *TransactionService) queryAccountAssets(ctx context.Context, account *model.Account, nonzeroOnly bool) ([]model.Asset, error) {
	var held []model.Asset
	q := s.db.WithContext(ctx).Where("kind <> ?", model.AssetKindFiat)
	if nonzeroOnly {
		q = q.Where("id IN (SELECT asset_id FROM positions WHERE user_id = ? AND account_id = ? AND quantity <> 0 AND deleted_at IS NULL)", account.UserID, account.ID)
	} else {
		q = q.Where("id IN (SELECT asset_id FROM positions WHERE user_id = ? AND account_id = ? AND deleted_at IS NULL)", account.UserID, account.ID)
	}
	err := q.Order("symbol, id").Find(&held).Error
	return held, err
}

func (s *TransactionService) loanTermsFor(ctx context.Context, uid, aid int64) ([]model.LoanTerm, error) {
	if s.db == nil {
		return nil, nil
	}
	if s.reads == nil {
		var previous []model.LoanTerm
		err := s.db.WithContext(ctx).Where("user_id = ? AND account_id = ?", uid, aid).
			Order("effective_on ASC, id ASC").Find(&previous).Error
		return previous, err
	}
	key := importAccountKey{uid, aid}
	res, ok := s.reads.loanTerms[key]
	if !ok {
		var previous []model.LoanTerm
		err := s.db.WithContext(ctx).Where("user_id = ? AND account_id = ?", uid, aid).
			Order("effective_on ASC, id ASC").Find(&previous).Error
		res = importLoanTermsResult{terms: slices.Clone(previous), err: err}
		s.reads.loanTerms[key] = res
	}
	return slices.Clone(res.terms), res.err
}

func (s *TransactionService) ownerLoanPaymentsFor(ctx context.Context, uid, aid int64) ([]ingestion.LoanPayment, error) {
	if s.reads == nil {
		return ownerLoanPayments(ctx, s.db, uid, aid)
	}
	key := importAccountKey{uid, aid}
	res, ok := s.reads.loanOwner[key]
	if !ok {
		payments, err := ownerLoanPayments(ctx, s.db, uid, aid)
		res = importLoanOwnerResult{payments: slices.Clone(payments), err: err}
		s.reads.loanOwner[key] = res
	}
	if res.err != nil {
		return nil, res.err
	}
	return slices.Clone(res.payments), nil
}

func (s *TransactionService) loanManualEntries(ctx context.Context, uid, aid int64) ([]model.Transaction, error) {
	if s.db == nil {
		return nil, nil
	}
	if s.reads == nil {
		var manual []model.Transaction
		err := s.db.WithContext(ctx).Where("user_id = ? AND account_id = ? AND source = 'manual' AND kind = ? AND amount > 0 AND deleted_at IS NULL", uid, aid, model.KindFlow).
			Order("transaction_date ASC, id ASC").Find(&manual).Error
		return manual, err
	}
	key := importAccountKey{uid, aid}
	res, ok := s.reads.loanManual[key]
	if !ok {
		var manual []model.Transaction
		err := s.db.WithContext(ctx).Where("user_id = ? AND account_id = ? AND source = 'manual' AND kind = ? AND amount > 0 AND deleted_at IS NULL", uid, aid, model.KindFlow).
			Order("transaction_date ASC, id ASC").Find(&manual).Error
		res = importTransactionsResult{rows: slices.Clone(manual), err: err}
		s.reads.loanManual[key] = res
	}
	if res.err != nil {
		return nil, res.err
	}
	return slices.Clone(res.rows), nil
}

func (s *TransactionService) cachedLoanCategory(ctx context.Context, key importLoanCategoryKey, load func() int64) int64 {
	if s.reads == nil {
		return load()
	}
	res, ok := s.reads.loanCategory[key]
	if !ok {
		id := load()
		res = importInt64Result{value: id}
		s.reads.loanCategory[key] = res
	}
	if res.value == 0 {
		return 0
	}
	return res.value
}

func (s *TransactionService) ownerLoanPrincipalCategoryCached(ctx context.Context, userID, accountID int64) *int64 {
	id := s.cachedLoanCategory(ctx, importLoanCategoryKey{userID, accountID, "principal"}, func() int64 {
		var id int64
		if owner := ownerLoanPrincipalCategory(ctx, s.db, userID, accountID); owner != nil {
			id = *owner
		}
		return id
	})
	if id == 0 {
		return nil
	}
	return &id
}

func (s *TransactionService) priorLoanDefaultCategoryCached(ctx context.Context, userID, accountID int64) *int64 {
	id := s.cachedLoanCategory(ctx, importLoanCategoryKey{userID, accountID, "prior-default"}, func() int64 {
		var id int64
		if owner := priorLoanDefaultCategory(ctx, s.db, userID, accountID); owner != nil {
			id = *owner
		}
		return id
	})
	if id == 0 {
		return nil
	}
	return &id
}

func (s *TransactionService) ownerLoanPartCategoryCached(ctx context.Context, userID, accountID int64, part string) *int64 {
	if s.reads == nil {
		return ownerLoanPartCategory(ctx, s.db, userID, accountID, part)
	}
	key := importLoanCategoryKey{userID, accountID, "part:" + part}
	res, ok := s.reads.loanCategory[key]
	if !ok {
		var id int64
		if owner := ownerLoanPartCategory(ctx, s.db, userID, accountID, part); owner != nil {
			id = *owner
		}
		res = importInt64Result{value: id}
		s.reads.loanCategory[key] = res
	}
	if res.value == 0 {
		return nil
	}
	id := res.value
	return &id
}

func (s *TransactionService) accountTermsHaveEscrowCached(ctx context.Context, userID, accountID int64) bool {
	if s.reads == nil {
		return accountTermsHaveEscrow(ctx, s.db, userID, accountID)
	}
	key := importLoanCategoryKey{userID, accountID, "escrow"}
	if res, ok := s.reads.loanCategory[key]; ok {
		return res.value != 0
	}
	v := int64(0)
	if accountTermsHaveEscrow(ctx, s.db, userID, accountID) {
		v = 1
	}
	s.reads.loanCategory[key] = importInt64Result{value: v}
	return v != 0
}

func (s *TransactionService) loanMortgageKindCached(ctx context.Context, a *model.Account, ext *ingestion.Extraction) (bool, repository.BankCategory) {
	bank := loanBankCategory(a, ext)
	mortgage := bank.Detailed == "LOAN_PAYMENTS_MORTGAGE_PAYMENT"
	if !mortgage && s.accountTermsHaveEscrowCached(ctx, a.UserID, a.ID) {
		mortgage = true
		if bank.Detailed == "LOAN_PAYMENTS_OTHER_PAYMENT" {
			bank = repository.BankCategory{Primary: "LOAN_PAYMENTS", Detailed: "LOAN_PAYMENTS_MORTGAGE_PAYMENT", Confidence: "HIGH"}
		}
	}
	return mortgage, bank
}

func foldQuantityThroughBook(b accountBook, assetID int64, through time.Time) decimal.Decimal {
	day := through.UTC().Format(time.DateOnly)
	sum := decimal.Zero
	for _, t := range b.Rows {
		if t.AssetID != assetID {
			continue
		}
		if t.Kind == model.KindOpeningBalance || t.TransactionDate.UTC().Format(time.DateOnly) <= day {
			sum = sum.Add(t.Amount)
		}
	}
	return sum
}

func (s *TransactionService) foldQuantityThrough(ctx context.Context, userID, accountID, assetID int64, through time.Time) (decimal.Decimal, error) {
	if s.reads == nil || s.db == nil {
		return s.repo.FoldQuantityThrough(ctx, userID, accountID, assetID, through)
	}
	b, err := s.readAccountBook(ctx, userID, accountID, false)
	if err != nil {
		return decimal.Zero, err
	}
	return foldQuantityThroughBook(b, assetID, through), nil
}

func undoneByKey(source string, rows []model.SourceRecord, keys map[string]bool) map[[2]string]int64 {
	out := map[[2]string]int64{}
	for _, row := range rows {
		if row.Source != source || !keys[row.SourceKey] || row.TransactionID == nil {
			continue
		}
		out[[2]string{row.SourceKey, row.Digest}] = *row.TransactionID
	}
	return out
}

func undoneKeySet(keys []string) map[string]bool {
	set := make(map[string]bool, len(keys))
	for _, k := range keys {
		set[k] = true
	}
	return set
}

// importVersionChecksum is checksum(uid, aid, documentHash, source, rows,
// positions, closingBalance, closingBalanceAt, review, book) without encoding
// the same account book again for every waiting file.
func importVersionChecksum(uid, aid int64, documentHash, source string, ext *ingestion.Extraction, review ImportReview, book accountBook) string {
	if book.encoded == nil {
		book.encoded, _ = json.Marshal(book)
	}
	buf := make([]byte, 0, 256+len(book.encoded))
	buf = append(buf, '[')
	first := true
	add := func(v any) {
		if !first {
			buf = append(buf, ',')
		}
		first = false
		raw, err := json.Marshal(v)
		if err != nil {
			panic(err)
		}
		buf = append(buf, raw...)
	}
	add(uid)
	add(aid)
	add(documentHash)
	add(source)
	add(ext.Rows)
	add(ext.Positions)
	add(ext.ClosingBalance)
	add(ext.ClosingBalanceAt)
	add(review)
	if !first {
		buf = append(buf, ',')
	}
	buf = append(buf, book.encoded...)
	buf = append(buf, ']')
	return fmt.Sprintf("%x", sha256.Sum256(buf))
}
