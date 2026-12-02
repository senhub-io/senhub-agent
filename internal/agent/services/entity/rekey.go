package entity

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
)

// Announcing an identity change so it does not read as an outage.
//
// When a producer corrects an identity, the consumer does not see a corrected
// value: it sees the old node stop being fed and a new one appear, with nothing
// linking them. Left alone the old one dies of liveness expiry, which their
// change feed reports as "the producer went quiet" — so a fleet-wide re-key
// produces the exact signature of a mass outage, on the feed people use to
// triage incidents.
//
// Agreed with the topology consumer (2026-08-13): the producer says it
// explicitly instead. Two announcements, both unconditional:
//
//   - an entity.delete on the OLD identity, so the retirement carries
//     delete_source=producer — someone decided, rather than someone stopped
//     answering;
//   - a same_as edge from the new identity to the old one, so both timelines
//     stay joinable forever without anything being rewritten.
//
// The alias must leave one cycle BEFORE the delete: the consumer never
// resolves a same_as whose target identity is already retired, so a delete
// first would leave the histories unjoined forever.
//
// Unconditional includes a fresh install where the old entity never existed:
// their engine resolves the identity first and returns without doing anything
// when nothing matches, and an orphan alias parks in their reconciliation
// buffer then drops with one log line. They preferred absorbing that to having
// a producer persist state that would need maintaining, migrating and
// re-justifying every six months.
type RekeyAnnouncer struct {
	legacyType string
	legacyID   map[string]any
	newType    string
	newID      map[string]any
	// live marks a migration that was OBSERVED — the identity changed between
	// two reads of the same object — rather than merely declared. An observed
	// change proves the old key really was emitted, so it is exempt from the
	// fresh-install decision; a declared spelling on a fresh install never
	// existed and must stay silent.
	live bool
	// announced counts cycles. The delete starts at cycle 2 so the alias leaves
	// one cycle ahead of it, then repeats because PublishEvent is best-effort
	// and a single shot can vanish in silence; the consumer's delete is
	// idempotent by contract.
	announced atomic.Int32
	// checked records that the marker of an earlier start was looked for; it
	// only latches once a marker store is active, so a look made before
	// EnableRekeyMarkers does not hide a marker that exists. suppressed is set
	// when that earlier start already announced this re-key.
	checkMu    sync.Mutex
	checked    bool
	suppressed atomic.Bool
}

// markerStore remembers, across restarts, which re-keys were announced. The
// consumer reads every delete as "the producer says it is gone", so repeating
// the announcement at each start would retract the legacy node forever. One
// small file per re-key lives in the state directory; a start that finds it
// stays silent.
// identityMigrationFile records, once per installation, whether declared
// identity migrations may be announced.
const identityMigrationFile = "identity-migration"

// identityMigrations latches the decision for this process: 0 = never
// decided, 1 = allowed, 2 = forbidden.
var identityMigrations atomic.Int32

// DecideIdentityMigrations decides, once per installation, whether declared
// identity migrations may be announced, and latches it for this process.
//
// A declared migration (a same_as alias to the old spelling, then the
// retirement of the old key, cf. armRekey in the SNMP probe) only makes
// sense if this agent actually emitted the old key, i.e. it was already
// running before this version. On a fresh install it would produce aliases
// toward identities that never existed — noise on the consumer's alert
// counter. The decision is taken once, at the first start under this
// version, and kept: a fresh install that restarts must not migrate later.
//
// An empty dir decides nothing (allowed, no state change), which keeps
// tests and tools stateless.
func DecideIdentityMigrations(dir string, hadPriorState bool) (allowed bool, err error) {
	if dir == "" {
		return true, nil
	}
	path := filepath.Join(dir, identityMigrationFile)
	if content, readErr := os.ReadFile(path); readErr == nil { // #nosec G304 -- the agent's own state directory
		switch string(bytes.TrimSpace(content)) {
		case "migrate":
			identityMigrations.Store(1)
			return true, nil
		case "fresh":
			identityMigrations.Store(2)
			return false, nil
		default:
			// Unknown content: refuse rather than guess.
			identityMigrations.Store(2)
			return false, nil
		}
	}
	allowed = hadPriorState
	content := "fresh\n"
	if allowed {
		content = "migrate\n"
	}
	if err = os.MkdirAll(dir, 0o750); err == nil {
		err = os.WriteFile(path, []byte(content), 0o600)
	}
	if allowed {
		identityMigrations.Store(1)
	} else {
		identityMigrations.Store(2)
	}
	// A write failure still applies the computed decision for this process;
	// the caller logs the error, and the next start decides again.
	return allowed, err
}

