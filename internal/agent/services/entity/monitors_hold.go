package entity

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// monitorsHoldFileName is the persistence file for the monitors-edge hold.
const monitorsHoldFileName = "monitors-hold.json"

// holdRecord is one monitors edge the agent keeps listing while its target
// is silent. lastOK is the last time a source that answered ok=true listed
// the edge (fresh, not a lastGood replay); announced is the liveness
// interval announced for the target; restored marks a record loaded from
// disk and not yet seen again, so the hold applies to it before any silence
// has been observed this process.
type holdRecord struct {
	rel       Relation
	lastOK    time.Time
	announced time.Duration
	held      bool
	restored  bool
}

// monitorsHold re-lists a monitors edge whose target went silent until the
// consumer has expired the target anyway: without it, the edge's removal
// reads as the agent no longer monitoring something, when the truth is the
// opposite — the target stopped answering. An empty dir means stateless: the
// in-memory hold still works, only restart persistence is off.
type monitorsHold struct {
	dir     string
	records map[string]*holdRecord
	// dirty marks a structural change (add, drop, hold transition) since
	// the last file write; a cycle that only advances lastOK of live edges
	// writes nothing (agent footprint rule).
	dirty  bool
	writes int
	warn   func(error)
}

// edgeKey identifies a monitors edge by the identity keys of both endpoints.
func edgeKey(r Relation) string {
	return entityKey(r.FromType, r.FromID) + "\x1f" + entityKey(r.ToType, r.ToID)
}

// newMonitorsHold builds the hold and, when persistence is enabled, loads
// the records saved by the previous process. ts is the first cycle of this
// process; tick is the detector interval, needed to drop records whose
// deadline is already past at load.
func newMonitorsHold(ts time.Time, tick time.Duration, warn func(error)) *monitorsHold {
	h := &monitorsHold{dir: RekeyMarkerDir(), records: map[string]*holdRecord{}, warn: warn}
	h.load(ts, tick)
	return h
}

type holdFileEdge struct {
	FromType         string         `json:"from_type"`
	FromID           map[string]any `json:"from_id"`
	ToType           string         `json:"to_type"`
	ToID             map[string]any `json:"to_id"`
	LastOK           string         `json:"last_ok"`
	AnnouncedSeconds int64          `json:"announced_seconds"`
	Held             bool           `json:"held"`
}

type holdFile struct {
	Version int `json:"version"`
	// Clean is set by the shutdown save, the only write that carries the
	// current lastOK of live edges; a crash leaves the last structural write.
	Clean bool           `json:"clean,omitempty"`
	Edges []holdFileEdge `json:"edges"`
}

// load restores the hold across a restart. A record that was not held when
// saved was live then, but writes are not per cycle, so lastOK is bounded
// from the restart rather than trusted from a possibly stale save time; a
// held record keeps its saved clock (the silence predates the restart).
func (h *monitorsHold) load(ts time.Time, tick time.Duration) {
	if h.dir == "" {
		return
	}
	data, err := os.ReadFile(filepath.Join(h.dir, monitorsHoldFileName))
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	if err != nil {
		h.warnErr(err)
		return
	}
	var f holdFile
	// Numbers stay json.Number: a float64 would round a large numeric id and
	// the restored edge would no longer match the live one.
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if uerr := dec.Decode(&f); uerr != nil {
		h.warnErr(fmt.Errorf("monitors hold: invalid %s: %w", monitorsHoldFileName, uerr))
		return
	}
	if f.Version != 1 {
		h.warnErr(fmt.Errorf("monitors hold: %s has unsupported version %d", monitorsHoldFileName, f.Version))
		return
	}
	for _, e := range f.Edges {
		lastOK, perr := time.Parse(time.RFC3339Nano, e.LastOK)
		if perr != nil {
			continue
		}
		rec := &holdRecord{
			rel:       Relation{Type: RelMonitors, FromType: e.FromType, FromID: numericIDs(e.FromID), ToType: e.ToType, ToID: numericIDs(e.ToID)},
			announced: time.Duration(e.AnnouncedSeconds) * time.Second,
			held:      e.Held,
			restored:  true,
		}
		if !rec.held && !f.Clean && lastOK.Before(ts) {
			lastOK = ts
		}
		rec.lastOK = lastOK
		if !ts.Before(lastOK.Add(rec.announced + tick)) {
			continue
		}
		h.records[edgeKey(rec.rel)] = rec
	}
}

// numericIDs turns the json.Number values of a decoded identity back into
// the Go numbers the sources put there (int64 when integral), so the restored
// edge keys and encodes exactly like the live one.
func numericIDs(id map[string]any) map[string]any {
	for k, v := range id {
		n, ok := v.(json.Number)
		if !ok {
			continue
		}
		if i, err := n.Int64(); err == nil {
			id[k] = i
		} else if f, err := n.Float64(); err == nil {
			id[k] = f
		}
	}
	return id
}

