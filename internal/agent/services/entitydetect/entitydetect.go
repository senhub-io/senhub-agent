// Package entitydetect runs the producer half of the entity rail: it
// polls the registered sources and publishes the events that describe
// what this host is and what it runs.
//
// It exists as a service of its own because the producer was built
// inside the OTLP strategy, which made the whole rail conditional on one
// output being configured. An agent deployed for Zabbix, PRTG or Nagios
// registered entity sources from its probes that nothing ever polled, so
// the question "can this output carry entities" could not even be asked
// — the events were never produced (#932).
//
// The consumer half stays where it belongs: each output subscribes to
// entity.SubscribeEvents and encodes what it can use. The channel fans
// out, so several outputs can read the same events.
package entitydetect

import (
	"context"
	"fmt"
	"net"
	"os"
	"reflect"
	"runtime"
	"sync"
	"time"

	"senhub-agent.go/internal/agent/services/agentstate"
	"senhub-agent.go/internal/agent/services/common"
	"senhub-agent.go/internal/agent/services/ebpfclient"
	"senhub-agent.go/internal/agent/services/entity"
	"senhub-agent.go/internal/agent/services/entity/hostcaller"
	"senhub-agent.go/internal/agent/services/entity/hostdep"
	"senhub-agent.go/internal/agent/services/entity/hostiface"
	"senhub-agent.go/internal/agent/services/entity/hostnet"
	"senhub-agent.go/internal/agent/services/entity/hostsvc"
	"senhub-agent.go/internal/agent/services/entity/hostsw"
	"senhub-agent.go/internal/agent/services/entity/macindex"
	"senhub-agent.go/internal/agent/services/governance"
	"senhub-agent.go/internal/agent/services/logger"
)

// Config is what the producer needs. It carries nothing about how the
// events are encoded or shipped: that belongs to whichever output
// consumes them.
type Config struct {
	// Enabled starts the detector. Off means the sources probes register
	// are never polled and no event is produced.
	Enabled bool

	// Interval is the heartbeat cadence. Every entity and relation is
	// re-emitted each interval, and the interval travels on each event as
	// the consumer's liveness backstop.
	Interval time.Duration

	// AgentInstanceID is the agent's own service.instance.id, which the
	// probe sources stamp on the `monitors` edge so it points at the same
	// node the foundation describes.
	AgentInstanceID string
	AgentService    string
	AgentVersion    string

	// Environment is stamped on the host entity.
	Environment string
	// Governance is the operator metadata for this host
	// (owner, criticality, location, lifecycle).
	Governance governance.Governance

	// DependsOnEnabled gates the outbound dependency source. Off by
	// default: mapping a host's outbound connections can be
	// privacy-sensitive (#213).
	DependsOnEnabled      bool
	DependsOnDebounce     int
	DependsOnExcludeCIDRs []*net.IPNet

	// InboundCallersEnabled reports the callers of the host's listeners as
	// log records and a metric. Off by default; needs the detector, whose
	// cycle is the clock of the socket read, and an OTLP logs signal.
	InboundCallersEnabled bool
	// InboundPublicAddresses is clear, truncated or count; empty is clear.
	InboundPublicAddresses string

	// EBPFEnabled lets the dependency source consult the senhub-ebpf helper
	// when its socket exists. On by default; harmless without the helper.
	EBPFEnabled bool

	// NeighborsEnabled gates the ARP/NDP neighbour source. Off by
	// default: network.neighbor consumers are not deployed everywhere.
	NeighborsEnabled bool

	// NeighborsResolvesTo lets the neighbour sources link a neighbour to the
	// interface owning its MAC (resolves_to). Off by default: the consumer
	// must first accept the relation's basis and confidence attributes.
	NeighborsResolvesTo bool

	// AggregationEnabled lets the interface sources link a LAG member to its
	// aggregate (aggregated_into) and describe the membership. Off by
	// default: the consumer must first register the relation.
	AggregationEnabled bool

	// SoftwareEnabled gates the installed-software inventory, read every
	// SoftwareInterval. Off by default: the consumer must first register
	// the host.software type.
	SoftwareEnabled  bool
	SoftwareInterval time.Duration
}

