package datasample

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"senhub-agent.go/internal/agent/tags"
	"senhub-agent.go/internal/agent/types/datapoint"
)

var (
	testDPBaseTime = time.Date(2024, time.January, 2, 3, 4, 5, 0, time.UTC)
	testDPSequence int
	testDPMu       sync.Mutex
)

func dp(probe, typ, metric string, v float64, extra ...tags.Tag) datapoint.DataPoint {
	testDPMu.Lock()
	testDPSequence++
	sequence := testDPSequence
	testDPMu.Unlock()

	pointTags := []tags.Tag{
		{Key: "probe_name", Value: probe},
		{Key: "probe_type", Value: typ},
	}
	pointTags = append(pointTags, extra...)

	return datapoint.DataPoint{
		Name:      metric,
		Timestamp: testDPBaseTime.Add(time.Duration(sequence) * time.Millisecond),
		Value:     v,
		Tags:      pointTags,
	}
}

func mustSingleProbePoints(t *testing.T, b *Buffer, probe string, points int) []Point {
	t.Helper()
	probes := b.Snapshot(probe, points)
	if len(probes) != 1 {
		t.Fatalf("Snapshot(%q, %d) returned %d probes, want 1", probe, points, len(probes))
	}
	return probes[0].Points
}

func TestRecord_KeepsLastFiftyPerProbe(t *testing.T) {
	b := New()
	points := make([]datapoint.DataPoint, 0, 120)
	for i := 0; i < 120; i++ {
		points = append(points, dp("cpu", "linux", fmt.Sprintf("metric.%03d", i), float64(i)))
	}
	b.Record(points, nil)

	got := mustSingleProbePoints(t, b, "cpu", PointsPerProbe)
	if len(got) != PointsPerProbe {
		t.Fatalf("got %d points, want %d", len(got), PointsPerProbe)
	}
	for i, point := range got {
		wantIndex := 120 - PointsPerProbe + i
		wantMetric := fmt.Sprintf("metric.%03d", wantIndex)
		if point.Metric != wantMetric || point.Value != float64(wantIndex) {
			t.Errorf("point %d = (%q, %v), want (%q, %v)", i, point.Metric, point.Value, wantMetric, float64(wantIndex))
		}
	}
}

func TestRecord_KeepsTenPerMetric(t *testing.T) {
	b := New()
	batch := make([]datapoint.DataPoint, 0, 201)
	batch = append(batch, dp("cpu", "linux", "load", -1))
	for i := 0; i < 200; i++ {
		batch = append(batch, dp("cpu", "linux", "core.usage", float64(i)))
	}
	b.Record(batch, nil)

	got := mustSingleProbePoints(t, b, "cpu", PointsPerProbe)
	if len(got) != PointsPerMetric+1 {
		t.Fatalf("got %d points, want %d core.usage points plus load", len(got), PointsPerMetric)
	}

	loadFound := false
	coreValues := make([]float64, 0, PointsPerMetric)
	for _, point := range got {
		switch point.Metric {
		case "load":
			loadFound = true
			if point.Value != -1 {
				t.Errorf("load value = %v, want -1", point.Value)
			}
		case "core.usage":
			coreValues = append(coreValues, point.Value)
		default:
			t.Errorf("unexpected metric %q", point.Metric)
		}
	}
	if !loadFound {
		t.Error("load point at the start of the batch was not kept")
	}
	if len(coreValues) != PointsPerMetric {
		t.Fatalf("got %d core.usage points, want %d", len(coreValues), PointsPerMetric)
	}
	for i, value := range coreValues {
		want := float64(200 - PointsPerMetric + i)
		if value != want {
			t.Errorf("core.usage point %d has value %v, want %v", i, value, want)
		}
	}
}

func TestRecord_MetricCapAcrossBatches(t *testing.T) {
	b := New()
	for batch := 0; batch < 3; batch++ {
		points := make([]datapoint.DataPoint, 0, 6)
		for i := 0; i < 6; i++ {
			value := batch*6 + i
			points = append(points, dp("cpu", "linux", "m", float64(value)))
		}
		b.Record(points, nil)
	}

	got := mustSingleProbePoints(t, b, "cpu", PointsPerProbe)
	if len(got) != PointsPerMetric {
		t.Fatalf("got %d points, want %d", len(got), PointsPerMetric)
	}
	for i, point := range got {
		want := float64(18 - PointsPerMetric + i)
		if point.Value != want {
			t.Errorf("point %d has value %v, want %v", i, point.Value, want)
		}
	}
}

