package organize

import (
	"testing"

	"github.com/gregwym/offbook/backend/internal/model"
)

// #1164: a category created while applying Organize decisions gets the same
// stored default color as one created in Settings.
func TestOrganizeCreatedCategoryGetsDefaultColor(t *testing.T) {
	w := newWorld(t)
	txn := w.spend("Appearance Organize Shop", "-5")
	out := w.apply(Decision{Key: "appearance", TransactionIDs: []int64{txn.ID}, New: &NewCategory{Name: "Organize Appearance Travel"}})
	if out.Updated != 1 || out.ReceiptID == 0 {
		t.Fatalf("apply = %+v", out)
	}
	id := w.category("organize-appearance-travel")
	if id == 0 {
		t.Fatal("new category missing")
	}
	var c model.Category
	if err := w.db.First(&c, id).Error; err != nil {
		t.Fatal(err)
	}
	if c.Color == nil || *c.Color != model.DefaultCategoryColor(c.ID) {
		t.Errorf("Organize category color = %v, want default %s", c.Color, model.DefaultCategoryColor(c.ID))
	}
}
