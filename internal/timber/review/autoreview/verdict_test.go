package autoreview_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nnutter/timber/internal/timber/review/autoreview"
)

func TestVerdictValidate(t *testing.T) {
	good := autoreview.Verdict{Decision: "approve", Reason: "equivalent", Evidence: []string{"same behavior"}, Model: "model", ResponseID: "response"}
	require.NoError(t, good.Validate())
	for _, change := range []func(*autoreview.Verdict){
		func(v *autoreview.Verdict) { v.Decision = "yes" },
		func(v *autoreview.Verdict) { v.Reason = " " },
		func(v *autoreview.Verdict) { v.Evidence = nil },
		func(v *autoreview.Verdict) { v.Evidence = []string{" "} },
		func(v *autoreview.Verdict) { v.Model = "" },
		func(v *autoreview.Verdict) { v.ResponseID = "" },
	} {
		v := good
		change(&v)
		require.Error(t, v.Validate())
	}
}
