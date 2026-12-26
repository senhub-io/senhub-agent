package discover

import (
	"sync"
	"time"
)

type UncoveredMetric struct {
	readListeners func() ([]Listener, error) // injecté (prod : discover.ReadListeners)
	appliedProbes func() []ProbeTarget       // injecté : les sondes réellement appliquées
	cat           Catalog
	ttl           time.Duration // fraîcheur avant de relancer un calcul
	maxAge        time.Duration // au-delà, on ne rend plus la valeur
	now           func() time.Time

	mu         sync.Mutex
	value      int
	computedAt time.Time
	hasValue   bool
	computing  bool
}

// NewUncoveredMetric crée la source avec ttl=60s (cadence de découverte),
// maxAge=5min (au-delà la valeur est jugée périmée) et now=time.Now.
func NewUncoveredMetric(readListeners func() ([]Listener, error), appliedProbes func() []ProbeTarget, cat Catalog) *UncoveredMetric {
	return &UncoveredMetric{
		readListeners: readListeners,
		appliedProbes: appliedProbes,
		cat:           cat,
		ttl:           60 * time.Second,
		maxAge:        5 * time.Minute,
		now:           time.Now,
	}
}

// Value rend la dernière valeur calculée, et ok=true SEULEMENT si elle a moins
// de maxAge. Elle ne fait jamais le balayage elle-même : si la valeur est absente
// ou vieille d'au moins ttl, un recalcul est lancé en arrière-plan (single-flight :
// jamais plus d'un goroutine de calcul à la fois, sinon chaque scrape déclencherait
// un balayage réseau concurrent).
func (m *UncoveredMetric) Value() (int, bool) {
	m.mu.Lock()
	t := m.now()
	stale := !m.hasValue || t.Sub(m.computedAt) >= m.ttl
	if stale && !m.computing {
		m.computing = true
		go m.recompute()
	}
	value, computedAt, hasValue := m.value, m.computedAt, m.hasValue
	m.mu.Unlock()

	// maxAge : si la découverte échoue durablement, on finit par cesser d'exposer
	// une valeur qui n'est plus représentative de l'hôte.
	if !hasValue || t.Sub(computedAt) >= m.maxAge {
		return 0, false
	}
	return value, true
}

// recompute effectue le balayage hors du chemin chaud. Le verrou n'est jamais
// tenu pendant readListeners/Classify, qui peuvent être lents.
func (m *UncoveredMetric) recompute() {
	defer func() {
		m.mu.Lock()
		m.computing = false
		m.mu.Unlock()
	}()

	listeners, err := m.readListeners()
	if err != nil {
		// On garde l'ancienne valeur : ni value ni computedAt ne sont modifiés.
		return
	}
	applied := m.appliedProbes()
	rep := Classify(listeners, applied, m.cat)

	m.mu.Lock()
	m.value = rep.UncoveredCount
	m.computedAt = m.now()
	m.hasValue = true
	m.mu.Unlock()
}
