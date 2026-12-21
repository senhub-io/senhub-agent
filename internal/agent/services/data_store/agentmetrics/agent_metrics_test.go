package agentmetrics

import (
	"strings"
	"testing"
	"time"

	"senhub-agent.go/internal/agent/services/agentstate"
	"senhub-agent.go/internal/agent/services/data_store/otelmapper"
)

func TestBuildAgentRecords_AlwaysIncludesCoreMetrics(t *testing.T) {
	snap := AgentMetricsSnapshot{
		StartTime:    time.Now().Add(-5 * time.Minute),
		CacheEntries: 42,
		ProbesActive: 3,
	}
	// collect.errors is emitted only once an error has occurred (per-label,
	// emitted-when-touched), so keep the global counter clean for this
	// always-on-core-metrics count.
	resetTouchedCountersForTest(t)

	recs := BuildAgentRecords(snap)
	// 35 records when neither build info nor http_requests is set and no
	// collect errors / OTLP export errors / drops / checkpoint errors
	// have occurred yet:
	//   7 core         (uptime, cache.entries, probes.{active,total,healthy},
	//                   transformer.fallback, collect.in_flight)
	//  12 OTLP push    (metrics.pushed, logs.pushed, spans.relayed,
	//                   logs.relayed, metrics.relayed,
	//                   dropped_log_records,
	//                   dropped_span_batches, keepalive_points,
	//                   buffer.fill_ratio, store_size,
	//                   export.duration{window=last},
	//                   export.duration{window=mean})
	//   3 OTLP checkpoint (size, last_save_age, restored_entries)
	//   1 OTLP parallel  (sub_batches)
	//   4 OTLP logs queue (queue.records, queue.bytes, logs.queued,
	//                   logs.replayed)
	//   2 OTLP failover (active_endpoint_index, endpoint_switches)
	//   6 process      (cpu.time, memory.{resident,heap}, goroutines,
	//                   gc.cycles, open_fds)
	//
	// plus `senhub.agent.otlp.export.errors`, one series per signal, and
	// `senhub.agent.otlp.dropped`, one per known reason, both from 0
	// (#972: an absent series read as "no error" on a healthy agent).
	// `senhub.agent.collect.errors{probe,reason}`,
	// `senhub.agent.cache.dropped{reason=...}` and
	// `senhub.agent.otlp.checkpoint.errors{stage=...}` are emitted only
	// when their counter has been touched, so they don't count here.
	// The entity-event hand-off adds four OpenTelemetry SDK series:
	// processed, processed{error.type=queue_full}, queue.size, capacity;
	// plus senhub.agent.entity.attribute.conflicts and .duplicates.merged;
	// plus senhub.agent.self_logs.published and .dropped;
	// plus the four queue series of each signal that keeps a request queue;
	// plus `senhub.agent.otlp.throttled`, one series per signal from 0;
	// plus senhub.agent.probes.target_down.
	want := 36 + 6 + 2 + 2*len(agentstate.OTLPSignals) + len(agentstate.OTLPDropReasons) + 4*len(agentstate.OTLPQueuedSignals)
	if len(recs) != want {
		t.Fatalf("expected %d records (no build info, no http requests, no collect errors, no checkpoint errors), got %d", want, len(recs))
	}

	names := map[string]bool{}
	for _, r := range recs {
		names[r.Name] = true
	}
	for _, want := range []string{
		"senhub.agent.uptime_seconds",
		"senhub.agent.otlp.throttled",
		"senhub.agent.cache.entries",
		"senhub.agent.probes.active",
		"senhub.agent.probe.count",
		"senhub.agent.probes.healthy",
		"senhub.agent.transformer.fallback",
		"senhub.agent.collect.in_flight",
		"senhub.agent.otlp.metrics.pushed",
		"senhub.agent.otlp.logs.pushed",
		"senhub.agent.otlp.spans.relayed",
		"senhub.agent.otlp.logs.relayed",
		"senhub.agent.otlp.metrics.relayed",
		"senhub.agent.otlp.dropped_log_records",
		"senhub.agent.otlp.dropped_span_batches",
		"senhub.agent.otlp.keepalive_points",
		"senhub.agent.otlp.buffer.fill_ratio",
		"senhub.agent.otlp.store_size",
		"senhub.agent.otlp.export.duration",
		"senhub.agent.otlp.checkpoint.size",
		"senhub.agent.otlp.checkpoint.last_save_age",
		"senhub.agent.otlp.checkpoint.restored_entries",
		"senhub.agent.otlp.parallel.sub_batches",
		"senhub.agent.process.cpu.time",
		"senhub.agent.process.memory.resident",
		"senhub.agent.process.memory.heap",
		"senhub.agent.process.goroutines",
		"senhub.agent.process.gc.cycles",
		"senhub.agent.process.open_fds",
	} {
		if !names[want] {
			t.Errorf("missing record: %q", want)
		}
	}

	// Uptime should be ~300s give or take a few ms.
	for _, r := range recs {
		if r.Name == "senhub.agent.uptime_seconds" {
			if r.Value < 299 || r.Value > 305 {
				t.Errorf("uptime out of expected band: got %v", r.Value)
			}
		}
		if r.Name == "senhub.agent.cache.entries" && r.Value != 42 {
			t.Errorf("cache.entries: got %v, want 42", r.Value)
		}
		if r.Name == "senhub.agent.probes.active" && r.Value != 3 {
			t.Errorf("probes.active: got %v, want 3", r.Value)
		}
	}
}