func TestSnapshot_PointsBounds(t *testing.T) {
	b := New()
	points := make([]datapoint.DataPoint, 0, 60)
	for i := 0; i < 60; i++ {
		points = append(points, dp("cpu", "linux", fmt.Sprintf("metric.%02d", i), float64(i)))
	}
	b.Record(points, nil)

	tests := []struct {
		name   string
		points int
		want   int
	}{
		{name: "zero uses default", points: 0, want: DefaultPoints},
		{name: "negative uses default", points: -3, want: DefaultPoints},
		{name: "above maximum is capped", points: 500, want: PointsPerProbe},
		{name: "explicit count", points: 7, want: 7},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := mustSingleProbePoints(t, b, "cpu", tt.points)
			if len(got) != tt.want {
				t.Fatalf("Snapshot with points=%d returned %d points, want %d", tt.points, len(got), tt.want)
			}
		})
	}
}

func TestSnapshot_FilterByProbe(t *testing.T) {
	b := New()
	b.Record([]datapoint.DataPoint{
		dp("b", "linux", "metric", 2),
		dp("a", "linux", "metric", 1),
	}, nil)

	onlyB := b.Snapshot("b", DefaultPoints)
	if len(onlyB) != 1 || onlyB[0].Name != "b" {
		t.Fatalf("Snapshot(\"b\") = %#v, want only probe b", onlyB)
	}

	missing := b.Snapshot("missing", DefaultPoints)
	if missing == nil {
		t.Fatal("Snapshot(\"missing\") returned nil, want an empty non-nil slice")
	}
	if len(missing) != 0 {
		t.Fatalf("Snapshot(\"missing\") returned %d probes, want 0", len(missing))
	}

	all := b.Snapshot("", DefaultPoints)
	if len(all) != 2 {
		t.Fatalf("Snapshot(\"\") returned %d probes, want 2", len(all))
	}
	if all[0].Name != "a" || all[1].Name != "b" {
		t.Fatalf("probe order = %q, %q; want a, b", all[0].Name, all[1].Name)
	}
}

func TestRecord_MasksSecrets(t *testing.T) {
	b := New()
	b.Record([]datapoint.DataPoint{dp("db", "sql", "query", 1,
		tags.Tag{Key: "password", Value: "hunter2-SECRET"},
		tags.Tag{Key: "api_token", Value: "tok-SECRET"},
		tags.Tag{Key: "endpoint", Value: "https://user:pw-SECRET@example.invalid/x?access_token=q-SECRET"}, // #nosec G101 -- masking fixture, not a credential
		tags.Tag{Key: "message", Value: "login failed password=msg-SECRET"},
		tags.Tag{Key: "host", Value: "db1"},
	)}, nil)

	points := mustSingleProbePoints(t, b, "db", DefaultPoints)
	if len(points) != 1 {
		t.Fatalf("got %d points, want 1", len(points))
	}
	attributes := points[0].Attributes
	if attributes["password"] != "***" {
		t.Errorf("password attribute = %q, want ***", attributes["password"])
	}
	if attributes["api_token"] != "***" {
		t.Errorf("api_token attribute = %q, want ***", attributes["api_token"])
	}
	if attributes["host"] != "db1" {
		t.Errorf("host attribute = %q, want db1", attributes["host"])
	}

	encoded, err := json.Marshal(b.Snapshot("db", DefaultPoints))
	if err != nil {
		t.Fatalf("json.Marshal(snapshot): %v", err)
	}
	if strings.Contains(string(encoded), "SECRET") {
		t.Fatalf("marshaled snapshot contains an unmasked secret: %s", encoded)
	}
}

func TestRecord_DropsPrivateAndBookkeepingTags(t *testing.T) {
	b := New()
	b.Record([]datapoint.DataPoint{dp("cpu", "linux", "usage", 1,
		tags.Tag{Key: "creds", Value: "x-SECRET", Private: true},
		tags.Tag{Key: "unit", Value: "%"},
	)}, nil)

	points := mustSingleProbePoints(t, b, "cpu", DefaultPoints)
	if len(points) != 1 {
		t.Fatalf("got %d points, want 1", len(points))
	}
	for _, key := range []string{"creds", "unit", "probe_name", "probe_type"} {
		if value, ok := points[0].Attributes[key]; ok {
			t.Errorf("attribute %q was retained with value %q", key, value)
		}
	}
	if points[0].Unit != "%" {
		t.Errorf("Unit = %q, want %%", points[0].Unit)
	}
}

