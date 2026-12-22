// Package datasample keeps, in memory only, the last points each probe handed to the outputs, at most 50 per probe and 10 per metric, with attributes masked.
package datasample

import (
	"math"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"senhub-agent.go/internal/agent/services/logredact"
	"senhub-agent.go/internal/agent/types/datapoint"
)

const (
	// PointsPerProbe is the maximum number of points retained per probe.
	PointsPerProbe = 50
	// PointsPerMetric is the maximum number of points retained per metric within a probe.
	PointsPerMetric = 10
	// DefaultPoints is the default number of points returned by Snapshot.
	DefaultPoints = 20

	maxAttributes = 64 // attributes kept per point, by sorted key order
	// maxProbes bounds rings: a buffer that outlives configuration reloads must
	// not grow with every probe name it ever saw.
	maxProbes     = 1024
	maxValueBytes = 1024 // attribute value cap, in bytes, after masking
)

// Point is a diagnostic sample of one datapoint.
type Point struct {
	Metric     string            `json:"metric"`
	OtelName   string            `json:"otel_name,omitempty"`
	Attributes map[string]string `json:"attributes"`
	Value      float64           `json:"value"`
	Unit       string            `json:"unit,omitempty"`
	TS         time.Time         `json:"ts"`
	Outputs    []string          `json:"outputs"`
}

// Probe contains the retained points for one probe.
type Probe struct {
	Name   string  `json:"name"`
	Type   string  `json:"type"`
	Points []Point `json:"points"`
}

// OtelNamer returns the OpenTelemetry name of a metric of a probe type, "" when it has none.
type OtelNamer func(probeType, metric string) string

// Buffer is an in-memory, bounded collection of probe datapoint samples.
type Buffer struct {
	mu     sync.Mutex
	probes map[string]*ring
	namer  OtelNamer
}

type entry struct {
	p           Point
	passthrough bool
}

type ring struct {
	name    string
	typ     string
	entries []entry
}

var defaultBuffer = New()

// New creates an empty Buffer.
func New() *Buffer {
	return &Buffer{probes: make(map[string]*ring)}
}

// Default returns the process-wide Buffer.
func Default() *Buffer {
	return defaultBuffer
}

// SetOtelNamer sets the function used to resolve OpenTelemetry metric names.
func (b *Buffer) SetOtelNamer(n OtelNamer) {
	b.mu.Lock()
	b.namer = n
	b.mu.Unlock()
}

// Record adds a bounded sample of points to their probe rings.
func (b *Buffer) Record(points []datapoint.DataPoint, outputs []string) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.probes == nil {
		b.probes = make(map[string]*ring)
	}

	sortedOutputs := cloneStrings(outputs)
	sort.Strings(sortedOutputs)

	type probeBatch struct {
		typ      string
		metrics  map[string]int
		selected []datapoint.DataPoint
		done     bool
	}

	batches := make(map[string]*probeBatch)

	// Walking backwards selects the newest eligible points without converting
	// or retaining the rest of the batch.
	for i := len(points) - 1; i >= 0; i-- {
		point := &points[i]
		name, ok := tagValue(point, "probe_name")
		if !ok || !validValue(point.Value) {
			continue
		}

		batch := batches[name]
		if batch == nil {
			typ := name
			if probeType, exists := tagValue(point, "probe_type"); exists && probeType != "" {
				typ = probeType
			}
			batch = &probeBatch{
				typ:      typ,
				metrics:  make(map[string]int),
				selected: make([]datapoint.DataPoint, 0, PointsPerProbe),
			}
			batches[name] = batch
		}

		if batch.done {
			continue
		}
		if batch.metrics[point.Name] >= PointsPerMetric {
			continue
		}

		batch.metrics[point.Name]++
		batch.selected = append(batch.selected, *point)
		if len(batch.selected) == PointsPerProbe {
			batch.done = true
		}
	}

	for name, batch := range batches {
		for left, right := 0, len(batch.selected)-1; left < right; left, right = left+1, right-1 {
			batch.selected[left], batch.selected[right] = batch.selected[right], batch.selected[left]
		}

		r := b.probes[name]
		if r == nil {
			if len(b.probes) >= maxProbes {
				continue
			}
			r = &ring{name: name}
			b.probes[name] = r
		}
		r.typ = batch.typ

		for i := range batch.selected {
			r.add(makeEntry(&batch.selected[i], sortedOutputs))
		}
	}
}

// Forget removes rings whose names match any supplied name case-insensitively.
func (b *Buffer) Forget(probeNames []string) {
	b.mu.Lock()
	defer b.mu.Unlock()

	for name := range b.probes {
		for _, forgotten := range probeNames {
			if strings.EqualFold(name, forgotten) {
				delete(b.probes, name)
				break
			}
		}
	}
}