// Service is the lifecycle wrapper around the detector.
type Service struct {
	cfg    Config
	logger *logger.ModuleLogger

	// mu serialises Start, Shutdown and Reconfigure: a configuration
	// change arrives on the watcher's goroutine.
	mu sync.Mutex
	// runCtx is the context Start was given, kept so Reconfigure can
	// restart the detector under the agent's lifetime.
	runCtx context.Context

	cancel      context.CancelFunc
	unregisters []func()
}

// New builds the service. It does not start anything.
func New(cfg Config, base *logger.Logger) *Service {
	publishInstanceID(cfg)
	return &Service{cfg: cfg, logger: logger.NewModuleLogger(base, "entity.detector")}
}

// publishInstanceID makes the agent's instance id readable before any
// probe collects. A probe freezes its `monitors` edge into the
// observation it builds at the end of a collection; one built before the
// id was known carried no edge, so the detector's first cycle dropped
// every remote database as an orphan, and entities enabled later from the
// console began the same way.
func publishInstanceID(cfg Config) {
	if cfg.AgentInstanceID != "" {
		agentstate.SetAgentInstanceID(cfg.AgentInstanceID)
	}
}

func (s *Service) GetName() string { return "EntityDetector" }

// Start registers the host-side sources and runs the detector until ctx
// is cancelled. With Enabled false it returns having done nothing, so an
// agent that does not want the cost pays none of it.
func (s *Service) Start(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.runCtx = ctx
	return s.startLocked(ctx)
}

// Reconfigure applies a new configuration to a running service. The
// choice to produce entities used to be made once at agent start, so
// enabling entities on an output from the console, which applies on save,
// did nothing until the next restart. A changed configuration now stops
// the detector and starts it again; an unchanged one is left alone.
func (s *Service) Reconfigure(cfg Config) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if reflect.DeepEqual(cfg, s.cfg) {
		return nil
	}
	s.shutdownLocked()
	s.cfg = cfg
	publishInstanceID(cfg)
	if s.runCtx == nil {
		return nil // not started yet: Start will use the new configuration
	}
	s.logger.Info().Bool("enabled", cfg.Enabled).Msg("entity detection reconfigured")
	return s.startLocked(s.runCtx)
}

