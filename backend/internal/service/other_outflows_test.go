package service_test

import (
	"strings"
	"testing"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service"
)

// outflows writes other outflows as "key amount, key amount".
func outflows(list []service.OtherOutflow) string {
	parts := make([]string, 0, len(list))
	for _, o := range list {
		parts = append(parts, o.Key+" "+o.Amount)
	}
	return strings.Join(parts, ", ")
}

func TestUnsecuredLoan_DefaultFromWords(t *testing.T) {
	for _, tc := range []struct {
		kind, name string
		want       bool
	}{
		{"loan", "Example Student Loan", true},
		{"loan", "Personal loan", true},
		{"loan", "Example Mortgage", false},
		{"loan", "Student Housing Mortgage", false},
		{"loan", "Auto Loan", false},
		{"loan", "Loan 1234", false},
		{"checking", "Student Checking", false},
	} {
		if got := model.UnsecuredLoan(tc.kind, tc.name); got != tc.want {
			t.Errorf("UnsecuredLoan(%s, %s) = %v, want %v", tc.kind, tc.name, got, tc.want)
		}
	}
}
