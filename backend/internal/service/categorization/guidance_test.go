package categorization

import (
	"strings"
	"testing"
)

// #1031 batch 2 acceptance 6: active analysis guides generic one-sided
// investment transfer flows to propose the existing Transfer category instead
// of omitting them, while still keeping ordinary spending away from Transfer.
func TestSystemPromptGuidesInvestmentTransferProposals(t *testing.T) {
	for _, want := range []string{
		"Do not propose Transfer for ordinary spending",
		"bank_kind and bank_subtype are both transfer",
		"do not omit it",
		"propose new_name Transfer with an empty parent",
	} {
		if !strings.Contains(DefaultSystemPrompt, want) {
			t.Fatalf("DefaultSystemPrompt missing %q:\n%s", want, DefaultSystemPrompt)
		}
	}
	for _, custom := range []string{"", "Keep rewards under a custom category."} {
		if !strings.Contains(SystemPrompt(custom), "bank_kind and bank_subtype are both transfer") {
			t.Fatalf("custom guidance dropped investment transfer instruction: %q", custom)
		}
	}
}
