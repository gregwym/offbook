package records_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service"
)

// #1164: records creation stores the default color, and a records update that
// only sends the name/parent leaves the saved icon and color alone.
func TestRecordsCategoryAppearance(t *testing.T) {
	b := newBook(t).withUser(true)
	id := b.create("categories", fields{"name": fmt.Sprint("Records Look ", time.Now().UnixNano())})
	t.Cleanup(func() { b.db.Unscoped().Delete(&model.Category{}, id) })

	b.has("categories", id, fields{"color": model.DefaultCategoryColor(id)})

	svc := service.NewCategoryService(b.db)
	if _, err := svc.Update(b.Context(), b.user, id, service.UpdateCategoryInput{
		SetIcon: true, Icon: new("plane"), SetColor: true, Color: new("#AABBCC"),
	}); err != nil {
		t.Fatalf("seed appearance: %v", err)
	}

	b.change(edit("categories", "update", id, fields{"name": fmt.Sprint("Records Renamed ", time.Now().UnixNano())}))
	b.has("categories", id, fields{"icon": "plane", "color": "#AABBCC"})
}
