package ingestion

import (
	"strings"
	"testing"
)

// exchangeHead is how an exchange lists its history: units with signs, a price,
// and money that is always what the units were worth.
const exchangeHead = "ID,Date,Activity,Asset,Quantity,Currency,Price,Subtotal,Amount,Fees,Description\n"

func TestParseCSV_ExchangeHistory(t *testing.T) {
	const sale = "a1,2026-03-01 10:00:00 UTC,Sell,AAC,-2,USD,$10.00,$20.00,$19.80,$0.20,Sold 2 AAC for 19.80 USD\n"
	line := func(kind, asset, units, price, total string) string {
		return sale + strings.Join([]string{"a2,2026-03-02 10:00:00 UTC", kind, asset, units, "USD", "$" + price, total, total, "$0.00", "\n"}, ",")
	}
	const sold = "2 2026-03-01 sell AAC -2 for 19.8 USD"
	test := func(name, rows, activity, want string) csvCase {
		c := csvCase{name: name, csv: exchangeHead + rows, want: []string{sold, "3 2026-03-02 " + want}}
		if activity != "" {
			c.choices = map[int]string{3: activity}
		}
		return c
	}
	runCSVCases(t, []csvCase{
		test("a sale does not sign the money of a purchase", line("Buy", "AAC", "4", "10.00", "$40.40"), "", "buy AAC 4 for -40.4 USD"),
		test("the price proves a purchase that AI reads", line("Pro Buy", "AAC", "4", "10.00", "$40.40"), "buy", "buy AAC 4 for -40.4 USD"),
		test("half of a conversion that came in", line("Convert", "AAC", "4", "10.00", "$40.40"), "buy", "buy AAC 4 for -40.4 USD"),
		test("half of a conversion that went out", line("Convert", "AAC", "-4", "10.00", "$39.60"), "sell", "sell AAC -4 for 39.6 USD"),
		test("income in units", line("Staking", "AAC", "0.5", "10.00", "$5.00"), "reward", "reward AAC 0.5 USD"),
		test("income too small for its money to say", line("Yield", "AAC", "0.0004", "10.00", "$0.01"), "reward", "reward AAC 0.0004 USD"),
		test("units that came in", line("Receive", "AAC", "0.5", "10.00", "$5.00"), "deposit", "deposit AAC 0.5 USD"),
		test("units that went out with their value", line("Send", "AAC", "-0.5", "10.00", "-$5.00"), "withdrawal", "withdrawal AAC -0.5 USD"),
		test("units that went out with a positive value", line("Send", "AAC", "-0.5", "10.00", "$5.00"), "withdrawal", "withdrawal AAC -0.5 USD"),
		test("one side of a move", line("Stake Move", "AAC", "-0.5", "10.00", "-$5.00"), "transfer", "transfer AAC -0.5 USD"),
		test("a debit that is printed without a sign", line("Debit", "AAC", "0.5", "10.00", "$5.00"), "withdrawal", "withdrawal AAC -0.5 USD"),
		test("money as the asset", line("Deposit", "USD", "100", "1.00", "$100.00"), "", "deposit 100 USD"),
		test("money as the asset with a word that no rule knows", line("Payroll", "USD", "100", "1.00", "$100.00"), "", "payroll 100 USD"),
		test("a security whose symbol is a currency", line("Buy", "USD", "4", "90.00", "$360.00"), "", "buy USD 4 for -360 USD"),
		test("more decimals than the ledger keeps", line("Staking", "AAC", "0.09198666337542703125", "10.00", "$0.92"), "reward", "reward AAC 0.091986663375427031 USD"),
		test("money that is not the value of the units", line("Receive", "AAC", "0.5", "10.00", "$90.00"), "deposit", "refused: Check signed trade units and cash"),
	})
	// Money as the asset goes the way that the line says, with a price or without.
	runCSVCases(t, []csvCase{
		{name: "the money has the sign", csv: "Date,Activity,Asset,Quantity,Currency,Amount,Description\n2026-03-01,Withdrawal,USD,100,USD,-100.00,\n2026-03-02,Deposit,USD,80,USD,80.00,\n",
			want: []string{"2 2026-03-01 withdrawal -100 USD", "3 2026-03-02 deposit 80 USD"}},
		{name: "the units have the sign", csv: "Date,Activity,Asset,Quantity,Currency,Amount,Description\n2026-03-01,Withdrawal,USD,-100,USD,100.00,\n",
			want: []string{"2 2026-03-01 withdrawal -100 USD"}},
		{name: "only the word says it", csv: "Date,Activity,Asset,Quantity,Currency,Amount,Description\n2026-03-01,Withdrawal,USD,100,USD,100.00,\n2026-03-02,Deposit,USD,80,USD,80.00,\n",
			want: []string{"2 2026-03-01 withdrawal -100 USD", "3 2026-03-02 deposit 80 USD"}},
		{name: "the units and the money have the sign, with a price", csv: exchangeHead + "a1,2026-03-01,Withdrawal,USD,-100,USD,$1.00,-$100.00,-$100.00,$0.00,\n",
			want: []string{"2 2026-03-01 withdrawal -100 USD"}},
	})
	// Money against the units is a purchase, whatever somebody calls it.
	runCSVCases(t, []csvCase{
		{name: "signed money is no value", csv: exchangeHead + sale + "a2,2026-03-02,Buy,AAC,4,USD,$10.00,-$40.00,-$40.00,$0.00,\na3,2026-03-03,Payout,AAC,1,USD,$10.00,-$10.00,-$10.00,$0.00,\n",
			choices: map[int]string{4: "deposit"},
			want:    []string{sold, "3 2026-03-02 buy AAC 4 for -40 USD", "4 2026-03-03 refused: Check signed trade units and cash"}},
		{name: "a word with both signs keeps them", csv: exchangeHead + sale + "a2,2026-03-02,Move,AAC,-4,USD,$10.00,-$40.00,-$40.00,$0.00,\na3,2026-03-02,Move,AAC,4,USD,$10.00,$40.00,$40.00,$0.00,\n",
			choices: map[int]string{3: "withdrawal", 4: "withdrawal"},
			want:    []string{sold, "3 2026-03-02 withdrawal AAC -4 USD", "4 2026-03-02 withdrawal AAC 4 USD"}},
	})
}