func TestBuildAgentRecords_BuildInfoEmittedWhenSet(t *testing.T) {
	snap := AgentMetricsSnapshot{
		StartTime:    time.Now(),
		BuildVersion: "0.1.88-beta",
		BuildCommit:  "abc1234",
	}
	recs := BuildAgentRecords(snap)
	var buildRec *otelmapper.OtelRecord
	for i := range recs {
		if recs[i].Name == "senhub.agent.build_info" {
			buildRec = &recs[i]
			break
		}
	}
	if buildRec == nil {
		t.Fatal("expected senhub.agent.build_info record")
	}
	if buildRec.Value != 1 {
		t.Errorf("build.info value: got %v, want 1", buildRec.Value)
	}
	if buildRec.Attributes["version"] != "0.1.88-beta" {
		t.Errorf("version label: got %q, want 0.1.88-beta", buildRec.Attributes["version"])
	}
	if buildRec.Attributes["commit"] != "abc1234" {
		t.Errorf("commit label: got %q, want abc1234", buildRec.Attributes["commit"])
	}
}

func TestBuildAgentRecords_BuildInfoCarriesOSInfo(t *testing.T) {
	snap := AgentMetricsSnapshot{
		StartTime:    time.Now(),
		BuildVersion: "1.2.3",
		OSInfo:       map[string]string{"os.build_id": "6.8.0-45"},
	}
	recs := BuildAgentRecords(snap)
	var buildRec *otelmapper.OtelRecord
	for i := range recs {
		if recs[i].Name == "senhub.agent.build_info" {
			buildRec = &recs[i]
			break
		}
	}
	if buildRec == nil {
		t.Fatal("senhub.agent.build_info record missing")
	}
	if buildRec.Attributes["os.build_id"] != "6.8.0-45" {
		t.Errorf("os.build_id label: got %q, want 6.8.0-45", buildRec.Attributes["os.build_id"])
	}
}

func TestBuildAgentRecords_OmitBuildInfoWhenEmpty(t *testing.T) {
	snap := AgentMetricsSnapshot{StartTime: time.Now()}
	recs := BuildAgentRecords(snap)
	for _, r := range recs {
		if r.Name == "senhub.agent.build_info" {

			t.Errorf("build.info should not be emitted when version+commit are empty")
		}
	}
}

func TestBuildAgentRecords_HTTPRequestsPerEndpoint(t *testing.T) {
	snap := AgentMetricsSnapshot{
		StartTime:     time.Now(),
		ProbesTotal:   5,
		ProbesHealthy: 4,
		HTTPRequestsByEndpoint: map[string]uint64{
			"/api/{agentkey}/prtg/metrics":       123,
			"/api/{agentkey}/prometheus/metrics": 45,
			"/health":                            789,
		},
	}
	recs := BuildAgentRecords(snap)

	httpRecs := 0
	endpointsSeen := map[string]float64{}
	for _, r := range recs {
		if r.Name == "senhub.agent.http.requests" {
			httpRecs++
			endpointsSeen[r.Attributes["endpoint"]] = r.Value
		}
	}
	if httpRecs != 3 {
		t.Errorf("expected 3 HTTP request records, got %d", httpRecs)
	}
	if endpointsSeen["/health"] != 789 {
		t.Errorf("/health count: got %v, want 789", endpointsSeen["/health"])
	}

	// Also verify probes.healthy value
	for _, r := range recs {
		if r.Name == "senhub.agent.probes.healthy" && r.Value != 4 {
			t.Errorf("probes.healthy: got %v, want 4", r.Value)
		}
	}
}

