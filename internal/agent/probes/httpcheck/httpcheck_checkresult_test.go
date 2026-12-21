package httpcheck

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"senhub-agent.go/internal/agent/probes/dbcommon"
)

func TestCheckResult_FollowsTheCheckAcceptance(t *testing.T) {
	cases := []struct {
		name           string
		status         int
		body           string
		expectedStatus int
		contentMatch   string
		wantResult     float64
		wantUp         float64
	}{
		{name: "expected_404_gets_404", status: http.StatusNotFound, expectedStatus: 404, wantResult: float64(dbcommon.CheckOK), wantUp: 1},
		{name: "expected_404_gets_200", status: http.StatusOK, expectedStatus: 404, wantResult: float64(dbcommon.CheckProtocolError), wantUp: 0},
		{name: "expected_404_gets_500", status: http.StatusInternalServerError, expectedStatus: 404, wantResult: float64(dbcommon.CheckTargetDown), wantUp: 0},
		{name: "no_expectation_gets_200", status: http.StatusOK, wantResult: float64(dbcommon.CheckOK), wantUp: 1},
		{name: "no_expectation_gets_404", status: http.StatusNotFound, wantResult: float64(dbcommon.CheckConfigError), wantUp: 0},
		{name: "no_expectation_gets_503", status: http.StatusServiceUnavailable, wantResult: float64(dbcommon.CheckTargetDown), wantUp: 0},
		{name: "no_expectation_content_mismatch", status: http.StatusOK, body: "degraded", contentMatch: "HEALTHY", wantResult: float64(dbcommon.CheckProtocolError), wantUp: 0},
		{name: "expected_404_content_match", status: http.StatusNotFound, body: "gone", expectedStatus: 404, contentMatch: "gone", wantResult: float64(dbcommon.CheckOK), wantUp: 1},
		{name: "expected_404_content_mismatch", status: http.StatusNotFound, body: "x", expectedStatus: 404, contentMatch: "gone", wantResult: float64(dbcommon.CheckProtocolError), wantUp: 0},
		{name: "no_expectation_gets_302", status: http.StatusFound, wantResult: float64(dbcommon.CheckOK), wantUp: 1},
		{name: "expected_404_gets_302", status: http.StatusFound, expectedStatus: 404, wantResult: float64(dbcommon.CheckProtocolError), wantUp: 0},
		{name: "status_failure_wins_over_content", status: http.StatusServiceUnavailable, body: "x", contentMatch: "HEALTHY", wantResult: float64(dbcommon.CheckTargetDown), wantUp: 0},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				if _, err := w.Write([]byte(tc.body)); err != nil {
					t.Errorf("write: %v", err)
				}
			}))
			defer srv.Close()

			config := map[string]interface{}{
				"targets": []interface{}{srv.URL},
			}
			if tc.expectedStatus > 0 {
				config["expected_status"] = tc.expectedStatus
			}
			if tc.contentMatch != "" {
				config["content_match"] = tc.contentMatch
			}

			p := newTestProbe(t, config)
			dps, err := p.Collect()
			if err != nil {
				t.Fatalf("Collect: %v", err)
			}

			var result, up *float64
			for i := range dps {
				switch dps[i].Name {
				case "senhub.probe.check.result":
					v := dps[i].Value
					result = &v
				case "senhub.httpcheck.up":
					v := dps[i].Value
					up = &v
				}
			}
			if result == nil {
				t.Fatalf("datapoint senhub.probe.check.result missing")
			}
			if up == nil {
				t.Fatalf("datapoint senhub.httpcheck.up missing")
			}
			if *result != tc.wantResult {
				t.Fatalf("check.result = %v, want %v", *result, tc.wantResult)
			}
			if *up != tc.wantUp {
				t.Fatalf("httpcheck.up = %v, want %v", *up, tc.wantUp)
			}
		})
	}
}
