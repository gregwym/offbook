package service

import (
	"testing"

	"github.com/gregwym/offbook/backend/internal/model"
)

func TestCardCreditTreatmentIncomeSubcategory(t *testing.T) {
	income := model.Category{ID: 1, Name: "Income", Slug: model.IncomeCategorySlug}
	incomeID := income.ID
	incomeChild := model.Category{ID: 2, Name: "Investment Income", Slug: "investment-income", ParentID: &incomeID}
	transfer := model.Category{ID: 3, Name: "Transfer", Slug: model.TransferCategorySlug}
	transferID := transfer.ID
	transferChild := model.Category{ID: 4, Name: "Transfer savings", Slug: "transfer-savings", ParentID: &transferID}
	shopping := model.Category{ID: 5, Name: "Shopping", Slug: "shopping"}
	book := newCreditCategoryBook([]model.Category{income, incomeChild, transfer, transferChild, shopping})

	for _, tc := range []struct {
		name string
		cat  *model.Category
		want string
	}{
		{"uncategorized credit", nil, "income"},
		{"Income itself", &income, "income"},
		{"Income subcategory", &incomeChild, "income"},
		{"Transfer itself", &transfer, "transfer"},
		{"Transfer subcategory", &transferChild, "transfer"},
		{"ordinary category", &shopping, "refund"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := book.treatment(tc.cat, false); got != tc.want {
				t.Fatalf("treatment(%s) = %q, want %q", tc.name, got, tc.want)
			}
		})
	}
	if got := book.treatment(&incomeChild, true); got != "needs_category" {
		t.Fatalf("treatment with needs category = %q, want needs_category", got)
	}
}