// Snapshot returns deep copies of the newest retained points.
func (b *Buffer) Snapshot(probe string, points int) []Probe {
	if points < 1 {
		points = DefaultPoints
	} else if points > PointsPerProbe {
		points = PointsPerProbe
	}

	type ringCopy struct {
		name    string
		typ     string
		entries []entry
	}

	b.mu.Lock()
	namer := b.namer

	capacity := 1
	if probe == "" {
		capacity = len(b.probes)
	}
	copied := make([]ringCopy, 0, capacity)

	copyRing := func(r *ring) {
		start := len(r.entries) - points
		if start < 0 {
			start = 0
		}
		entries := make([]entry, len(r.entries)-start)
		copy(entries, r.entries[start:])
		copied = append(copied, ringCopy{
			name:    r.name,
			typ:     r.typ,
			entries: entries,
		})
	}

	if probe == "" {
		for _, r := range b.probes {
			copyRing(r)
		}
	} else if r, ok := b.probes[probe]; ok {
		copyRing(r)
	}
	b.mu.Unlock()

	result := make([]Probe, 0, len(copied))
	for _, r := range copied {
		snapshot := Probe{
			Name:   r.name,
			Type:   r.typ,
			Points: make([]Point, 0, len(r.entries)),
		}

		for _, e := range r.entries {
			p := e.p
			p.Attributes = cloneAttributes(p.Attributes)
			p.Outputs = cloneStrings(p.Outputs)
			p.OtelName = ""

			if e.passthrough {
				p.OtelName = p.Metric
			} else if namer != nil {
				p.OtelName = namer(r.typ, p.Metric)
			}
			snapshot.Points = append(snapshot.Points, p)
		}
		result = append(result, snapshot)
	}

	sort.Slice(result, func(i, j int) bool {
		return result[i].Name < result[j].Name
	})
	return result
}

// Reset removes all retained rings.
func (b *Buffer) Reset() {
	b.mu.Lock()
	b.probes = make(map[string]*ring)
	b.mu.Unlock()
}

func (r *ring) add(e entry) {
	metricPoints := 0
	oldestMetric := -1
	for i := range r.entries {
		if r.entries[i].p.Metric == e.p.Metric {
			if oldestMetric == -1 {
				oldestMetric = i
			}
			metricPoints++
		}
	}

	if metricPoints >= PointsPerMetric {
		r.entries = removeEntry(r.entries, oldestMetric)
	} else if len(r.entries) >= PointsPerProbe {
		r.entries = removeEntry(r.entries, 0)
	}
	r.entries = append(r.entries, e)
}

func removeEntry(entries []entry, index int) []entry {
	copy(entries[index:], entries[index+1:])
	entries[len(entries)-1] = entry{}
	return entries[:len(entries)-1]
}

func makeEntry(point *datapoint.DataPoint, outputs []string) entry {
	attributes := make(map[string]string)
	for i := range point.Tags {
		tag := &point.Tags[i]
		if tag.Private || tag.Key == "probe_name" || tag.Key == "probe_type" || tag.Key == "unit" {
			continue
		}
		attributes[tag.Key] = maskAttribute(tag.Key, tag.Value)
	}

	if len(attributes) > maxAttributes {
		keys := make([]string, 0, len(attributes))
		for key := range attributes {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys[maxAttributes:] {
			delete(attributes, key)
		}
	}

	unit, _ := tagValue(point, "unit")
	otelType, _ := tagValue(point, "otel_type")
	metricType, _ := tagValue(point, "metric_type")

	return entry{
		p: Point{
			Metric:     point.Name,
			Attributes: attributes,
			Value:      point.Value,
			Unit:       unit,
			TS:         point.Timestamp.UTC(),
			Outputs:    cloneStrings(outputs),
		},
		passthrough: otelType != "" || metricType == "otlp_ingest",
	}
}

func tagValue(point *datapoint.DataPoint, key string) (string, bool) {
	for i := range point.Tags {
		if point.Tags[i].Key == key {
			return point.Tags[i].Value, true
		}
	}
	return "", false
}

func validValue(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

func maskAttribute(key, value string) string {
	if logredact.IsSecretKey(key) {
		return "***"
	}

	masked := logredact.String(value)
	if len(masked) <= maxValueBytes {
		return masked
	}

	cut := maxValueBytes
	for cut > 0 && !utf8.RuneStart(masked[cut]) {
		cut--
	}
	return masked[:cut] + "…"
}

func cloneStrings(values []string) []string {
	cloned := make([]string, len(values))
	copy(cloned, values)
	return cloned
}

func cloneAttributes(attributes map[string]string) map[string]string {
	cloned := make(map[string]string, len(attributes))
	for key, value := range attributes {
		cloned[key] = value
	}
	return cloned
}