// IdentityMigrationsAllowed reports whether declared identity migrations may
// be announced. It is true while no decision was ever taken (tests, tools)
// or once the decision was "migrate".
func IdentityMigrationsAllowed() bool {
	return identityMigrations.Load() == 0 || identityMigrations.Load() == 1
}

// ResetIdentityMigrations clears the latched decision. For tests and tools.
func ResetIdentityMigrations() {
	identityMigrations.Store(0)
}

type markerStore struct {
	dir      string
	warn     func(error)
	warnOnce sync.Once
}

var markers atomic.Pointer[markerStore]

// RekeyMarkerDir returns the directory of the active marker store, or ""
// when markers are disabled (stateless mode, tests).
func RekeyMarkerDir() string {
	if ms := markers.Load(); ms != nil {
		return ms.dir
	}
	return ""
}

// EnableRekeyMarkers makes announcers announce once per state directory
// instead of at every process start. warn receives the first failure to
// write a marker (the announcement is then repeated at the next start, as
// before). An empty dir restores the stateless behaviour.
func EnableRekeyMarkers(dir string, warn func(error)) {
	if dir == "" {
		markers.Store(nil)
		return
	}
	markers.Store(&markerStore{dir: dir, warn: warn})
}

func identityPayload(typ string, id map[string]any) string {
	payload, _ := json.Marshal(struct {
		Type string         `json:"type"`
		ID   map[string]any `json:"id"`
	}{Type: typ, ID: id})
	return string(payload)
}

func (r *RekeyAnnouncer) markerPath(m *markerStore) string {
	sum := sha256.Sum256([]byte(r.markerKey()))
	return filepath.Join(m.dir, "rekey-"+hex.EncodeToString(sum[:8])+".announced")
}

func (r *RekeyAnnouncer) checkMarker() {
	r.checkMu.Lock()
	defer r.checkMu.Unlock()
	if r.checked {
		return
	}
	m := markers.Load()
	if m == nil {
		return
	}
	r.checked = true
	if _, err := os.Stat(r.markerPath(m)); err == nil {
		r.suppressed.Store(true)
	}
}

func (r *RekeyAnnouncer) writeMarker() {
	m := markers.Load()
	if m == nil {
		return
	}
	err := os.MkdirAll(m.dir, 0o755)
	if err == nil {
		err = os.WriteFile(r.markerPath(m), []byte(identityPayload(r.legacyType, r.legacyID)+" -> "+identityPayload(r.newType, r.newID)+"\n"), 0o644)
	}
	if err != nil && m.warn != nil {
		m.warnOnce.Do(func() { m.warn(err) })
	}
}

// RekeyAnnounceCycles is how many observation cycles carry the announcement.
// Three covers a late subscriber and a dropped event without turning a one-off
// migration signal into a recurring one.
const RekeyAnnounceCycles = 3

func cloneID(id map[string]any) map[string]any {
	if id == nil {
		return nil
	}
	out := make(map[string]any, len(id))
	for k, v := range id {
		out[k] = v
	}
	return out
}

func idMapsEqual(a, b map[string]any) bool {
	if len(a) != len(b) {
		return false
	}
	for k, av := range a {
		bv, ok := b[k]
		if !ok || av != bv {
			return false
		}
	}
	return true
}

