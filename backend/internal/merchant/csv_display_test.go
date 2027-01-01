package merchant

import (
	"strings"
	"testing"
)

func TestCSVDisplayInputCleansTemplates(t *testing.T) {
	cases := []struct{ in, want string }{
		{"ONLINE TRANSFER TO SAVINGS 123456789 REF 873412 INTERNET BANKING", "TRANSFER TO SAVINGS"},
		{"ONLINE TRANSFER TO SAVINGS 987654321 REF 111111 INTERNET BANKING", "TRANSFER TO SAVINGS"},
		{"DEPOSIT FROM NORTHWIND PAYROLL TRACE 789654", "DEPOSIT FROM NORTHWIND PAYROLL"},
		{"INTEREST PAID FROM 01/01/2026 TO 01/31/2026", "INTEREST PAID"},
		{"POS PURCHASE 1204 COFFEE HUT 445566", "COFFEE HUT"},
		{"POS PURCHASE 1204 HARBOR MARKET 778899", "HARBOR MARKET"},
		{"7-ELEVEN STORE 0100", "7-ELEVEN"},
		{"CITY ELEVEN MART 123456", "CITY ELEVEN MART"},
		{"CARD TRANSFER 555000001", "CARD TRANSFER"},
		// Codes made up for one entry, the label glued to them, a repeated
		// channel text and statement periods.
		{"ONLINE TRANSFER TO CHK 000111222 ON 02/03/2026 TRN- 5550001X7K2QZ9 AB1234567 INTERNET BANKING ZZ900100 SYSTEM GENERATED SYSTEM GENERATED", "TRANSFER TO CHK"},
		{"PAYMENT TO FABRIKAM CARD-HOUSING Q1W2E3R4T5", "PAYMENT TO FABRIKAM CARD-HOUSING"},
		{"PAYMENT TO CONTOSO BANK-X38VK7F9Q9", "PAYMENT TO CONTOSO BANK"},
		{"INTEREST PAID FROM 01/01/2026 THRU 01/31/2026", "INTEREST PAID"},
		// Brands with digits are not codes.
		{"1800FLOWERS ORDER", "1800FLOWERS ORDER"},
		{"FOREVER21 SPRINGFIELD", "FOREVER21 SPRINGFIELD"},
		{"24HOURFITNESS CLUB", "24HOURFITNESS CLUB"},
		// Codes behind a label, and labels that are ordinary words.
		{"Zelle payment to Jane Example Conf# a1b2c3d4e", "Zelle payment to Jane Example"},
		{"Zelle payment to Jane Example Conf# k9qwertyz", "Zelle payment to Jane Example"},
		{"Zelle payment to Jane Example Conf# zdvvbvdlz", "Zelle payment to Jane Example"},
		{"Zelle payment to Jane Example 21234567890", "Zelle payment to Jane Example"},
		{"Zelle payment to Jane Example QRS99bdfghjk", "Zelle payment to Jane Example"},
		{"NORTHWIND PAYROLL PPD ID: 1234567890", "NORTHWIND PAYROLL"},
		{"TRANSFER TO BROKERAGE Reference Number: 12345678901", "TRANSFER TO BROKERAGE"},
		{"TRANSFER FROM BROKERAGE REFID:12345678901", "TRANSFER FROM BROKERAGE"},
		{"TRANSFER TO SAVINGS REF # RP0ABCDEFG", "TRANSFER TO SAVINGS"},
		{"CONTOSO DES:PAYMENT INDN:XXXX123456", "CONTOSO DES:PAYMENT INDN"},
		{"FOREIGN TRANSACTION FEE", "FOREIGN TRANSACTION FEE"},
		{"ACCOUNT TRANSFER FEE", "ACCOUNT TRANSFER FEE"},
		{"TERM LOAN PAYMENT", "TERM LOAN PAYMENT"},
		{"PIN OAK TERMINAL MARKET", "PIN OAK TERMINAL MARKET"},
		{"PHOTO ID STUDIO", "PHOTO ID STUDIO"},
		{"PAYMENT TO STUDIO54LOUNGE", "PAYMENT TO STUDIO54LOUNGE"},
		// The bank's own capitals tell an abbreviation from a word.
		{"Contoso WF dues", "Contoso WF dues"},
	}
	for _, c := range cases {
		if got := CSVDisplayInput(c.in); got != c.want {
			t.Errorf("CSVDisplayInput(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestCSVDisplayKeyDistinguishesDirectionAndMerchant(t *testing.T) {
	a := CSVDisplayKey("ONLINE TRANSFER TO SAVINGS 123456789 REF 873412 INTERNET BANKING", true)
	b := CSVDisplayKey("ONLINE TRANSFER TO SAVINGS 987654321 REF 111111 INTERNET BANKING", true)
	c := CSVDisplayKey("ONLINE TRANSFER TO SAVINGS 123456789 REF 873412 INTERNET BANKING", false)
	d := CSVDisplayKey("CITY ELEVEN MART 123456", true)
	e := CSVDisplayKey("7-ELEVEN STORE 0100", true)
	if a != b {
		t.Error("same template and direction should share a key")
	}
	if a == c {
		t.Error("debit and credit must have different keys")
	}
	if a == d || a == e || d == e {
		t.Error("different merchants or numeric brands must have different keys")
	}
	// Names saved by earlier releases are found by the same key.
	if got := CSVDisplayKey("CITY ELEVEN MART", true); got != "826b437e838ae881b529d9ddb66841061d21f918ce99ff9be394387934840133" {
		t.Errorf("key of a saved template changed: %s", got)
	}
	if CSVDisplayKey("", true) == "" {
		t.Error("empty input still gets a deterministic key")
	}
}

func TestCSVDisplayInputKeepsDistinguishingSuffix(t *testing.T) {
	prefix := "ONLINE PAYMENT TO SAVINGS RECEIVING ACCOUNT NORTHWIND TREASURY SERVICES GROUP INTERNATIONAL HOLDINGS LIMITED PARTNERSHIP"
	a := prefix + " ALPHA"
	b := prefix + " BETA"
	inA, inB := CSVDisplayInput(a), CSVDisplayInput(b)
	if len([]rune(inA)) <= 80 || len([]rune(inB)) <= 80 {
		t.Fatalf("long cleaned templates were truncated: %q / %q", inA, inB)
	}
	if !strings.Contains(inA, "ALPHA") || !strings.Contains(inB, "BETA") || inA == inB {
		t.Errorf("distinguishing suffix lost: %q / %q", inA, inB)
	}
	if CSVDisplayKey(a, true) == CSVDisplayKey(b, true) {
		t.Error("descriptions differing only after 80 characters shared one template key")
	}
}

func TestCSVDisplayInputRemovesPrivateValues(t *testing.T) {
	cases := []string{
		"ACCOUNT 12345678 PASSWORD secret123",
		"IBAN GB82WEST12345698765432",
		"email person@example.test CARD 4111111111111111",
		"SEE https://example.test/private?token=abc 123456789",
		"1234567890",
	}
	for _, in := range cases {
		got := CSVDisplayInput(in)
		for _, leak := range []string{"12345678", "secret123", "GB82WEST", "person@example.test", "4111111111111111", "example.test/private", "123456789", "1234567890"} {
			if containsFold(got, leak) {
				t.Errorf("CSVDisplayInput(%q) leaked %q: %q", in, leak, got)
			}
		}
	}
}

func containsFold(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if equalFoldASCII(s[i:i+len(sub)], sub) {
			return true
		}
	}
	return false
}

func equalFoldASCII(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		ca, cb := a[i], b[i]
		if ca >= 'A' && ca <= 'Z' {
			ca += 'a' - 'A'
		}
		if cb >= 'A' && cb <= 'Z' {
			cb += 'a' - 'A'
		}
		if ca != cb {
			return false
		}
	}
	return true
}
