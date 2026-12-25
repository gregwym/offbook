package ingestion

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestReadHoldings(t *testing.T) {
	today := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct{ name, file, want string }{
		{
			"a day per line",
			"Symbol,Quantity,Price,Market Value,As Of\nVTI,10,$100.00,\"$1,000.00\",2026-12-01\nAAPL,5,40,200,2026-12-01\n",
			"VTI 10 worth 1000 on 2026-12-01; AAPL 5 worth 200 on 2026-12-01",
		},
		{
			"a day above the table, sweep cash, cash and margin shares",
			"\"Positions for account ...123 as of 04:00 PM ET, 12/23/2026\"\n\n" +
				"Symbol,Description,Quantity,Price,Mkt Val (Market Value),Security Type\n" +
				"VOO,Index fund,2.5,400,\"$1,000.00\",ETFs & Closed End Funds\nVOO,Index fund,1.5,400,$600.00,ETFs & Closed End Funds\n" +
				"Cash & Cash Investments,--,--,--,$42.10,Cash and Money Market\nAccount Total,--,--,--,\"$1,642.10\",--\n",
			"fund VOO 4 worth 1600 on 2026-12-23; cash 42.1 on 2026-12-23",
		},
		{
			"a day below the table, a money market fund without units",
			"Account Number,Symbol,Description,Quantity,Last Price,Current Value,Type\nX1,SPAXX**,Government money market,,,$12.00,Cash\nX1,MSFT,Software,3,$400.00,$1200.00,Margin\nX1,Pending Activity,,,,$5.00,\n\n\"Date downloaded Dec-22-2026 6:12 p.m ET\"\n",
			`MSFT 3 worth 1200 on 2026-12-22; "PENDING ACTIVITY" invalid symbol "Pending Activity"; cash 12 on 2026-12-22`,
		},
		{
			"purchase lots, a sold holding, a short position and no day at all",
			"Symbol,Last Price $,Quantity,Value $\nNVDA,150,10,1500\n12/01/2025,150,6,900\n12/05/2025,150,4,600\nOLD,3,0,0\nBAD,1,-2,-2\nCASH,,,75\n",
			`NVDA 10 worth 1500 on 2026-12-24; OLD 0 worth 0 on 2026-12-24; "BAD" negative quantity; cash 75 on 2026-12-24`,
		},
		{
			"dated shares and undated cash",
			"Symbol,Quantity,Value,As Of\nVTI,1,100,2026-05-20\nCash,,25,\nDate downloaded Dec-22-2026\n",
			"VTI 1 worth 100 on 2026-05-20; cash 25 on 2026-05-20",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ext, ok, err := readHoldings([]byte(tc.file), today)
			if !ok || err != nil {
				t.Fatalf("ok %v, err %v", ok, err)
			}
			var got []string
			for _, p := range ext.Positions {
				if !p.Valid() {
					got = append(got, fmt.Sprintf("%q %s", p.Symbol, p.Err))
					continue
				}
				got = append(got, strings.TrimSpace(fmt.Sprintf("%s %s %s worth %s on %s", p.AssetKind, p.Symbol, p.Quantity, p.Value, p.AsOf.Format(time.DateOnly))))
			}
			for _, r := range ext.Rows {
				if !r.Report() || !r.Valid() {
					t.Fatalf("a snapshot has no money movement: %+v", r)
				}
				got = append(got, fmt.Sprintf("cash %s on %s", r.Amount, r.Date.Format(time.DateOnly)))
			}
			if s := strings.Join(got, "; "); s != tc.want {
				t.Fatalf("got  %s\nwant %s", s, tc.want)
			}
		})
	}

	for _, activity := range []string{
		"Run Date,Action,Symbol,Quantity,Amount\n12/01/2026,YOU BOUGHT,VTI,1,-100\n",
		"Date,Description,Amount\n2026-12-01,Coffee,-4\n",
		"Symbol,Quantity,Transaction Type\nVTI,1,Buy\n",
		"Time,Symbol,Side,Quantity,Price,Fee\n2026-12-01T10:00:00Z,VTI,BUY,1,100,0\n",
	} {
		if _, ok, _ := readHoldings([]byte(activity), today); ok {
			t.Fatalf("activity read as holdings: %s", activity)
		}
	}
	for name, file := range map[string]string{
		"an account column":        "Account Number,Symbol,Quantity\n1,VTI,1\n2,VTI,1\n",
		"a table per account":      "Individual ...123\nSymbol,Quantity\nVTI,1\n\nRoth IRA ...456\nSymbol,Quantity\nVTI,1\n",
		"titles without numbers":   "Individual\nSymbol,Quantity\nVTI,1\nRoth IRA\nSymbol,Quantity\nVTI,1\n",
		"titles under one header":  "Symbol,Quantity\nAccount: X1234\nVTI,1\nAccount: X9876\nVTI,1\n",
		"names under one header":   "Symbol,Quantity\nAccount: Taxable\nVTI,1\nAccount: Roth IRA\nVTI,1\n",
		"bare names, one header":   "Symbol,Quantity\nIndividual\nVTI,1\nRoth IRA\nVTI,1\n",
		"a name above and a name":  "Account: Taxable\nSymbol,Quantity\nVTI,1\nAccount: Roth IRA\nVTI,1\n",
		"only the second is named": "Symbol,Quantity\nVTI,1\nRoth IRA\nVTI,1\n",
		"one name inside another":  "Symbol,Quantity\nIRA\nVTI,1\nRoth IRA\nVTI,1\n",
		"totals under one header":  "Symbol,Quantity,Value\nVTI,1,100\nAccount Total,,100\nVTI,1,100\nAccount Total,,100\n",
		"repeated headers, column": "Account,Symbol,Quantity\nA,VTI,1\nAccount,Symbol,Quantity\nB,VTI,1\n",
	} {
		if _, _, err := readHoldings([]byte(file), today); !errors.Is(err, ErrSeveralAccounts) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	for name, file := range map[string]string{
		"a full and a masked number": "Account X12345678\nSymbol,Quantity,Value\nVTI,1,100\nTotal,,100\n\nAccount value as of 2026-12-23 for ...678\n",
		"groups of holdings":         "Account: Taxable\nSymbol,Quantity\nIndividual Stocks\nAAPL,1\nETFs\nVTI,1\nAccount: Taxable\nVOO,1\n",
		"a note after the table":     "Roth IRA\nSymbol,Quantity\nVTI,1\n\nThis is not an account statement.\n",
		"the same account again":     "Account,Symbol,Quantity\nA,VTI,1\nAccount,Symbol,Quantity\nA,VOO,1\n",
	} {
		if _, _, err := readHoldings([]byte(file), today); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
}