// NewRekeyAnnouncer returns an announcer for an identity that changed, or nil
// when the two spellings are equal — nothing was re-keyed, so there is no node
// to retire and no alias to draw. Returning nil rather than an inert object
// keeps "did anything change" answerable at the call site.
func NewRekeyAnnouncer(entityType, idKey, legacyID, newID string) *RekeyAnnouncer {
	if legacyID == "" || newID == "" || legacyID == newID {
		return nil
	}
	return NewRekeyAnnouncerWithIDs(
		entityType,
		map[string]any{idKey: legacyID},
		entityType,
		map[string]any{idKey: newID},
	)
}

// NewRekeyAnnouncerWithIDs returns an announcer for identities that changed,
// including identities of different types with multi-key ids. It returns nil
// when either identity is empty or the two spellings are equal.
func NewRekeyAnnouncerWithIDs(legacyType string, legacyID map[string]any, newType string, newID map[string]any) *RekeyAnnouncer {
	if len(legacyID) == 0 || len(newID) == 0 {
		return nil
	}
	if legacyType == newType && idMapsEqual(legacyID, newID) {
		return nil
	}
	return &RekeyAnnouncer{
		legacyType: legacyType,
		legacyID:   cloneID(legacyID),
		newType:    newType,
		newID:      cloneID(newID),
	}
}

// Live marks the announcer as an observed migration — the identity changed
// between two reads of the same object — and exempts it from the
// fresh-install decision. Nil-safe; returns r for chaining.
func (r *RekeyAnnouncer) Live() *RekeyAnnouncer {
	if r == nil {
		return nil
	}
	r.live = true
	return r
}

// Announce publishes the delete of the old identity, one cycle after the alias
// started leaving, so the consumer can still resolve the same_as against a
// live target. Call it once per observation cycle; it stops on its own after
// the alias has run for RekeyAnnounceCycles+1 cycles.
func (r *RekeyAnnouncer) Announce() {
	if r == nil {
		return
	}
	if !r.live && !IdentityMigrationsAllowed() {
		return
	}
	r.checkMarker()
	if r.suppressed.Load() {
		return
	}
	n := r.announced.Add(1)
	if n > RekeyAnnounceCycles+1 || n == 1 {
		return
	}
	if n == RekeyAnnounceCycles+1 {
		defer r.writeMarker()
	}
	PublishEvent(Event{
		Kind:         EntityDelete,
		Entity:       &Entity{Type: r.legacyType, ID: r.legacyID},
		DeleteReason: ReasonRekeyed,
	})
}

// SameAs returns the alias edge from the new identity to the retired one, or
// ok=false once the announcement window has closed.
//
// The edge carries basis and confidence because the consumer treats a same_as
// WITHOUT a valid confidence as inert — it collapses nothing (ADR 0020). An
// alias missing them travels the whole wire and then does nothing, which is the
// worst of both: the cost of sending it and none of the effect.
func (r *RekeyAnnouncer) SameAs() (Relation, bool) {
	if r == nil {
		return Relation{}, false
	}
	if !r.live && !IdentityMigrationsAllowed() {
		return Relation{}, false
	}
	r.checkMarker()
	if r.suppressed.Load() || r.announced.Load() > RekeyAnnounceCycles+1 {
		return Relation{}, false
	}
	return Relation{
		Type:     RelSameAs,
		FromType: r.newType,
		FromID:   r.newID,
		ToType:   r.legacyType,
		ToID:     r.legacyID,
		Attributes: map[string]any{
			"toise.relationship.basis":      "rekey",
			"toise.relationship.confidence": 1.0,
		},
	}, true
}

// markerKey names the marker of this re-key. A single-key re-key within one
// type keeps the spelling markers were written under before multi-key ids,
// so a host that already announced it does not announce it again.
func (r *RekeyAnnouncer) markerKey() string {
	if r.legacyType == r.newType && len(r.legacyID) == 1 && len(r.newID) == 1 {
		for k, legacy := range r.legacyID {
			if newVal, ok := r.newID[k]; ok {
				return fmt.Sprint(r.legacyType, "|", k, "|", legacy, "|", newVal)
			}
		}
	}
	return identityPayload(r.legacyType, r.legacyID) + "|" + identityPayload(r.newType, r.newID)
}
