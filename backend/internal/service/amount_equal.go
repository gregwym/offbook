package service

import (
	"crypto/sha256"
	"fmt"
	"math/big"
	"strconv"

	"github.com/shopspring/decimal"
)

// powersOfTen keeps the powers decimal comparisons need. Amounts read from the
// ledger have the column's 18 decimals while parsed statement amounts keep
// the decimals they were printed with; every comparison between them used to
// compute 10^n again. Comparing two previews of one account hits that path
// once per ledger row, so the powers are made once.
var powersOfTen = func() [64]*big.Int {
	var p [64]*big.Int
	n := big.NewInt(1)
	ten := big.NewInt(10)
	for i := range p {
		p[i] = new(big.Int).Set(n)
		n.Mul(n, ten)
	}
	return p
}()

// amountEqual is decimal.Equal with the powers already at hand. Very large
// exponent gaps (never produced by ledger amounts) use the library's path.
func amountEqual(a, b decimal.Decimal) bool {
	if a.Exponent() == b.Exponent() {
		return a.Equal(b)
	}
	ac, bc := a.Coefficient(), b.Coefficient()
	ae, be := a.Exponent(), b.Exponent()
	if ae > be {
		diff := int(ae - be)
		if diff >= len(powersOfTen) {
			return a.Equal(b)
		}
		return new(big.Int).Mul(ac, powersOfTen[diff]).Cmp(bc) == 0
	}
	diff := int(be - ae)
	if diff >= len(powersOfTen) {
		return a.Equal(b)
	}
	return ac.Cmp(new(big.Int).Mul(bc, powersOfTen[diff])) == 0
}

// checksumSourceKey is checksum(documentHash, line) without building an
// interface slice for every row of every waiting file.
func checksumSourceKey(documentHash string, line int) string {
	buf := make([]byte, 0, len(documentHash)+16)
	buf = append(buf, '[', '"')
	buf = append(buf, documentHash...)
	buf = append(buf, '"', ',')
	buf = strconv.AppendInt(buf, int64(line), 10)
	buf = append(buf, ']')
	return fmt.Sprintf("%x", sha256.Sum256(buf))
}
