package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// CardCreditInfo explains new money in on a card or loan. It can be a
// repayment, a refund or a reward, so it counts as nothing until it has a
// category. RowKey names the row in a request that chooses one.
type CardCreditInfo struct {
	RowKey        string `json:"row_key"`
	Detail        string `json:"detail"`
	CategoryID    *int64 `json:"category_id,omitempty"`
	CategoryName  string `json:"category_name,omitempty"`
	NeedsCategory bool   `json:"needs_category,omitempty"`
}

// cardCreditRowKey identifies the exact original source row. Page and line
// alone are not enough when a document has multiple pages or repeated rows.
func cardCreditRowKey(row ingestion.ParsedRow, externalID string) string {
	parts := []string{
		fmt.Sprint(row.Page),
		fmt.Sprint(row.Line),
		row.Date.UTC().Format("2006-01-02"),
		row.Amount.String(),
		strings.TrimSpace(row.Description),
		row.Activity,
		row.Symbol,
		row.Currency,
		row.Reference,
		externalID,
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:16])
}

// fileImport files the new rows, for a preview as for the import itself.
// choices are the categories the owner picked in the preview.
func (s *TransactionService) fileImport(ctx context.Context, a *model.Account, lines []importLine, choices map[string]int64) error {
	filer, err := s.filer(ctx, a.UserID)
	if err != nil {
		return err
	}
	credits := map[string]*importLine{}
	for i := range lines {
		l := &lines[i]
		if l.result.Status != ImportNew {
			continue
		}
		if l.row.Cash != nil {
			// A trade has its own category unless a rule says otherwise.
			filer.Rule(&l.tx).SetActions(&l.tx)
			continue
		}
		filer.File(&l.tx, repository.BankCategory{})
		if model.IsLiabilityAccountType(a.AccountType) && l.row.Symbol == "" && l.row.Amount.IsPositive() {
			credits[cardCreditRowKey(l.row, l.result.ExternalID)] = l
		}
	}
	for key, id := range choices {
		l, ok := credits[key]
		if !ok {
			return ErrDifferenceChanged
		}
		if _, ok := filer.categories[id]; !ok {
			return ErrInvalidCategory
		}
		l.tx.CategoryID, l.tx.CategorizationMethod, l.tx.CategorizationRuleID = &id, new("manual"), nil
		l.tx.ReviewedAt = new(time.Now().UTC())
	}
	for key, l := range credits {
		l.result.CardCredit = filer.explainCredit(l.tx.CategoryID)
		l.result.CardCredit.RowKey = key
	}
	return nil
}

func (f *Filer) explainCredit(id *int64) *CardCreditInfo {
	if id == nil {
		return &CardCreditInfo{NeedsCategory: true, Detail: "Not counted until it has a category. Choose one here or after importing: " +
			"a repayment goes under Transfer, a refund under what you bought."}
	}
	c := f.categories[*id]
	info := &CardCreditInfo{CategoryID: id, CategoryName: c.Name}
	var parent model.Category
	if c.ParentID != nil {
		parent = f.categories[*c.ParentID]
	}
	switch {
	case model.IsUncountedCategory(&c, &parent):
		info.Detail = c.Name + ": not counted as income or spending."
	case model.IsIncomeCategory(&c, &parent):
		info.Detail = c.Name + ": counted as income."
	default:
		info.Detail = c.Name + ": a refund that reduces spending in " + c.Name + "."
	}
	return info
}
