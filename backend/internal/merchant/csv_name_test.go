package merchant

import "testing"

func TestFixCapitals(t *testing.T) {
	for in, want := range map[string]string{
		"Irs tax payment":        "IRS tax payment",
		"Wa Dmv renewal":         "WA DMV renewal",
		"Payment To Wf Card":     "Payment To WF Card",
		"Lunch In Oregon Or Me":  "Lunch In Oregon Or Me",
		"Dr Martens":             "Dr Martens",
		"Blue Btl Mkt":           "Blue Btl Mkt",
		"Wells Fargo":            "Wells Fargo",
		"eBay and iTunes":        "eBay and iTunes",
		"McDonald's 7-Eleven Co": "McDonald's 7-Eleven Co",
	} {
		if got := FixCapitals(in); got != want {
			t.Errorf("FixCapitals(%q) = %q, want %q", in, got, want)
		}
	}
	if got := LocalCSVDisplayName("PAYMENT TO IRS 123456789"); got != "Payment To IRS" {
		t.Errorf("local name = %q", got)
	}
}

func TestNamesCSVSubject(t *testing.T) {
	for _, c := range []struct {
		input, name string
		want        bool
	}{
		{"PAYMENT TO FABRIKAM CARD-HOUSING", "Fabrikam rent payment", true},
		{"PAYMENT TO WF CREDIT CARD-AUTO PAY", "Wells Fargo credit card payment", true},
		{"PAYMENT TO APPLECARD GSBANK", "Apple Card payment", true},
		{"TRANSFER TO CHK", "Transfer to checking", true},
		{"AMZN MKTP US", "Amazon Marketplace", true},
		{"ATM WITHDRAWAL", "Cash withdrawal", true},
		{"CARD TRANSFER", "Transfer out", true},
		{"PAYMENT RECEIVED - THANK YOU", "Payment received", true},
		// These would look the same as every other payee.
		{"PAYMENT TO FABRIKAM CARD-HOUSING", "Card payment", false},
		{"DEPOSIT FROM NORTHWIND", "Transfer in", false},
		{"PAYMENT TO CONTOSO", "Fabrikam", false},
		{"PAYMENT TO FABRIKAM CARD-HOUSING", "Rent payment", false},
		{"PAYMENT TO FABRIKAM CARD-RENT", "Rent payment", false},
		{"DEPOSIT FROM CONTOSO INC-PAYROLL", "Payroll", false},
		{"INTEREST PAID", "Interest", true},
		// Only how the money moved, for two kinds of payee.
		{"PAYMENT TO FABRIKAM CARD-AUTO PAY", "Credit card payment", false},
		{"TRANSFER TO CONTOSO", "Transfer", false},
		{"THANK YOU CONTOSO", "Thank you", false},
		// A purpose or a word such as "card" is not a part of a payee's name.
		{"RENT PAYMENT TO RENTON PROPERTIES", "Rent payment", false},
		{"RENT PAYMENT TO RENTAL HOMES", "Rent payment", false},
		{"RENT PAYMENT TO RENTON PROPERTIES", "Renton Properties rent", true},
		{"TAX PAYMENT TO TAXIMO", "Tax payment", false},
		{"FEE TO FEEDER SUPPLY", "Fee", false},
		{"PAYMENT TO CPX", "Card payment", false},
		{"PAYMENT TO RPM", "Rent payment", false},
		{"PAYMENT TO BOFA", "Bank of America", true},
		{"TMOBILE AUTO PAY", "T-Mobile", true},
	} {
		if got := NamesCSVSubject(c.input, c.name); got != c.want {
			t.Errorf("NamesCSVSubject(%q, %q) = %v", c.input, c.name, got)
		}
	}
}

// A name joins rows only when the bank's text gives them the same purpose, and
// a name without a payee joins nothing.
func TestCSVSubject(t *testing.T) {
	same := func(a, nameA, b, nameB string) bool {
		wa, pa := CSVSubject(a, nameA)
		wb, pb := CSVSubject(b, nameB)
		return wa == wb && pa == pb
	}
	if !same("FABRIKAM CARD-HOUSING 111122", "Fabrikam rent", "FABRIKAM PYMTS-RENT PMT", "Fabrikam rent") {
		t.Error("two spellings of the same rent were kept apart")
	}
	if same("FABRIKAM CARD-HOUSING", "Fabrikam", "FABRIKAM CARD-PMT", "Fabrikam") {
		t.Error("rent and a card payment were joined by one name")
	}
	if same("CONTOSO INC-PAYROLL", "Contoso", "CONTOSO INC-REIMB", "Contoso") {
		t.Error("payroll and a reimbursement were joined by one name")
	}
	if same("PAYMENT TO CONTOSO", "Transfer out", "PAYMENT TO FABRIKAM", "Transfer out") {
		t.Error("different payees were joined by a name without a payee")
	}
	if same("PAYMENT TO CONTOSO-RENT PMT", "Rent payment", "PAYMENT TO FABRIKAM-RENT PMT", "Rent payment") {
		t.Error("different payees were joined by their purpose")
	}
	if same("RENT PAYMENT TO RENTON PROPERTIES", "Rent payment", "RENT PAYMENT TO RENTAL HOMES", "Rent payment") {
		t.Error("payees whose names start like their purpose were joined by it")
	}
	if same("DEPOSIT FROM CONTOSO-EXPENSE REIMB URSEMENT", "Expense reimbursement", "DEPOSIT FROM FABRIKAM-EXPENSE REIMB URSEMENT", "Expense reimbursement") {
		t.Error("different payees were joined by a cut purpose word")
	}
}
