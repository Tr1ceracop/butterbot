package domain

import "testing"

func TestContextUsagePercent(t *testing.T) {
	for _, testCase := range []struct {
		usage ContextUsage
		want  int
	}{
		{ContextUsage{UsedTokens: 24000, WindowTokens: 200000}, 12},
		{ContextUsage{UsedTokens: 199999, WindowTokens: 200000}, 99},
		{ContextUsage{UsedTokens: 24000}, 0},
	} {
		if got := testCase.usage.Percent(); got != testCase.want {
			t.Errorf("%+v: %d, want %d", testCase.usage, got, testCase.want)
		}
	}
}