// apply folds the hold into this cycle's snapshot. fresh holds the monitors
// edges sources asserted with ok=true THIS cycle; unreg the ones whose
// source was unregistered this cycle; reasons the detector's departure
// reasons; tick is the detector interval.
func (h *monitorsHold) apply(obs Observation, fresh, unreg map[string]bool, reasons map[string]string, ts time.Time, tick time.Duration) Observation {
	defaultAnnounced := tick * livenessSlackFactor
	targets := make(map[string]Entity, len(obs.Entities))
	for _, e := range obs.Entities {
		targets[entityKey(e.Type, e.ID)] = e
	}

	seen := make(map[string]bool, len(obs.Relations))
	for _, rel := range obs.Relations {
		if rel.Type != RelMonitors {
			continue
		}
		k := edgeKey(rel)
		seen[k] = true
		rec, ok := h.records[k]
		if !ok {
			rec = &holdRecord{}
			h.records[k] = rec
			h.dirty = true
		}
		rec.rel = Relation{Type: rel.Type, FromType: rel.FromType, FromID: rel.FromID, ToType: rel.ToType, ToID: rel.ToID}
		if fresh[k] {
			rec.lastOK = ts
		}
		if tgt, ok := targets[entityKey(rel.ToType, rel.ToID)]; ok {
			rec.announced = announcedFor(tgt, defaultAnnounced)
		} else if rec.announced == 0 {
			rec.announced = defaultAnnounced
		}
		if rec.held || rec.restored {
			h.dirty = true
		}
		rec.held = false
		rec.restored = false
	}

	drop := func(k string) {
		delete(h.records, k)
		h.dirty = true
	}
	for k, rec := range h.records {
		if seen[k] {
			continue
		}
		targetKey := entityKey(rec.rel.ToType, rec.rel.ToID)
		_, inObs := targets[targetKey]
		switch {
		case unreg[k]:
			// The source itself was unregistered: the target retires as
			// unmonitored, an immediate edge removal is the right signal.
			drop(k)
		case reasons[targetKey] != "" && reasons[targetKey] != reasonForget:
			drop(k)
		case rec.held, reasons[targetKey] == reasonForget, rec.restored:
			if ts.Before(rec.lastOK.Add(rec.announced + tick)) {
				obs.Relations = append(obs.Relations, rec.rel)
				if !rec.held {
					rec.held = true
					h.dirty = true
				}
			} else {
				drop(k)
			}
		case inObs:
			// The target is still listed but no longer with the edge: the
			// agent really stopped monitoring it. Checked after the silence
			// cases, since another source may keep listing a target whose
			// own source went silent.
			drop(k)
		default:
			drop(k)
		}
	}
	h.maybeSave()
	return obs
}

// announcedFor is the liveness interval announced for the target entity —
// the same maximum stateEvents carries on its events.
func announcedFor(e Entity, window time.Duration) time.Duration {
	if e.Cadence > window {
		return e.Cadence
	}
	return window
}

func (h *monitorsHold) maybeSave() {
	if h.dirty {
		h.saveNow()
	}
}

// saveNow writes the current records; called on structural changes and at
// shutdown, where lastOK of live edges has advanced since the last write.
func (h *monitorsHold) saveNow() {
	h.save(false)
}

// saveClean is the shutdown save: the lastOK values it writes are current.
func (h *monitorsHold) saveClean() {
	h.save(true)
}

func (h *monitorsHold) save(clean bool) {
	if h.dir == "" || (!h.dirty && len(h.records) == 0) {
		return
	}
	f := holdFile{Version: 1, Clean: clean}
	for _, rec := range h.records {
		f.Edges = append(f.Edges, holdFileEdge{
			FromType:         rec.rel.FromType,
			FromID:           rec.rel.FromID,
			ToType:           rec.rel.ToType,
			ToID:             rec.rel.ToID,
			LastOK:           rec.lastOK.Format(time.RFC3339Nano),
			AnnouncedSeconds: int64(rec.announced / time.Second),
			Held:             rec.held,
		})
	}
	data, err := json.Marshal(f)
	if err != nil {
		h.warnErr(err)
		return
	}
	if err := os.MkdirAll(h.dir, 0o750); err != nil {
		h.warnErr(err)
		return
	}
	// os.CreateTemp creates the file 0600 and it keeps that mode: only the
	// agent's user and root read it.
	tmp, err := os.CreateTemp(h.dir, monitorsHoldFileName+".*")
	if err != nil {
		h.warnErr(err)
		return
	}
	name := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		h.discard(tmp, name, err)
		return
	}
	if err := tmp.Close(); err != nil {
		h.discard(nil, name, err)
		return
	}
	if err := os.Rename(name, filepath.Join(h.dir, monitorsHoldFileName)); err != nil {
		h.discard(nil, name, err)
		return
	}
	h.dirty = false
	h.writes++
}

// discard cleans up a failed save: it closes f when present, removes name,
// and reports err joined with every cleanup failure.
func (h *monitorsHold) discard(f *os.File, name string, err error) {
	var failures []error
	if f != nil {
		if cerr := f.Close(); cerr != nil {
			failures = append(failures, fmt.Errorf("monitors hold: closing %s: %w", name, cerr))
		}
	}
	if rerr := os.Remove(name); rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
		failures = append(failures, fmt.Errorf("monitors hold: removing %s: %w", name, rerr))
	}
	h.warnErr(errors.Join(append([]error{err}, failures...)...))
}

func (h *monitorsHold) warnErr(err error) {
	if err != nil && h.warn != nil {
		h.warn(err)
	}
}

// OnMonitorsHoldError registers a hook receiving the first monitors-hold
// persistence failure (load or save); later ones are swallowed, the hold
// itself keeps working in memory. Nil-safe.
func (d *Detector) OnMonitorsHoldError(fn func(error)) {
	d.onHoldError = fn
}

func (d *Detector) warnHold(err error) {
	if err == nil || d.onHoldError == nil {
		return
	}
	d.holdWarnOnce.Do(func() { d.onHoldError(err) })
}

// saveMonitorsHold persists the hold records with the current lastOK values.
// Run calls it at shutdown so a restart bounds the hold from the last write
// rather than from a cycle the file never saw.
func (d *Detector) saveMonitorsHold() {
	if d.hold != nil {
		d.hold.saveClean()
	}
}