func TestBuildAgentRecords_CollectErrorsEmittedPerLabel(t *testing.T) {
	agentstate.ResetCollectErrorsForTest()
	t.Cleanup(agentstate.ResetCollectErrorsForTest)

	snap := AgentMetricsSnapshot{StartTime: time.Now()}
	for _, r := range BuildAgentRecords(snap) {
		if r.Name == "senhub.agent.collect.errors" {
			t.Fatalf("collect.errors should not be emitted before any error occurred")
		}
	}

	agentstate.IncrementCollectErrors("redfish", "timeout")
	agentstate.IncrementCollectErrors("redfish", "timeout")
	agentstate.IncrementCollectErrors("mysql", "route")

	seen := map[string]float64{}
	var unit, typ string
	for _, r := range BuildAgentRecords(snap) {
		if r.Name != "senhub.agent.collect.errors" {
			continue
		}
		seen[r.Attributes["probe"]+"/"+r.Attributes["reason"]] = r.Value
		unit, typ = r.Unit, r.Type
	}
	if len(seen) != 2 {
		t.Fatalf("expected 2 collect.errors series, got %d (%v)", len(seen), seen)
	}
	if seen["redfish/timeout"] != 2 {
		t.Errorf("redfish/timeout: got %v, want 2", seen["redfish/timeout"])
	}
	if seen["mysql/route"] != 1 {
		t.Errorf("mysql/route: got %v, want 1", seen["mysql/route"])
	}
	if unit != "{error}" || typ != "counter" {
		t.Errorf("unit/type: got %q/%q, want {error}/counter", unit, typ)
	}
}

func TestBuildAgentRecords_CacheDroppedEmittedPerReason(t *testing.T) {
	agentstate.ResetHTTPCacheDroppedForTest()
	t.Cleanup(agentstate.ResetHTTPCacheDroppedForTest)

	snap := AgentMetricsSnapshot{StartTime: time.Now()}
	for _, r := range BuildAgentRecords(snap) {
		if r.Name == "senhub.agent.cache.dropped" {
			t.Fatalf("cache.dropped should not be emitted before any drop occurred")
		}
	}

	agentstate.IncrementHTTPCacheDropped("http_cache_cap")
	agentstate.IncrementHTTPCacheDropped("http_cache_cap")

	var rec *otelmapper.OtelRecord
	recs := BuildAgentRecords(snap)
	for i := range recs {
		if recs[i].Name == "senhub.agent.cache.dropped" {
			rec = &recs[i]
			break
		}
	}
	if rec == nil {
		t.Fatal("expected senhub.agent.cache.dropped record after drops")
	}
	if rec.Attributes["reason"] != "http_cache_cap" {
		t.Errorf("reason: got %q, want http_cache_cap", rec.Attributes["reason"])
	}
	if rec.Value != 2 {
		t.Errorf("value: got %v, want 2", rec.Value)
	}
	if rec.Type != "counter" {
		t.Errorf("type: got %q, want counter", rec.Type)
	}
}

