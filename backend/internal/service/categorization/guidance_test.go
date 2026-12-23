package categorization

import (
	"strings"
	"testing"
)

// The rules explain every table the request carries, and the owner's
// preferences are only there when there are any.
func TestSystemPromptExplainsWhatIsSent(t *testing.T) {
	plain := SystemPrompt("")
	for line := range strings.Lines(BuildCompactPrompt([]Candidate{{MerchantName: new("Shop")}}, nil)) {
		if name := strings.TrimSpace(line); name != "" && name == strings.ToUpper(name) && !strings.Contains(name, ",") && !strings.Contains(plain, name) {
			t.Errorf("table %s is not explained", name)
		}
	}
	if strings.Contains(plain, "preferences") {
		t.Error("mentions preferences without any")
	}
	const own = "Costco is always Groceries."
	with := SystemPrompt(own)
	if !strings.Contains(with, own) || !strings.HasPrefix(with, rules) || !strings.HasSuffix(with, answerFormat) {
		t.Errorf("preferences replaced the rules:\n%s", with)
	}
}
