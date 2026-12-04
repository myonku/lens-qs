package ledger

import "testing"

func TestOQCCompletionTarget(t *testing.T) {
	for _, test := range []struct{ qualified, want int64 }{
		{0, 0}, {1, 1}, {100, 100},
		{101, 100}, {1_200, 100},
		{1_201, 125}, {3_200, 125},
		{3_201, 200}, {10_000, 200},
		{10_001, 315}, {35_000, 315},
		{35_001, 500}, {150_000, 500},
		{150_001, 800}, {500_000, 800},
		{500_001, 1_250}, {MaxQuantity, 1_250},
	} {
		if got := oqcCompletionTarget(test.qualified); got != test.want {
			t.Errorf("qualified output %d: target %d, want %d", test.qualified, got, test.want)
		}
	}
}