func TestBuildAgentRecords_ExportSentPerStrategyAndSignal(t *testing.T) {
	agentstate.ResetExportActivityForTest()
	t.Cleanup(agentstate.ResetExportActivityForTest)

	snap := AgentMetricsSnapshot{StartTime: time.Now()}
	for _, r := range BuildAgentRecords(snap) {
		if r.Name == "senhub.agent.export.sent" {
			t.Fatalf("export.sent should not be emitted before any success")
		}
	}

	agentstate.RecordExportSuccess("senhub")
	agentstate.RecordExportSuccess("senhub")
	agentstate.RecordExportSuccess("otlp/logs")

	var sent []otelmapper.OtelRecord
	for _, r := range BuildAgentRecords(snap) {
		if r.Name == "senhub.agent.export.sent" {
			sent = append(sent, r)
		}
	}
	if len(sent) != 2 {
		t.Fatalf("got %d export.sent records, want 2", len(sent))
	}
	byStrategy := map[string]otelmapper.OtelRecord{}
	for _, r := range sent {
		byStrategy[r.Attributes["strategy"]] = r
	}
	senhub := byStrategy["senhub"]
	if senhub.Value != 2 {
		t.Errorf("senhub value: got %v, want 2", senhub.Value)
	}
	if _, ok := senhub.Attributes["signal"]; ok {
		t.Errorf("senhub record should carry no signal attribute, got %+v", senhub.Attributes)
	}
	otlp := byStrategy["otlp"]
	if otlp.Attributes["signal"] != "logs" {
		t.Errorf("otlp signal: got %q, want logs", otlp.Attributes["signal"])
	}
	if otlp.Value != 1 {
		t.Errorf("otlp value: got %v, want 1", otlp.Value)
	}
}

func TestBuildAgentRecords_LicenseInvalidIsZeroAfterAValidLicense(t *testing.T) {
	agentstate.ResetLicenseInvalidForTest()
	t.Cleanup(agentstate.ResetLicenseInvalidForTest)

	agentstate.ClearLicenseInvalid()

	got := map[string]float64{}
	for _, r := range BuildAgentRecords(AgentMetricsSnapshot{StartTime: time.Now()}) {
		if r.Name == "senhub.agent.license.invalid" {
			got[r.Attributes["reason"]] = r.Value
		}
	}
	for _, reason := range []string{"validation_failed", "binding_mismatch", "expired_no_grace"} {
		v, ok := got[reason]
		if !ok {
			t.Errorf("license.invalid{reason=%s} absent after a valid licence", reason)
		} else if v != 0 {
			t.Errorf("license.invalid{reason=%s} = %v, want 0", reason, v)
		}
	}
}

func TestBuildAgentRecords_OTLPReceiverIngestEmittedPerSignal(t *testing.T) {
	agentstate.ResetOTLPReceiverCountersForTest()
	t.Cleanup(agentstate.ResetOTLPReceiverCountersForTest)

	snap := AgentMetricsSnapshot{StartTime: time.Now()}
	for _, r := range BuildAgentRecords(snap) {
		if r.Name == "senhub.agent.otlp_receiver.ingested" || r.Name == "senhub.agent.otlp_receiver.dropped" {
			t.Fatalf("otlp_receiver counters should not be emitted before any traffic")
		}
	}

	agentstate.IncrementOTLPReceiverIngested("traces", 5)
	agentstate.IncrementOTLPReceiverDropped("logs", "no_sink", 3)

	var ingested, dropped *otelmapper.OtelRecord
	recs := BuildAgentRecords(snap)
	for i := range recs {
		switch recs[i].Name {
		case "senhub.agent.otlp_receiver.ingested":
			ingested = &recs[i]
		case "senhub.agent.otlp_receiver.dropped":
			dropped = &recs[i]
		}
	}
	if ingested == nil || ingested.Attributes["signal"] != "traces" || ingested.Value != 5 {
		t.Errorf("ingested record = %+v, want signal=traces value=5", ingested)
	}
	if dropped == nil || dropped.Attributes["signal"] != "logs" || dropped.Attributes["reason"] != "no_sink" || dropped.Value != 3 {
		t.Errorf("dropped record = %+v, want signal=logs reason=no_sink value=3", dropped)
	}
}

func TestBuildAgentRecords_NoHTTPRecordsWhenMapEmpty(t *testing.T) {
	snap := AgentMetricsSnapshot{StartTime: time.Now()}
	recs := BuildAgentRecords(snap)
	for _, r := range recs {
		if r.Name == "senhub.agent.http.requests" {
			t.Errorf("expected no http.requests records when map is empty/nil")
		}
	}
}

