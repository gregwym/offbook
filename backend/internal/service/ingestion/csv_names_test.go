package ingestion

import (
	"maps"
	"strings"
	"testing"
)

// The column with the names is known by what it does, whatever its heading is.
func TestParseCSV_NamesOfSecurities(t *testing.T) {
	for _, c := range []struct {
		name, head string
		rows       []string
		want       map[string]string
	}{
		{"any heading", "Date,Activity,Symbol,Papier,Quantity,Amount", []string{
			"2026-05-01,Buy,AAA,Alder Foods Inc,2,-20", "2026-05-02,Buy,BBB,Birch Total Market Fund,1,-10", "2026-05-03,Dividend,AAA,Alder Foods Inc,,1"},
			map[string]string{"AAA": "Alder Foods Inc", "BBB": "Birch Total Market Fund"}},
		{"not the account, the exchange, an identifier or a price", "Date,Activity,Symbol,Account,Market,Number,Price,Quantity,Amount", []string{
			"2026-05-01,Buy,AAA,Joint account,North,ZZ0123456789,10,2,-20", "2026-05-02,Buy,BBB,Joint account,South,ZZ9876543210,11,1,-11", "2026-05-03,Buy,CCC,Joint account,North,ZZ5555512345,12,1,-12"}, nil},
		{"one symbol cannot tell", "Date,Activity,Symbol,Papier,Quantity,Amount", []string{"2026-05-01,Buy,AAA,Alder Foods Inc,2,-20"}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			res, err := Parse(strings.NewReader(c.head+"\n"+strings.Join(c.rows, "\n")+"\n"), ColumnMapping{})
			if err != nil {
				t.Fatal(err)
			}
			if !maps.Equal(res.Names, c.want) {
				t.Errorf("names %v, want %v", res.Names, c.want)
			}
		})
	}
}
