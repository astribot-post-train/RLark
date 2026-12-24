package observability

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestProbeWindowAccountsForEveryProbe(t *testing.T) {
	outcomes := []ProbeOutcome{ProbeSucceeded, ProbeTimedOut, ProbeBusy}
	valid := ProbeWindow{Outcomes: outcomes, TimeoutCount: 1, RTTMicroseconds: []int64{1000}, ConnectMicroseconds: []int64{500}}
	require.NoError(t, valid.validate())
	for name, window := range map[string]ProbeWindow{
		"no probe":           {},
		"no outcome":         {TimeoutCount: 1},
		"uncounted timeout":  {Outcomes: outcomes, RTTMicroseconds: []int64{1000}, ConnectMicroseconds: []int64{500}},
		"no connect time":    {Outcomes: outcomes, TimeoutCount: 1, RTTMicroseconds: []int64{1000}},
		"too many":           {Outcomes: make([]ProbeOutcome, maxProbeSamples+1)},
		"negative timeouts":  {Outcomes: []ProbeOutcome{ProbeBusy}, TimeoutCount: -1},
		"impossible latency": {Outcomes: outcomes, TimeoutCount: 1, RTTMicroseconds: []int64{-1}, ConnectMicroseconds: []int64{500}},
	} {
		require.Error(t, window.validate(), name)
	}
}