// TestSelfMetricsDeclareNoFalseRatios guards the naming rule 0.5.4 applied to
// the probes but missed on two of the agent's own metrics: a dimensionless unit
// of "1" on a gauge makes the OTel→Prometheus rule append _ratio, which is right
// for a fraction and wrong for anything else. An endpoint INDEX reached
// Prometheus as senhub_agent_otlp_active_endpoint_index_ratio, and a boolean as
// ..._license_invalid_ratio.
//
// A name ending in _ratio is exempt: it already says what it is.
func TestSelfMetricsDeclareNoFalseRatios(t *testing.T) {
	for _, r := range BuildAgentRecords(AgentMetricsSnapshot{}) {
		if r.Unit != "1" {
			continue
		}
		if strings.HasSuffix(r.Name, ".ratio") || strings.HasSuffix(r.Name, "_ratio") ||
			strings.Contains(r.Name, "utilization") {
			continue
		}
		t.Errorf("%s declares unit \"1\" and is not a ratio: Prometheus will name it %s_ratio. "+
			"Use an annotation unit such as {index}, {status} or {connection}",
			r.Name, strings.ReplaceAll(r.Name, ".", "_"))
	}
}

func TestBuildAgentRecords_ExportErrorsEmittedPerSignal(t *testing.T) {
	// One series per signal, present from start at 0 so a dashboard on a
	// healthy agent shows 0 rather than nothing (#972), and a failing
	// logs pipeline shows next to healthy metric pushes (#821).
	agentstate.ResetOTLPExportErrorsBySignalForTest()
	t.Cleanup(agentstate.ResetOTLPExportErrorsBySignalForTest)

	snap := AgentMetricsSnapshot{StartTime: time.Now()}
	bySignal := func() map[string]float64 {
		out := map[string]float64{}
		for _, r := range BuildAgentRecords(snap) {
			if r.Name == "senhub.agent.otlp.export.errors" {
				out[r.Attributes["signal"]] = r.Value
			}
		}
		return out
	}

	before := bySignal()
	for _, sig := range agentstate.OTLPSignals {
		if v, ok := before[sig]; !ok || v != 0 {
			t.Errorf("before any failure, signal %q = %v (present %v), want 0 and present", sig, v, ok)
		}
	}

	agentstate.IncrementOTLPExportErrors("logs")
	agentstate.IncrementOTLPExportErrors("logs")

	after := bySignal()
	if after["logs"] != 2 || after["metrics"] != 0 {
		t.Errorf("after two logs failures, got %v", after)
	}
}

func TestBuildAgentRecords_DropReasonsEmittedFromZero(t *testing.T) {
	seen := map[string]bool{}
	for _, r := range BuildAgentRecords(AgentMetricsSnapshot{StartTime: time.Now()}) {
		if r.Name == "senhub.agent.otlp.dropped" {
			seen[r.Attributes["reason"]] = true
		}
	}
	for _, reason := range agentstate.OTLPDropReasons {
		if !seen[reason] {
			t.Errorf("drop reason %q not emitted before any drop", reason)
		}
	}
}

// The receiver's coverage counters are the agent's own metrics. Carrying
// the sender as "service.name" overrode the resource's
// service.name=senhub-agent in the backend, and the counters read as the
// sending service's.
func TestOTLPReceiverCoverageDoesNotClaimTheSendersServiceName(t *testing.T) {
	agentstate.RecordOTLPReceiverCoverage("metrics", "remote", "recette-otlp-in", 3, false)
	var seen bool
	for _, r := range BuildAgentRecords(AgentMetricsSnapshot{}) {
		if !strings.HasPrefix(r.Name, "senhub.agent.otlp_receiver.received") {
			continue
		}
		seen = true
		if _, ok := r.Attributes["service.name"]; ok {
			t.Errorf("%s carries service.name, a resource key", r.Name)
		}
		if r.Attributes[attrSenderService] == "" {
			t.Errorf("%s lost the sending service", r.Name)
		}
	}
	if !seen {
		t.Fatal("no coverage counter built")
	}
}

