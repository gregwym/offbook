package repository

import (
	"fmt"
	"strings"

	"github.com/gregwym/offbook/backend/internal/model"
)

// categoryColorSQL builds the SQL expression for a category's display color.
// It mirrors model.FillCategoryDisplayColor: an explicit stored color wins,
// an uncolored category falls back to the same palette indexed by its stable
// ID, and no category (Uncategorized) stays empty/neutral. One palette in
// model keeps Go reads and SQL reports on the same automatic color rule.
func categoryColorSQL(alias string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "CASE WHEN %[1]s.id IS NULL THEN '' WHEN %[1]s.color IS NOT NULL AND %[1]s.color <> '' THEN %[1]s.color ELSE CASE %[1]s.id %% %[2]d",
		alias, len(model.CategoryColorPalette))
	for i, color := range model.CategoryColorPalette {
		fmt.Fprintf(&b, " WHEN %d THEN '%s'", i, color)
	}
	b.WriteString(" ELSE '' END END")
	return b.String()
}
