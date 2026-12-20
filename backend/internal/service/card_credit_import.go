package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// ErrImportCategoryRequired rejects a commit that would make a clear merchant
// refund default to income. The caller chooses a real category on that row.
var ErrImportCategoryRequired = errors.New("choose a category for the card refund before importing")

// CardCreditInfo is optional per-row response information for a new positive
// cash flow on a credit-card account. It is never persisted or added to
// ImportReview: request-only row choices are applied to the existing
// transaction category fields.
type CardCreditInfo struct {
	RowKey        string `json:"row_key"`
	Nature        string `json:"nature"`
	Treatment     string `json:"treatment"`
	Label         string `json:"label"`
	Detail        string `json:"detail"`
	Source        string `json:"source"`
	CategoryID    *int64 `json:"category_id,omitempty"`
	CategoryName  string `json:"category_name,omitempty"`
	CategorySlug  string `json:"category_slug,omitempty"`
	NeedsCategory bool   `json:"needs_category,omitempty"`
	Overridden    bool   `json:"overridden,omitempty"`
	Selected      bool   `json:"selected,omitempty"`
}

type creditCategoryBook struct {
	byID       map[int64]*model.Category
	transferID int64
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

func isCardCreditAccount(accountType string) bool {
	return strings.EqualFold(strings.TrimSpace(accountType), "credit_card")
}

func cardCreditEligible(a *model.Account, l *importLine) bool {
	return isCardCreditAccount(a.AccountType) &&
		l.result.Status == ImportNew &&
		l.row.Valid() &&
		!l.row.Report() &&
		l.row.Cash == nil &&
		l.row.Symbol == "" &&
		l.row.Amount.IsPositive() &&
		l.tx.Kind == model.KindFlow
}

var creditSeparators = regexp.MustCompile(`[^a-z0-9]+`)

func normalizeCreditDescription(row ingestion.ParsedRow) string {
	s := strings.ToLower(strings.TrimSpace(row.Description))
	if s == "" {
		return ""
	}
	s = creditSeparators.ReplaceAllString(s, " ")
	return strings.Join(strings.Fields(s), " ")
}

func creditHasPhrase(desc string, phrases ...string) bool {
	for _, p := range phrases {
		if strings.Contains(desc, p) {
			return true
		}
	}
	return false
}

func creditHasWord(desc, word string) bool {
	for _, token := range strings.Fields(desc) {
		if token == word {
			return true
		}
	}
	return false
}

func isClearCardRepayment(desc string) bool {
	return creditHasPhrase(desc,
		"payment received",
		"autopay payment",
		"auto pay payment",
		"auto payment",
		"automatic payment",
		"autopayment",
		"payment thank you",
		"payment thanks",
		"thank you for your payment",
		"card payment",
		"credit card payment",
		"cardmember payment",
		"cc payment",
	)
}

func isClearMerchantRefund(desc string) bool {
	if creditHasPhrase(desc, "tax refund", "tax return", "taxrefund", "irs refund", "return on") {
		return false
	}
	if strings.Contains(desc, "refund") {
		return true
	}
	if creditHasPhrase(desc, "returned payment") {
		return false
	}
	return creditHasWord(desc, "return") || creditHasWord(desc, "returns") || creditHasWord(desc, "returned")
}

func detectCreditNature(desc string) string {
	switch {
	case desc == "":
		return "ambiguous"
	case creditHasPhrase(desc, "tax refund", "tax return", "taxrefund", "irs refund", "state refund", "federal refund"):
		return "tax_refund"
	case creditHasPhrase(desc, "cash back", "cashback"):
		return "cashback"
	case creditHasPhrase(desc, "statement credit", "account credit", "courtesy credit", "goodwill credit", "promotional credit"):
		return "statement_credit"
	case creditHasWord(desc, "reward") || creditHasWord(desc, "rewards") || creditHasWord(desc, "points"):
		return "rewards"
	case isClearCardRepayment(desc):
		return "repayment"
	case isClearMerchantRefund(desc):
		return "refund"
	default:
		return "ambiguous"
	}
}

func creditNatureLabel(nature string) string {
	switch nature {
	case "repayment":
		return "Card repayment"
	case "refund":
		return "Merchant refund"
	case "tax_refund":
		return "Tax refund"
	case "cashback":
		return "Cashback"
	case "rewards":
		return "Rewards"
	case "statement_credit":
		return "Statement credit"
	default:
		return "Card credit"
	}
}

func creditDetail(nature, treatment, categoryName string, needs bool) string {
	label := creditNatureLabel(nature)
	if needs {
		return label + ": choose the original spending category before importing. It will reduce spending in that category."
	}
	switch treatment {
	case "transfer":
		return label + " · Transfer: not counted as income or spending."
	case "income":
		if categoryName == "" {
			return label + ": counted as income under the current classification. Choose a category to correct it."
		}
		return label + " · " + categoryName + ": counted as income."
	case "refund":
		return label + " · " + categoryName + ": reduces spending in " + categoryName + "."
	default:
		return label + ": choose a category to correct how it is counted."
	}
}

func (s *TransactionService) visibleImportCategories(ctx context.Context, uid int64) ([]model.Category, error) {
	if s.categoryRepo != nil {
		return s.categoryRepo.List(ctx, uid)
	}
	if s.db != nil {
		var rows []model.Category
		if err := s.db.WithContext(ctx).Where("deleted_at IS NULL").Find(&rows).Error; err != nil {
			return nil, err
		}
		return rows, nil
	}
	return nil, nil
}

func newCreditCategoryBook(cats []model.Category) creditCategoryBook {
	book := creditCategoryBook{byID: map[int64]*model.Category{}}
	for i := range cats {
		c := &cats[i]
		book.byID[c.ID] = c
		if c.Slug == "transfer" && c.ParentID == nil {
			book.transferID = c.ID
		}
	}
	return book
}

func (b creditCategoryBook) isTransferCategory(cat *model.Category) bool {
	if cat == nil {
		return false
	}
	if cat.Slug == "transfer" {
		return true
	}
	if cat.ParentID != nil {
		if parent := b.byID[*cat.ParentID]; parent != nil && parent.Slug == "transfer" {
			return true
		}
	}
	return false
}

// treatment mirrors migration 000079 spend_lines for a positive credit-card
// row: Transfer (including its subcategories) is excluded; Income and its
// subcategories count as income; every other category offsets spending as a
// refund.
func (b creditCategoryBook) treatment(cat *model.Category, needs bool) string {
	if needs {
		return "needs_category"
	}
	if cat == nil {
		return "income"
	}
	if b.isTransferCategory(cat) {
		return "transfer"
	}
	var parent *model.Category
	if cat.ParentID != nil {
		parent = b.byID[*cat.ParentID]
	}
	if model.IsIncomeCategory(cat, parent) {
		return "income"
	}
	return "refund"
}

func markCardCreditReviewed(t *model.Transaction) {
	if t.ReviewedAt == nil {
		now := time.Now().UTC()
		t.ReviewedAt = &now
	}
}

func applyManualCardCreditCategory(t *model.Transaction, id int64) {
	t.CategoryID = &id
	method := "manual"
	t.CategorizationMethod = &method
	t.CategorizationRuleID = nil
}

func applyHistoryCardCreditCategory(t *model.Transaction, id int64, tags model.Tags, count int) {
	t.CategoryID = &id
	method := "history"
	t.CategorizationMethod = &method
	t.CategorizationRuleID = nil
	d := categorization.Decision{MarkReviewed: true}
	if count > 1 {
		d.AddTags = tags
	}
	d.SetActions(t)
}

// classifyCardCredits validates request-only row choices and applies the same
// credit-card treatment in preview and commit after deduplication and overlap
// checks are final. Explicit choices beat rules, rules beat manual history,
// and the heuristic only fills rows none of those decided.
func (s *TransactionService) classifyCardCredits(ctx context.Context, a *model.Account, uid int64, lines []importLine, choices map[string]int64, commit bool) error {
	eligible := map[string]int{}
	for i := range lines {
		l := &lines[i]
		if !cardCreditEligible(a, l) {
			continue
		}
		key := cardCreditRowKey(l.row, l.result.ExternalID)
		eligible[key] = i
	}
	if len(choices) > 0 {
		for key := range choices {
			if _, ok := eligible[key]; !ok {
				return ErrDifferenceChanged
			}
		}
	}
	if len(eligible) == 0 {
		return nil
	}
	cats, err := s.visibleImportCategories(ctx, uid)
	if err != nil {
		return err
	}
	book := newCreditCategoryBook(cats)
	for _, id := range choices {
		if id <= 0 {
			return ErrInvalidCategory
		}
		if _, ok := book.byID[id]; !ok {
			return ErrInvalidCategory
		}
		if s.categoryRepo != nil {
			if _, err := s.categoryRepo.GetVisible(ctx, &uid, id); err != nil {
				if errors.Is(err, repository.ErrNotFound) {
					return ErrInvalidCategory
				}
				return err
			}
		}
	}
	organizer := ImportOrganizer(ctx, s.db, uid)
	missingCategory := false
	for i := range lines {
		l := &lines[i]
		if !cardCreditEligible(a, l) {
			continue
		}
		key := cardCreditRowKey(l.row, l.result.ExternalID)
		l.cardCredit = true
		t := &l.tx
		rr := &l.result
		nature := detectCreditNature(normalizeCreditDescription(l.row))
		selectedID, selected := choices[key]
		var cat *model.Category
		source := ""
		overridden := false

		// 1. Explicit request choice wins over rules and history.
		if selected {
			applyManualCardCreditCategory(t, selectedID)
			cat = book.byID[selectedID]
			source = "selected"
			overridden = true
		}
		// 2. A rule that supplied a category keeps it (other rule actions were
		// already applied when the transaction was built).
		if source == "" && t.CategoryID != nil && t.CategorizationMethod != nil && *t.CategorizationMethod == categorization.MethodRule {
			if c := book.byID[*t.CategoryID]; c != nil {
				cat = c
				source = "rule"
				markCardCreditReviewed(t)
			}
		}
		// 3. The owner's earlier manual choice for the same merchant and
		// direction is retained as history instead of being overwritten by
		// Organizer.FinishImport after posting.
		if source == "" {
			if hc := organizer.choices[choiceKey(t, "")]; hc.count > 0 && hc.category != 0 {
				if c := book.byID[hc.category]; c != nil {
					applyHistoryCardCreditCategory(t, hc.category, hc.tags, hc.count)
					cat = c
					source = "history"
				}
			}
		}
		// 4. Deterministic treatment for ambiguous or explicitly described
		// credits. Positive direction alone never decides the nature.
		needs := false
		if source == "" {
			switch nature {
			case "repayment":
				if book.transferID == 0 {
					return fmt.Errorf("transfer category is not available for card repayment")
				}
				applyManualCardCreditCategory(t, book.transferID)
				cat = book.byID[book.transferID]
				source = "auto"
			case "refund":
				source = "none"
				needs = cat == nil
			default:
				source = "none"
			}
		}
		if nature == "refund" && cat == nil && selected {
			needs = false
		}
		treatment := book.treatment(cat, needs)
		if needs {
			missingCategory = true
		}
		info := &CardCreditInfo{
			RowKey:        key,
			Nature:        nature,
			Treatment:     treatment,
			Label:         creditNatureLabel(nature),
			Detail:        creditDetail(nature, treatment, "", needs),
			Source:        source,
			NeedsCategory: needs,
			Overridden:    overridden,
			Selected:      selected,
		}
		if cat != nil {
			id := cat.ID
			info.CategoryID = &id
			info.CategoryName = cat.Name
			info.CategorySlug = cat.Slug
			rr.CategoryID = &id
			rr.CategoryName = cat.Name
			rr.CategorySlug = cat.Slug
			info.Detail = creditDetail(nature, treatment, cat.Name, needs)
		}
		rr.CardCredit = info
	}
	if commit && missingCategory {
		return ErrImportCategoryRequired
	}
	return nil
}