// resetTouchedCountersForTest clears every emitted-when-touched counter
// so a test counting records does not depend on which tests ran first.
func resetTouchedCountersForTest(t *testing.T) {
	t.Helper()
	resets := []func(){
		agentstate.ResetCollectErrorsForTest,
		agentstate.ResetOTLPExportErrorsBySignalForTest,
		agentstate.ResetOTLPCountersForTest,
		agentstate.ResetExportSendFailedForTest,
		agentstate.ResetExportRejectedForTest,
		agentstate.ResetHTTPCacheDroppedForTest,
		agentstate.ResetLicenseInvalidForTest,
		agentstate.ResetPushBufferDroppedForTest,
		agentstate.ResetStrategyFailuresForTest,
		agentstate.ResetUpdateRejectedForTest,
		agentstate.ResetOTLPReceiverCountersForTest,
		agentstate.ResetOTLPReceiverCoverageForTest,
		agentstate.ResetCollectionScheduleForTest,
	}
	for _, reset := range resets {
		reset()
		t.Cleanup(reset)
	}
}

func TestBuildAgentRecords_LogsRedactedEmittedPerProbeAndRule(t *testing.T) {
	agentstate.ResetLogRedactionForTest()
	t.Cleanup(agentstate.ResetLogRedactionForTest)

	snap := AgentMetricsSnapshot{StartTime: time.Now()}
	for _, r := range BuildAgentRecords(snap) {
		if r.Name == "senhub.agent.logs.redacted" {
			t.Fatalf("logs.redacted should not be emitted before anything was masked")
		}
	}

	agentstate.PublishLog(agentstate.LogRecord{Body: "GET /x?passhash=1&token=2", ProducerProbeName: "web-a"})
	agentstate.PublishLog(agentstate.LogRecord{Body: "password: p", ProducerProbeName: "web-b"})

	seen := map[string]float64{}
	var unit, typ string
	for _, r := range BuildAgentRecords(snap) {
		if r.Name != "senhub.agent.logs.redacted" {
			continue
		}
		seen[r.Attributes["probe"]+"/"+r.Attributes["rule"]] = r.Value
		unit, typ = r.Unit, r.Type
	}
	if seen["web-a/credential_param"] != 2 || seen["web-b/credential_param"] != 1 || len(seen) != 2 {
		t.Errorf("series = %v, want web-a=2 and web-b=1 on credential_param", seen)
	}
	if unit != "{occurrence}" || typ != "counter" {
		t.Errorf("unit/type: got %q/%q, want {occurrence}/counter", unit, typ)
	}
}

