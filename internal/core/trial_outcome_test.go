package core

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParseTrialOutcome(t *testing.T) {
	for in, want := range map[string]TrialOutcome{
		"pass": OutcomePass, "PASS": OutcomePass, " Fail ": OutcomeFail,
		"Inconclusive": OutcomeInconclusive, "partial": OutcomePartial,
		"": "", "Flaky": "Flaky", "passed": "passed",
	} {
		require.Equal(t, want, ParseTrialOutcome(in), "%q", in)
	}
}
