package hostsw

import (
	"context"
	"errors"
	"sort"
	"sync"
	"time"

	"senhub-agent.go/internal/agent/services/entity"
)

const (
	entityType     = "host.software"
	scope          = entity.ScopeHostSoftware
	relInstalledOn = "installed_on"
	// confirmEvery is how often an unchanged package is announced again;
	// lifetime is the liveness it declares, so four confirmations fit in it.
	confirmEvery = 6 * time.Hour
	lifetime     = 24 * time.Hour
	readTimeout  = 2 * time.Minute
)

var errUnsupported = errors.New("installed software is read on Linux and Windows only")

// Source reports the host's installed software as host.software entities.
type Source struct {
	hostID   func() string
	interval time.Duration                        // how often the databases are read
	read     func(context.Context) ([]pkg, error) // readInstalled; tests replace it
	now      func() time.Time
	warn     func(err error) // called once when a failing streak starts; may be nil

	mu       sync.Mutex
	pkgs     []pkg     // last successful read
	readAt   time.Time // when it was read; zero before the first success
	nextRead time.Time
	reading  bool
	failing  bool
}

// New returns a Source that identifies the host through hostID and re-reads
// the package databases every interval.
func New(hostID func() string, interval time.Duration, warn func(error)) *Source {
	if interval <= 0 {
		interval = time.Hour
	}
	return &Source{
		hostID:   hostID,
		interval: interval,
		read:     readInstalled,
		now:      time.Now,
		warn:     warn,
	}
}

// Cadence reports how often the databases are read.
func (s *Source) Cadence() time.Duration { return s.interval }

// Observe launches a read when due and returns the last successful view.
// It never blocks on the read itself.
func (s *Source) Observe() (entity.Observation, bool) {
	hid := s.hostID()
	if hid == "" {
		return entity.Observation{}, false
	}

	now := s.now()

	s.mu.Lock()
	if !s.reading && !now.Before(s.nextRead) {
		s.reading = true
		s.nextRead = now.Add(s.interval)
		go s.doRead()
	}
	pkgs := s.pkgs
	readAt := s.readAt
	s.mu.Unlock()

	if readAt.IsZero() {
		return entity.Observation{}, false
	}
	return build(hid, pkgs, readAt), true
}

// doRead performs one database read and records its outcome.
func (s *Source) doRead() {
	ctx, cancel := context.WithTimeout(context.Background(), readTimeout)
	defer cancel()

	pkgs, err := s.read(ctx)

	s.mu.Lock()
	if err == nil {
		s.pkgs = pkgs
		s.readAt = s.now()
		s.failing = false
		s.reading = false
		s.mu.Unlock()
		return
	}
	report := !s.failing && s.warn != nil && !errors.Is(err, errUnsupported)
	s.failing = true
	s.mu.Unlock()
	// Outside the lock: the callback may log, or call back into the
	// source. The read stays marked running until it has, so no other
	// read starts meanwhile.
	if report {
		s.warn(err)
	}
	s.mu.Lock()
	s.reading = false
	s.mu.Unlock()
}

// build turns a successful read into an observation.
func build(hostID string, pkgs []pkg, readAt time.Time) entity.Observation {
	sorted := make([]pkg, 0, len(pkgs))
	seen := make(map[string]struct{}, len(pkgs))
	for _, p := range pkgs {
		key := p.Type + "\x00" + p.ID
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		sorted = append(sorted, p)
	}
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Type != sorted[j].Type {
			return sorted[i].Type < sorted[j].Type
		}
		return sorted[i].ID < sorted[j].ID
	})

	obs := entity.Observation{
		Entities:  make([]entity.Entity, 0, len(sorted)),
		Relations: make([]entity.Relation, 0, len(sorted)),
	}
	for _, p := range sorted {
		id := map[string]any{
			"host.id":            hostID,
			"artifact.type":      p.Type,
			"senhub.software.id": p.ID,
		}
		attrs := map[string]any{
			"artifact.name":    p.Name,
			"artifact.version": p.Version,
		}
		if p.Arch != "" {
			attrs["senhub.software.arch"] = p.Arch
		}
		if p.Vendor != "" {
			attrs["senhub.software.vendor"] = p.Vendor
		}
		if p.PURL != "" {
			attrs["artifact.purl"] = p.PURL
		}
		if p.InstallTime != 0 {
			attrs["senhub.software.install_time"] = p.InstallTime
		}
		obs.Entities = append(obs.Entities, entity.Entity{
			Type:         entityType,
			ID:           id,
			Attributes:   attrs,
			Scope:        scope,
			ObservedAt:   readAt,
			Cadence:      lifetime,
			ConfirmEvery: confirmEvery,
		})
		obs.Relations = append(obs.Relations, entity.Relation{
			Type:     relInstalledOn,
			FromType: entityType,
			FromID:   id,
			ToType:   "host",
			ToID:     map[string]any{"host.id": hostID},
		})
	}
	return obs
}