func TestBuildAgentRecords_CollectSchedulingMetricsEmittedWhenTouched(t *testing.T) {
	resetTouchedCountersForTest(t)
	snap := AgentMetricsSnapshot{StartTime: time.Now()}

	for _, r := range BuildAgentRecords(snap) {
		switch r.Name {
		case "senhub.agent.collect.lag", "senhub.agent.collect.overruns", "senhub.agent.probe.first_collection.delay":
			t.Fatalf("%s should be absent before any probe scheduling data is recorded", r.Name)
		}
	}

	agentstate.RecordCollectLag(agentstate.ProbeKey{Name: "cpu", Type: "t"}, 1500*time.Millisecond)
	agentstate.RecordCollectLag(agentstate.ProbeKey{Name: "cpu", Type: "t"}, -time.Second)
	agentstate.RecordCollectLag(agentstate.ProbeKey{Name: "memory", Type: "t"}, 1000*time.Millisecond)
	agentstate.IncrementCollectOverruns(agentstate.ProbeKey{Name: "cpu", Type: "t"}, 3)
	agentstate.IncrementCollectOverruns(agentstate.ProbeKey{Name: "cpu", Type: "t"}, -2)
	agentstate.IncrementCollectOverruns(agentstate.ProbeKey{Name: "memory", Type: "t"}, 0)
	processStart := agentstate.ProcessStart()
	agentstate.RecordFirstCollectionEnd(agentstate.ProbeKey{Name: "cpu", Type: "t"}, processStart.Add(2*time.Second))
	agentstate.RecordFirstCollectionEnd(agentstate.ProbeKey{Name: "cpu2", Type: "t"}, processStart.Add(3*time.Second))
	agentstate.RecordFirstCollectionEnd(agentstate.ProbeKey{Name: "memory", Type: "t"}, processStart.Add(750*time.Millisecond))
	agentstate.CollectionStarted()
	agentstate.CollectionStarted()

	recs := BuildAgentRecords(snap)

	var inFlight *otelmapper.OtelRecord
	lags := map[string]float64{}
	overruns := map[string]float64{}
	delays := map[string]float64{}
	var lagUnit, lagType, overUnit, overType, delayUnit, delayType string

	for i := range recs {
		r := &recs[i]
		switch r.Name {
		case "senhub.agent.collect.in_flight":
			inFlight = r
		case "senhub.agent.collect.lag":
			lags[r.Attributes["probe_name"]] = r.Value
			lagUnit, lagType = r.Unit, r.Type
		case "senhub.agent.collect.overruns":
			overruns[r.Attributes["probe_name"]] = r.Value
			overUnit, overType = r.Unit, r.Type
		case "senhub.agent.probe.first_collection.delay":
			delays[r.Attributes["probe_name"]] = r.Value
			delayUnit, delayType = r.Unit, r.Type
		}
	}

	if inFlight == nil {
		t.Fatal("senhub.agent.collect.in_flight should always be emitted")
	}
	if inFlight.Unit != "{collection}" || inFlight.Type != "gauge" || len(inFlight.Attributes) != 0 {
		t.Errorf("in_flight unit/type/attributes = %q/%q/%v, want {collection}/gauge/empty", inFlight.Unit, inFlight.Type, inFlight.Attributes)
	}
	if inFlight.Value != 2 {
		t.Errorf("in_flight value = %v, want 2", inFlight.Value)
	}

	if lags["cpu"] != 1.5 || lags["memory"] != 1.0 || len(lags) != 2 {
		t.Errorf("lags = %v, want cpu=1.5 memory=1.0", lags)
	}
	if lagUnit != "s" || lagType != "gauge" {
		t.Errorf("lag unit/type = %q/%q, want s/gauge", lagUnit, lagType)
	}

	if overruns["cpu"] != 3 || len(overruns) != 1 {
		t.Errorf("overruns = %v, want cpu=3", overruns)
	}
	if overUnit != "{collection}" || overType != "counter" {
		t.Errorf("overruns unit/type = %q/%q, want {collection}/counter", overUnit, overType)
	}

	if delays["cpu"] != 2 || delays["cpu2"] != 3 || delays["memory"] != 0.75 || len(delays) != 3 {
		t.Errorf("delays = %v, want cpu=2 cpu2=3 memory=0.75", delays)
	}
	if delayUnit != "s" || delayType != "gauge" {
		t.Errorf("delay unit/type = %q/%q, want s/gauge", delayUnit, delayType)
	}

	// The lag window is consumed by the BuildAgentRecords call above; a
	// second build must still report every seen probe, but at 0.
	second := BuildAgentRecords(snap)
	lagsAfter := map[string]float64{}
	for i := range second {
		r := &second[i]
		if r.Name == "senhub.agent.collect.lag" {
			lagsAfter[r.Attributes["probe_name"]] = r.Value
		}
	}
	if lagsAfter["cpu"] != 0 || lagsAfter["memory"] != 0 || len(lagsAfter) != 2 {
		t.Errorf("second lag window = %v, want cpu=0 memory=0 with keys kept", lagsAfter)
	}
}

func collectLagByProbe(recs []otelmapper.OtelRecord) map[string]float64 {
	out := map[string]float64{}
	for _, r := range recs {
		if r.Name == "senhub.agent.collect.lag" {
			out[r.Attributes["probe_name"]] = r.Value
		}
	}
	return out
}

// Prometheus and OTLP both call the builder: a read by one must not reset
// the window the other is about to report.
func TestCollectLagWindowIsPerReader(t *testing.T) {
	resetTouchedCountersForTest(t)
	agentstate.ResetCollectionScheduleForTest()
	t.Cleanup(agentstate.ResetCollectionScheduleForTest)

	prom := AgentMetricsSnapshot{StartTime: time.Now(), Reader: "prometheus"}
	otlp := AgentMetricsSnapshot{StartTime: time.Now(), Reader: "otlp"}

	agentstate.RecordCollectLag(agentstate.ProbeKey{Name: "cpu", Type: "t"}, 4*time.Second)
	collectLagByProbe(BuildAgentRecords(prom))
	collectLagByProbe(BuildAgentRecords(otlp))

	agentstate.RecordCollectLag(agentstate.ProbeKey{Name: "cpu", Type: "t"}, 2*time.Second)
	if got := collectLagByProbe(BuildAgentRecords(prom))["cpu"]; got != 2 {
		t.Fatalf("prometheus window = %v, want 2", got)
	}
	agentstate.RecordCollectLag(agentstate.ProbeKey{Name: "cpu", Type: "t"}, time.Second)
	if got := collectLagByProbe(BuildAgentRecords(prom))["cpu"]; got != 1 {
		t.Fatalf("prometheus next window = %v, want 1", got)
	}
	if got := collectLagByProbe(BuildAgentRecords(otlp))["cpu"]; got != 2 {
		t.Fatalf("otlp window = %v, want 2 (the max since its own previous read)", got)
	}
}