func TestRecord_CapsLongValues(t *testing.T) {
	t.Run("long attribute value", func(t *testing.T) {
		b := New()
		b.Record([]datapoint.DataPoint{dp("cpu", "linux", "usage", 1,
			tags.Tag{Key: "long", Value: strings.Repeat("é", 5000)},
		)}, nil)

		points := mustSingleProbePoints(t, b, "cpu", DefaultPoints)
		value := points[0].Attributes["long"]
		if len(value) > maxValueBytes+len("…") {
			t.Errorf("stored value has %d bytes, want at most %d", len(value), maxValueBytes+len("…"))
		}
		if !utf8.ValidString(value) {
			t.Error("stored value is not valid UTF-8")
		}
		if !strings.HasSuffix(value, "…") {
			t.Error("truncated value does not end with an ellipsis")
		}
	})

	t.Run("attribute count", func(t *testing.T) {
		b := New()
		extra := make([]tags.Tag, 0, 100)
		for i := 0; i < 100; i++ {
			extra = append(extra, tags.Tag{Key: fmt.Sprintf("key.%03d", i), Value: "value"})
		}
		b.Record([]datapoint.DataPoint{dp("cpu", "linux", "usage", 1, extra...)}, nil)

		points := mustSingleProbePoints(t, b, "cpu", DefaultPoints)
		if len(points[0].Attributes) > maxAttributes {
			t.Errorf("got %d attributes, want at most %d", len(points[0].Attributes), maxAttributes)
		}
	})
}

func TestRecord_SkipsNaNAndInf(t *testing.T) {
	b := New()
	b.Record([]datapoint.DataPoint{
		dp("cpu", "linux", "nan", math.NaN()),
		dp("cpu", "linux", "positive_inf", math.Inf(1)),
		dp("cpu", "linux", "negative_inf", math.Inf(-1)),
		dp("cpu", "linux", "valid", 1.5),
	}, nil)

	points := mustSingleProbePoints(t, b, "cpu", DefaultPoints)
	if len(points) != 1 {
		t.Fatalf("got %d points, want 1", len(points))
	}
	if points[0].Metric != "valid" || points[0].Value != 1.5 {
		t.Errorf("kept point = (%q, %v), want (valid, 1.5)", points[0].Metric, points[0].Value)
	}
	if _, err := json.Marshal(b.Snapshot("cpu", DefaultPoints)); err != nil {
		t.Fatalf("json.Marshal(snapshot): %v", err)
	}
}

func TestSnapshot_OtelName(t *testing.T) {
	b := New()
	b.SetOtelNamer(func(probeType, metric string) string {
		if probeType == "cpu" && metric == "cpu.usage" {
			return "system.cpu.utilization"
		}
		return ""
	})
	b.Record([]datapoint.DataPoint{
		dp("cpu", "cpu", "cpu.usage", 1),
		dp("cpu", "cpu", "x.y", 2, tags.Tag{Key: "otel_type", Value: "gauge"}),
		dp("cpu", "cpu", "z.y", 3, tags.Tag{Key: "metric_type", Value: "otlp_ingest"}),
		dp("cpu", "cpu", "unknown", 4),
	}, nil)

	points := mustSingleProbePoints(t, b, "cpu", DefaultPoints)
	want := map[string]string{
		"cpu.usage": "system.cpu.utilization",
		"x.y":       "x.y",
		"z.y":       "z.y",
		"unknown":   "",
	}
	if len(points) != len(want) {
		t.Fatalf("got %d points, want %d", len(points), len(want))
	}
	got := make(map[string]string, len(points))
	for _, point := range points {
		got[point.Metric] = point.OtelName
	}
	for metric, wantName := range want {
		gotName, ok := got[metric]
		if !ok {
			t.Errorf("metric %q is missing", metric)
			continue
		}
		if gotName != wantName {
			t.Errorf("OtelName for %q = %q, want %q", metric, gotName, wantName)
		}
	}
}

