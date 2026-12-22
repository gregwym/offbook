package mcptools

import "slices"

// views lists everything a client can read. A name with a dot belongs to the
// group before it.
func (src Sources) views() []View {
	return slices.Concat(
		src.ledgerViews(), src.planViews(), src.reportViews(), src.householdViews(),
		src.bankViews(), src.historyViews(),
	)
}
