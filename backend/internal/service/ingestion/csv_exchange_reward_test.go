package ingestion

import (
	"strings"
	"testing"
)

func exchangeRewardRows(t *testing.T, body string, choices map[int]string) []ParsedRow {
	t.Helper()
	res, err := ParseWithActivities(strings.NewReader(exchangeHead+body), ColumnMapping{}, choices)
	if err != nil {
		t.Fatalf("ParseWithActivities: %v", err)
	}
	return res.Rows
}

func wantExchangeReward(t *testing.T, row ParsedRow, symbol, units string) {
	t.Helper()
	if !row.Valid() || row.ActivityUnresolved || row.Err != "" {
		t.Fatalf("line %d = %+v, want a valid reward", row.Line, row)
	}
	if row.Activity != "reward" || row.Symbol != symbol || row.Amount.String() != units || row.Cash != nil {
		t.Errorf("line %d = %+v, want reward %s %s without a cash leg", row.Line, row, units, symbol)
	}
}

func wantExchangeOpen(t *testing.T, row ParsedRow) {
	t.Helper()
	if row.Valid() || !row.ActivityUnresolved || row.Err == "" {
		t.Fatalf("line %d = %+v, want it left open for the owner", row.Line, row)
	}
}

// A reward line whose money is its units times the price plus or minus the
// printed fee is still a reward, not a cash movement.
func TestParseCSV_ExchangeHistoryRewardCommission(t *testing.T) {
	t.Run("commission reward chosen manually", func(t *testing.T) {
		body := "a1,2026-03-01 10:00:00 UTC,Staking Income,XYZ,0.02,USD,$200.00,$4.00,$6.15,$2.15,Staking payout\n"
		unresolved := exchangeRewardRows(t, body, nil)
		if len(unresolved) != 1 || unresolved[0].Valid() || !unresolved[0].ActivityUnresolved {
			t.Fatalf("without a choice = %+v, want the line open", unresolved)
		}
		rows := exchangeRewardRows(t, body, map[int]string{2: "reward"})
		wantExchangeReward(t, rows[0], "XYZ", "0.02")
	})

	t.Run("fee printed negative and total below subtotal", func(t *testing.T) {
		body := "a1,2026-03-01 10:00:00 UTC,Staking Income,XYZ,0.02,USD,$200.00,$4.00,$3.00,-$1.00,Staking payout\n"
		rows := exchangeRewardRows(t, body, map[int]string{2: "reward"})
		wantExchangeReward(t, rows[0], "XYZ", "0.02")
	})

	t.Run("no fee rewards small fees and trades keep their result", func(t *testing.T) {
		body := "a1,2026-03-01 10:00:00 UTC,Reward,XYZ,0.5,USD,$40.00,$20.00,$20.00,$0.00,No fee reward\n" +
			"a2,2026-03-02 10:00:00 UTC,Staking Income,XYZ,0.5,USD,$40.00,$20.00,$20.50,$0.50,Small fee reward\n" +
			"a3,2026-03-03 10:00:00 UTC,Buy,ABC,10,USD,$50.00,$500.00,-$502.00,$2.00,Buy shares\n" +
			"a4,2026-03-04 10:00:00 UTC,Sell,ABC,-10,USD,$50.00,$500.00,$502.00,$2.00,Sell shares\n"
		rows := exchangeRewardRows(t, body, map[int]string{3: "reward"})
		wantExchangeReward(t, rows[0], "XYZ", "0.5")
		wantExchangeReward(t, rows[1], "XYZ", "0.5")
		if !rows[2].Valid() || rows[2].Activity != "buy" || rows[2].Symbol != "ABC" || rows[2].Amount.String() != "10" ||
			rows[2].Cash == nil || rows[2].Cash.String() != "-502" {
			t.Errorf("buy line = %+v, want buy 10 ABC for -502 cash (the total)", rows[2])
		}
		if !rows[3].Valid() || rows[3].Activity != "sell" || rows[3].Symbol != "ABC" || rows[3].Amount.String() != "-10" ||
			rows[3].Cash == nil || rows[3].Cash.String() != "502" {
			t.Errorf("sell line = %+v, want sell -10 ABC for 502 cash (the total)", rows[3])
		}
	})

	t.Run("unexplained difference stays open", func(t *testing.T) {
		body := "a1,2026-03-01 10:00:00 UTC,Staking Income,XYZ,0.02,USD,$200.00,$4.00,$6.15,$2.15,Good payout\n" +
			"a2,2026-03-02 10:00:00 UTC,Staking Income,XYZ,0.03,USD,$200.00,$6.00,$9.225,$3.225,Good payout\n" +
			"a3,2026-03-03 10:00:00 UTC,Staking Income,XYZ,0.02,USD,$200.00,$4.00,$6.15,$1.00,Short fee\n"
		rows := exchangeRewardRows(t, body, map[int]string{2: "reward", 3: "reward", 4: "reward"})
		wantExchangeReward(t, rows[0], "XYZ", "0.02")
		wantExchangeReward(t, rows[1], "XYZ", "0.03")
		wantExchangeOpen(t, rows[2])
		if !strings.HasPrefix(rows[2].Err, "Check signed trade units and cash") {
			t.Errorf("line 4 error = %q, want the existing unresolved check", rows[2].Err)
		}
	})

	t.Run("contracts are still not their security", func(t *testing.T) {
		body := "a1,2026-03-01 10:00:00 UTC,Buy,XYZ,10,USD,$50.00,$500.00,-$500.00,$0.00,Example Corp\n" +
			"a2,2026-03-02 10:00:00 UTC,Sell,XYZ,-2,USD,$1.25,$2.50,$249.10,$0.00,CALL Example Corp 04/17/26 55\n" +
			"a3,2026-03-03 10:00:00 UTC,Staking Income,XYZ,0.02,USD,$200.00,$4.00,$6.15,$2.15,Staking payout\n"
		rows := exchangeRewardRows(t, body, map[int]string{4: "reward"})
		if !rows[0].Valid() || rows[0].Activity != "buy" || rows[0].Cash == nil || rows[0].Cash.String() != "-500" {
			t.Errorf("buy line = %+v", rows[0])
		}
		if rows[1].Valid() || !strings.HasPrefix(rows[1].Err, "This is an option or another contract on XYZ") {
			t.Errorf("option line = %+v, want the contract refusal", rows[1])
		}
		wantExchangeReward(t, rows[2], "XYZ", "0.02")
	})

	t.Run("large fee buys and sells keep direction and total cash", func(t *testing.T) {
		body := "a1,2026-03-01 10:00:00 UTC,Buy,ABC,10,USD,$50.00,$500.00,$700.00,$200.00,Buy shares\n" +
			"a2,2026-03-02 10:00:00 UTC,Sell,ABC,2,USD,$50.00,$100.00,$140.00,$40.00,Sell shares\n"
		rows := exchangeRewardRows(t, body, nil)
		if !rows[0].Valid() || rows[0].Activity != "buy" || rows[0].Symbol != "ABC" || rows[0].Amount.String() != "10" ||
			rows[0].Cash == nil || rows[0].Cash.String() != "-700" {
			t.Errorf("buy line = %+v, want buy 10 ABC for -700 cash", rows[0])
		}
		if !rows[1].Valid() || rows[1].Activity != "sell" || rows[1].Symbol != "ABC" || rows[1].Amount.String() != "-2" ||
			rows[1].Cash == nil || rows[1].Cash.String() != "140" {
			t.Errorf("sell line = %+v, want sell -2 ABC for 140 cash", rows[1])
		}
	})

	t.Run("fee chosen on a commission row is still a trade", func(t *testing.T) {
		body := "a1,2026-03-01 10:00:00 UTC,Withheld,XYZ,0.25,USD,$40.00,$10.00,$15.00,$5.00,Event\n"
		rows := exchangeRewardRows(t, body, map[int]string{2: "fee"})
		wantExchangeOpen(t, rows[0])
		if !strings.HasPrefix(rows[0].Err, "The units times the price are the money, so this is a trade and not a fee") {
			t.Errorf("line 2 error = %q, want the trade hint", rows[0].Err)
		}
	})

	t.Run("large fee conversion read by AI gets the buy sign", func(t *testing.T) {
		body := "a1,2026-03-01 10:00:00 UTC,Convert,ABC,10,USD,$50.00,$500.00,$700.00,$200.00,Converted 700 QRS to 10 ABC\n"
		rows := exchangeRewardRows(t, body, map[int]string{2: "buy"})
		if !rows[0].Valid() || rows[0].Activity != "buy" || rows[0].Symbol != "ABC" || rows[0].Amount.String() != "10" ||
			rows[0].Cash == nil || rows[0].Cash.String() != "-700" {
			t.Errorf("conversion line = %+v, want buy 10 ABC for -700 cash", rows[0])
		}
	})

	t.Run("more than half the rows have large fees", func(t *testing.T) {
		body := "a1,2026-03-01 10:00:00 UTC,Staking Income,XYZ,0.02,USD,$200.00,$4.00,$6.15,$2.15,Staking payout\n" +
			"a2,2026-03-02 10:00:00 UTC,Staking Income,XYZ,0.02,USD,$200.00,$4.00,$6.15,$2.15,Staking payout\n" +
			"a3,2026-03-03 10:00:00 UTC,Staking Income,XYZ,0.02,USD,$200.00,$4.00,$6.15,$2.15,Staking payout\n" +
			"a4,2026-03-04 10:00:00 UTC,Buy,ABC,1,USD,$100.00,$100.00,-$100.50,$0.50,Buy shares\n"
		rows := exchangeRewardRows(t, body, map[int]string{2: "reward", 3: "reward", 4: "reward"})
		for i := range 3 {
			wantExchangeReward(t, rows[i], "XYZ", "0.02")
		}
		if !rows[3].Valid() || rows[3].Activity != "buy" || rows[3].Cash == nil || rows[3].Cash.String() != "-100.5" {
			t.Errorf("buy line = %+v, want buy 1 ABC for -100.5 cash", rows[3])
		}
	})

	t.Run("near-zero value does not match its fee", func(t *testing.T) {
		body := "a1,2026-03-01 10:00:00 UTC,Staking Income,XYZ,0.02,USD,$200.00,$4.00,$6.15,$2.15,Good payout\n" +
			"a2,2026-03-02 10:00:00 UTC,Staking Income,XYZ,0.03,USD,$200.00,$6.00,$9.225,$3.225,Good payout\n" +
			"a3,2026-03-03 10:00:00 UTC,Staking Income,XYZ,0.001,USD,$1.00,$0.001,$5.00,$5.00,Tiny value\n"
		rows := exchangeRewardRows(t, body, map[int]string{2: "reward", 3: "reward", 4: "reward"})
		wantExchangeReward(t, rows[0], "XYZ", "0.02")
		wantExchangeReward(t, rows[1], "XYZ", "0.03")
		wantExchangeOpen(t, rows[2])
	})

	t.Run("a coincidental balance is not a fee", func(t *testing.T) {
		header := "ID,Date,Activity,Asset,Quantity,Currency,Price,Subtotal,Amount,Balance,Description\n"
		body := "a1,2026-03-01 10:00:00 UTC,Reward,XYZ,1,USD,$100.00,$100.00,$100.00,$1000.00,No fee\n" +
			"a2,2026-03-02 10:00:00 UTC,Reward,XYZ,2,USD,$100.00,$200.00,$200.00,$1200.00,No fee\n" +
			"a3,2026-03-03 10:00:00 UTC,Staking Income,XYZ,0.02,USD,$200.00,$4.00,$6.15,$2.15,Coincidence\n"
		res, err := ParseWithActivities(strings.NewReader(header+body), ColumnMapping{}, map[int]string{4: "reward"})
		if err != nil {
			t.Fatalf("ParseWithActivities: %v", err)
		}
		if !res.Rows[0].Valid() || !res.Rows[1].Valid() {
			t.Fatalf("plain rows = %+v, %+v, want valid rewards", res.Rows[0], res.Rows[1])
		}
		wantExchangeOpen(t, res.Rows[2])
	})

	t.Run("a coincidental subtotal is not a fee", func(t *testing.T) {
		header := "ID,Date,Activity,Asset,Quantity,Currency,Price,Subtotal,Amount,Description\n"
		body := "a1,2026-03-01 10:00:00 UTC,Reward,XYZ,1,USD,$100.00,$100.00,$100.00,No fee\n" +
			"a2,2026-03-02 10:00:00 UTC,Reward,XYZ,2,USD,$100.00,$200.00,$200.00,No fee\n" +
			"a3,2026-03-03 10:00:00 UTC,Staking Income,XYZ,0.02,USD,$200.00,$2.15,$6.15,Coincidence\n"
		res, err := ParseWithActivities(strings.NewReader(header+body), ColumnMapping{}, map[int]string{4: "reward"})
		if err != nil {
			t.Fatalf("ParseWithActivities: %v", err)
		}
		if !res.Rows[0].Valid() || !res.Rows[1].Valid() {
			t.Fatalf("plain rows = %+v, %+v, want valid rewards", res.Rows[0], res.Rows[1])
		}
		wantExchangeOpen(t, res.Rows[2])
	})
}