func TestSnapshot_ReturnsCopies(t *testing.T) {
	b := New()
	b.Record([]datapoint.DataPoint{dp("cpu", "linux", "usage", 1,
		tags.Tag{Key: "host", Value: "db1"},
	)}, []string{"b", "a"})

	first := mustSingleProbePoints(t, b, "cpu", DefaultPoints)
	first[0].Attributes["host"] = "mutated"
	first[0].Outputs[0] = "mutated"

	second := mustSingleProbePoints(t, b, "cpu", DefaultPoints)
	if second[0].Attributes["host"] != "db1" {
		t.Errorf("host after mutating prior snapshot = %q, want db1", second[0].Attributes["host"])
	}
	if len(second[0].Outputs) != 2 || second[0].Outputs[0] != "a" || second[0].Outputs[1] != "b" {
		t.Errorf("Outputs after mutating prior snapshot = %v, want [a b]", second[0].Outputs)
	}
}

func TestRecord_OutputsSortedCopy(t *testing.T) {
	b := New()
	outputs := []string{"prtg", "otlp"}
	b.Record([]datapoint.DataPoint{dp("cpu", "linux", "usage", 1)}, outputs)
	outputs[0] = "caller-mutation"
	outputs[1] = "caller-mutation"

	points := mustSingleProbePoints(t, b, "cpu", DefaultPoints)
	got := points[0].Outputs
	if len(got) != 2 || got[0] != "otlp" || got[1] != "prtg" {
		t.Errorf("Outputs = %v, want [otlp prtg]", got)
	}
}

func TestForget_CaseInsensitive(t *testing.T) {
	b := New()
	b.Record([]datapoint.DataPoint{dp("MyProbe", "linux", "usage", 1)}, nil)
	b.Forget([]string{"myprobe"})

	got := b.Snapshot("", DefaultPoints)
	if len(got) != 0 {
		t.Fatalf("Snapshot after Forget returned %d probes, want 0", len(got))
	}
}

func TestRecord_IgnoresPointsWithoutProbeName(t *testing.T) {
	b := New()
	b.Record([]datapoint.DataPoint{{
		Name:      "orphan",
		Timestamp: testDPBaseTime,
		Value:     1,
		Tags:      []tags.Tag{{Key: "probe_type", Value: "linux"}},
	}}, nil)

	got := b.Snapshot("", DefaultPoints)
	if got == nil {
		t.Fatal("Snapshot returned nil, want an empty non-nil slice")
	}
	if len(got) != 0 {
		t.Fatalf("Snapshot returned %d probes, want 0", len(got))
	}
}

func TestBuffer_ConcurrentRecordAndSnapshot(t *testing.T) {
	b := New()
	const (
		writers    = 8
		readers    = 4
		iterations = 200
	)

	records := make([][]datapoint.DataPoint, writers)
	for writer := 0; writer < writers; writer++ {
		records[writer] = []datapoint.DataPoint{
			dp(fmt.Sprintf("probe-%d", writer), "linux", fmt.Sprintf("metric-%d", writer), float64(writer)),
		}
	}

	start := make(chan struct{})
	var wg sync.WaitGroup
	for writer := 0; writer < writers; writer++ {
		wg.Add(1)
		go func(writer int) {
			defer wg.Done()
			<-start
			for i := 0; i < iterations; i++ {
				b.Record(records[writer], []string{"prtg", "otlp"})
			}
		}(writer)
	}
	for reader := 0; reader < readers; reader++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for i := 0; i < iterations; i++ {
				_ = b.Snapshot("", PointsPerProbe)
			}
		}()
	}

	close(start)
	wg.Wait()

	if got := b.Snapshot("", PointsPerProbe); len(got) != writers {
		t.Fatalf("Snapshot after concurrent recording returned %d probes, want %d", len(got), writers)
	}
}

func TestRecord_TimestampUTC(t *testing.T) {
	b := New()
	point := dp("cpu", "linux", "usage", 1)
	zone := time.FixedZone("UTC+02:00", 2*60*60)
	point.Timestamp = time.Date(2024, time.March, 4, 5, 6, 7, 0, zone)
	b.Record([]datapoint.DataPoint{point}, nil)

	points := mustSingleProbePoints(t, b, "cpu", DefaultPoints)
	if points[0].TS.Location() != time.UTC {
		t.Errorf("timestamp location = %v, want time.UTC", points[0].TS.Location())
	}
	if !points[0].TS.Equal(point.Timestamp) {
		t.Errorf("timestamp instant = %v, want %v", points[0].TS, point.Timestamp)
	}
}