// Two probes of one type with different names are two series of every
// per-probe scheduling metric, each carrying probe_name and probe_type.
func TestSchedulingMetricsAreOneSeriesPerProbeInstance(t *testing.T) {
	resetTouchedCountersForTest(t)
	agentstate.ResetCollectionScheduleForTest()
	t.Cleanup(agentstate.ResetCollectionScheduleForTest)

	a := agentstate.ProbeKey{Name: "web-a", Type: "http"}
	b := agentstate.ProbeKey{Name: "web-b", Type: "http"}
	agentstate.RecordCollectLag(a, time.Second)
	agentstate.RecordCollectLag(b, 3*time.Second)
	agentstate.IncrementCollectOverruns(a, 1)
	agentstate.IncrementCollectOverruns(b, 2)
	start := agentstate.ProcessStart()
	agentstate.RecordFirstCollectionEnd(a, start.Add(time.Second))
	agentstate.RecordFirstCollectionEnd(b, start.Add(4*time.Second))

	series := map[string]map[string]float64{}
	for _, r := range BuildAgentRecords(AgentMetricsSnapshot{StartTime: time.Now()}) {
		switch r.Name {
		case "senhub.agent.collect.lag", "senhub.agent.collect.overruns", "senhub.agent.probe.first_collection.delay":
			if _, old := r.Attributes["probe"]; old || r.Attributes["probe_type"] != "http" || len(r.Attributes) != 2 {
				t.Errorf("%s attributes = %v, want exactly probe_name and probe_type=http", r.Name, r.Attributes)
			}
			if series[r.Name] == nil {
				series[r.Name] = map[string]float64{}
			}
			series[r.Name][r.Attributes["probe_name"]] = r.Value
		}
	}
	want := map[string][2]float64{
		"senhub.agent.collect.lag":                  {1, 3},
		"senhub.agent.collect.overruns":             {1, 2},
		"senhub.agent.probe.first_collection.delay": {1, 4},
	}
	for name, v := range want {
		got := series[name]
		if len(got) != 2 || got["web-a"] != v[0] || got["web-b"] != v[1] {
			t.Errorf("%s = %v, want web-a=%v web-b=%v", name, got, v[0], v[1])
		}
	}
}

func TestBuildAgentRecords_UpdateAvailableReflectsLastCheck(t *testing.T) {
	agentstate.ResetUpdateAvailabilityForTest()
	t.Cleanup(agentstate.ResetUpdateAvailabilityForTest)

	find := func() (otelmapper.OtelRecord, bool) {
		for _, r := range BuildAgentRecords(AgentMetricsSnapshot{StartTime: time.Now()}) {
			if r.Name == "senhub.agent.update.available" {
				return r, true
			}
		}
		return otelmapper.OtelRecord{}, false
	}

	if r, ok := find(); ok {
		t.Fatalf("update.available emitted before any check: %+v", r)
	}

	agentstate.SetUpdateAvailability("1.1.0", true)
	r, ok := find()
	if !ok {
		t.Fatal("update.available absent after a check offering 1.1.0")
	}
	if r.Value != 1 || r.Attributes["version"] != "1.1.0" {
		t.Fatalf("update.available = %v{version=%s}, want 1{version=1.1.0}", r.Value, r.Attributes["version"])
	}

	agentstate.SetUpdateAvailability("1.1.0", false)
	r, ok = find()
	if !ok {
		t.Fatal("update.available absent after an up-to-date check")
	}
	if r.Value != 0 || r.Attributes["version"] != "1.1.0" {
		t.Fatalf("update.available = %v{version=%s}, want 0{version=1.1.0}", r.Value, r.Attributes["version"])
	}
}