func (s *Service) startLocked(ctx context.Context) error {
	// The detector goroutine outlives a Reconfigure that swaps s.cfg under
	// the lock, so its closures read this snapshot, never s.cfg.
	cfg := s.cfg
	if !cfg.Enabled {
		return nil
	}

	var warnDegenerate sync.Once

	// warnIgnoredHostID names a SENHUB_HOST_ID the agent could not use, once.
	var warnIgnoredHostID sync.Once
	hostFn := func() (entity.HostIdentity, error) {
		hi, err := common.GetHostIdentity()
		if err != nil {
			return entity.HostIdentity{}, err
		}
		if common.DegenerateHostID(hi.ID) {
			warnDegenerate.Do(func() {
				s.logger.Error().
					Str("host_id", hi.ID).
					Msg("This host's identity looks like an example or a blank value; every host carrying it merges into one on the topology graph. Set a real SENHUB_HOST_ID or fix the machine's DMI/machine-id")
			})
		}
		idSource := ""
		if common.HostIDFromConfiguration(hi.ID) {
			idSource = "configuration"
		} else if v := os.Getenv("SENHUB_HOST_ID"); v != "" {
			warnIgnoredHostID.Do(func() {
				s.logger.Error().
					Str("senhub_host_id", v).
					Str("host_id", hi.ID).
					Msg("SENHUB_HOST_ID is set but not used: it must be 32 hexadecimal characters (dashes optional) and not an example or blank value. The host keeps the identity derived from the machine")
			})
		}
		return entity.HostIdentity{
			ID:                    hi.ID,
			IDSource:              idSource,
			Name:                  hi.Name,
			OSType:                hi.OSType,
			Arch:                  hi.Arch,
			OSName:                hi.OSName,
			OSVersion:             hi.OSVersion,
			OSBuildID:             hi.OSBuildID,
			OSDescription:         hi.OSDescription,
			CPUModel:              hi.CPUModel,
			CPUVendor:             hi.CPUVendor,
			HWVendor:              hi.HWVendor,
			HWModel:               hi.HWModel,
			HWSerial:              hi.HWSerial,
			CPULogicalCount:       hi.CPULogicalCount,
			CPUPhysicalCount:      hi.CPUPhysicalCount,
			CPUFreqHz:             hi.CPUFreqHz,
			MemTotal:              hi.MemTotal,
			DiskTotal:             hi.DiskTotal,
			Virtualization:        hi.Virtualization,
			ChassisType:           hi.ChassisType,
			CloudProvider:         hi.CloudProvider,
			CloudRegion:           hi.CloudRegion,
			CloudAvailabilityZone: hi.CloudAvailabilityZone,
			CloudAccountID:        hi.CloudAccountID,
			HostType:              hi.HostType,
			ContainerRuntime:      hi.ContainerRuntime,
			K8sNodeName:           hi.K8sNodeName,
			Environment:           cfg.Environment,
			Governance:            cfg.Governance.Attributes(),
		}, nil
	}
	agentFn := func() entity.AgentIdentity {
		return entity.AgentIdentity{
			InstanceID:     cfg.AgentInstanceID,
			ServiceName:    cfg.AgentService,
			ServiceVersion: cfg.AgentVersion,
		}
	}

	// Probe entity sources stamp the From endpoint of their `monitors`
	// edge with this, so it must be set before the detector polls them.
	agentstate.SetAgentInstanceID(cfg.AgentInstanceID)

	hostIDFn := func() string {
		hi, err := common.GetHostIdentity()
		if err != nil {
			return ""
		}
		return hi.ID
	}
	s.unregisters = append(s.unregisters,
		entity.RegisterSource(hostnet.New(hostIDFn)),
		entity.RegisterSource(hostsvc.New(hostIDFn)),
		entity.RegisterSource(hostiface.New(hostIDFn)))

	if cfg.SoftwareEnabled && (runtime.GOOS == "linux" || runtime.GOOS == "windows") {
		warn := func(err error) {
			s.logger.Warn().Err(err).Msg("installed software unreadable; keeping the last inventory read")
		}
		s.unregisters = append(s.unregisters, entity.RegisterSource(hostsw.New(hostIDFn, cfg.SoftwareInterval, warn)))
	}

	macindex.SetEnabled(cfg.NeighborsResolvesTo)
	entity.SetAggregationEnabled(cfg.AggregationEnabled)
	if cfg.NeighborsEnabled {
		s.unregisters = append(s.unregisters, entity.RegisterSource(hostnet.NewNeighborSource(hostIDFn)))
	}

	if cfg.DependsOnEnabled || cfg.InboundCallersEnabled {
		dep := hostdep.New(hostIDFn, cfg.DependsOnDebounce, cfg.DependsOnExcludeCIDRs)
		if cfg.InboundCallersEnabled {
			threshold := cfg.DependsOnDebounce
			if threshold < 1 {
				threshold = hostdep.DefaultThreshold
			}
			tracker := hostcaller.New(hostcaller.Config{
				Threshold: threshold,
				OnInterfaceError: func(err error) {
					s.logger.Warn().Err(err).Msg("host interface list unreadable; inbound callers are classified by address alone, so callers behind a container bridge may be reported")
				},
				Public: hostcaller.ParsePublicMode(cfg.InboundPublicAddresses),
			})
			dep.SetInboundSink(tracker.Observe)
			s.unregisters = append(s.unregisters, hostcaller.Install(tracker))
		}
		if !cfg.DependsOnEnabled {
			dep.DisableOutbound()
		}
		// Mapping a socket to its owning process reads /proc/<pid>/fd,
		// which is owner-only: a non-root daemon sees every other
		// service's connections with no owner and can emit nothing for
		// them (#808). Say so once, with the counts, rather than let an
		// empty rail read as "this host depends on nothing".
		dep.OnBlind(func(observed, unattributable int) {
			s.logger.Warn().
				Int("outbound_sockets", observed).
				Int("unattributable", unattributable).
				Msg("outbound dependencies could not be attributed to a process; the agent may lack the privilege to read them")
		})
		if cfg.EBPFEnabled {
			var lastMu sync.Mutex
			lastErr := ""
			dep.SetEBPF(ebpfclient.New(""), func(err error) {
				if ebpfclient.IsAbsent(err) {
					return
				}
				lastMu.Lock()
				repeat := lastErr == err.Error()
				lastErr = err.Error()
				lastMu.Unlock()
				if !repeat {
					s.logger.Warn().Err(err).Msg("the senhub-ebpf helper socket exists but does not answer; sockets of other users stay unattributed")
				}
			})
		}
		s.unregisters = append(s.unregisters, entity.RegisterSource(dep))
	}

	det := entity.NewDetector(hostFn, agentFn, cfg.Interval)
	det.OnOrphanRelations(func(orphans []entity.Relation) {
		for _, r := range orphans {
			s.logger.Warn().
				Str("relation", r.Type).
				Str("from_type", r.FromType).
				Str("to_type", r.ToType).
				Msg("entity relation has no source entity this cycle; dropped before emission")
		}
	})
	// A conflict repeats every cycle until its cause is fixed: warn once per
	// entity and attribute, and let the counter carry the rate.
	var conflictMu sync.Mutex
	conflictWarned := map[string]bool{}
	det.OnAttributeConflict(func(c entity.AttributeConflict) {
		key := fmt.Sprintf("%s|%v|%s", c.Type, c.ID, c.Attribute)
		conflictMu.Lock()
		first := !conflictWarned[key]
		conflictWarned[key] = true
		conflictMu.Unlock()
		if !first {
			return
		}
		s.logger.Warn().
			Str("entity_type", c.Type).
			Interface("entity_id", c.ID).
			Str("attribute", c.Attribute).
			Interface("kept", c.Kept).
			Interface("dropped", c.Dropped).
			Msg("two sources report different values for the same entity attribute; kept one by scope order")
	})
	// Which entities several sources report is a fact of the deployment,
	// not a fault: say it once per entity, at debug.
	mergedSeen := map[string]bool{}
	det.OnDuplicateMerged(func(e entity.Entity, copies int) {
		key := fmt.Sprintf("%s|%v", e.Type, e.ID)
		conflictMu.Lock()
		first := !mergedSeen[key]
		mergedSeen[key] = true
		conflictMu.Unlock()
		if first {
			s.logger.Debug().
				Str("entity_type", e.Type).
				Interface("entity_id", e.ID).
				Int("copies", copies).
				Msg("entity reported by several sources; copies merged")
		}
	})
	det.OnCadenceBeyondCeiling(func(cadence time.Duration) {
		s.logger.Warn().
			Dur("cadence", cadence).
			Dur("consumer_ceiling", entity.ConsumerIntervalCeiling).
			Msg("an entity source reads slower than the graph consumer accepts; its entities are announced with that cadence and will be refused there")
	})
	det.OnOrphanEntities(func(orphans []entity.Entity) {
		for _, e := range orphans {
			s.logger.Warn().
				Str("entity_type", e.Type).
				Interface("entity_id", e.ID).
				Msg("entity has no relation; dropped before emission (anti-orphan guard)")
		}
	})
	det.OnMonitorsHoldError(func(err error) {
		s.logger.Warn().Err(err).
			Msg("cannot persist the monitors edges of silent targets; after a restart their edges may be retracted before the targets expire")
	})

	runCtx, cancel := context.WithCancel(ctx)
	s.cancel = cancel
	go det.Run(runCtx)

	s.logger.Info().
		Dur("interval", cfg.Interval).
		Bool("depends_on", cfg.DependsOnEnabled).
		Bool("inbound_callers", cfg.InboundCallersEnabled).
		Bool("ebpf", cfg.EBPFEnabled).
		Bool("neighbors", cfg.NeighborsEnabled).
		Bool("neighbors_resolves_to", cfg.NeighborsResolvesTo).
		Bool("aggregation", cfg.AggregationEnabled).
		Msg("entity detection started")
	return nil
}

// Shutdown stops the detector and releases the host sources, so a
// restart does not register them twice.
func (s *Service) Shutdown(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.shutdownLocked()
	return nil
}

func (s *Service) shutdownLocked() {
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	for _, unregister := range s.unregisters {
		unregister()
	}
	s.unregisters = nil
}
