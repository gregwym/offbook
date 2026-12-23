package categorization

import (
	"strings"
	"testing"
)

func TestBuildCompactPromptDeduplicatesPriorProposals(t *testing.T) {
	prior := []ProposalSummary{
		{Name: "Rewards", Parent: "Investments", Count: 3},
		{Category: "shopping", Count: 2},
	}
	candidates := []Candidate{
		{Ref: 0, MerchantName: new("First"), TransactionName: "First", AmountSign: AmountSignDebit, PriorProposals: prior},
		{Ref: 1, MerchantName: new("Second"), TransactionName: "Second", AmountSign: AmountSignDebit, PriorProposals: prior},
	}
	prompt := BuildCompactPrompt(candidates, nil)
	if got := strings.Count(prompt, "Rewards"); got != 1 {
		t.Fatalf("prior proposal repeated %d times:\n%s", got, prompt)
	}
	if got := strings.Count(prompt, "Investments"); got != 1 {
		t.Fatalf("prior parent repeated %d times:\n%s", got, prompt)
	}
	if !strings.Contains(prompt, "\n,Rewards,Investments,3") {
		t.Fatalf("prior row missing from compact prompt:\n%s", prompt)
	}
	if got := strings.Count(prompt, "SUGGESTED\ncategory,new_name,parent,count"); got != 1 {
		t.Fatalf("prior header count %d:\n%s", got, prompt)
	}
	// Different counts remain separate facts rather than silently merging.
	candidates[1].PriorProposals = []ProposalSummary{{Name: "Rewards", Parent: "Investments", Count: 5}}
	prompt = BuildCompactPrompt(candidates, nil)
	if got := strings.Count(prompt, "Rewards"); got != 2 {
		t.Fatalf("distinct prior counts collapsed:\n%s", prompt)
	}
}
