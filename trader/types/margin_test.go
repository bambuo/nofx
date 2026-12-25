package types

import "testing"

func TestParseMarginAmounts(t *testing.T) {
	for _, test := range []struct {
		equity, position, orders, want string
	}{
		{"100", "0", "0", "0"},
		{"100", "19.5", "2.25", "21.75"},
		{"0", "0", "0", ""},
		{"100", "", "0", ""},
		{"100", "0", "-1", ""},
		{"100", "0", "NaN", ""},
	} {
		_, used, ok := ParseMarginAmounts(test.equity, test.position, test.orders)
		if ok != (test.want != "") || (ok && used.String() != test.want) {
			t.Errorf("%+v: got %s, %t", test, used, ok)
		}
	}
}
