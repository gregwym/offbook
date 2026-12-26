package merchant

import (
	"strings"
	"testing"
)

func TestCSVDisplayInputCleansTemplates(t *testing.T) {
	cases := []struct{ in, want string }{
		{"ONLINE TRANSFER TO SAVINGS 123456789 REF 873412 INTERNET BANKING", "Transfer To Savings"},
		{"ONLINE TRANSFER TO SAVINGS 987654321 REF 111111 INTERNET BANKING", "Transfer To Savings"},
		{"DEPOSIT FROM NORTHWIND PAYROLL TRACE 789654", "Deposit From Northwind Payroll"},
		{"INTEREST PAID FROM 01/01/2026 TO 01/31/2026", "Interest Paid"},
		{"POS PURCHASE 1204 COFFEE HUT 445566", "Coffee Hut"},
		{"POS PURCHASE 1204 HARBOR MARKET 778899", "Harbor Market"},
		{"7-ELEVEN STORE 0100", "7-Eleven"},
		{"CITY ELEVEN MART 123456", "City Eleven Mart"},
		{"CARD TRANSFER 555000001", "Card Transfer"},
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
	if !strings.Contains(inA, "Alpha") || !strings.Contains(inB, "Beta") || inA == inB {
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
