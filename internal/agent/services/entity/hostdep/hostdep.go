// Package hostdep is the host-side dependency entity source (#457): from the
// kernel socket table it derives durable OUTBOUND dependency edges and emits
// each as a service.instance --depends_on--> network.endpoint relation, so the
// graph shows "service A depends on B:443" — the relational context an LLM
// needs to reason about the system.
//
// Contract (Toise #184, the connection-topology design note):
//
//   - The dependent (source of the edge) is a service.instance, the spec-native
//     running-service entity. The agent mints its identity from the local
//     owning process the same way the probes do (service.instance.id =
//     "<exe>@<host.id>"); it never reads the peer's identity. A connection whose
//     local owner cannot be named is skipped, not attributed to a guessed
//     entity (data-model MUST-NOT: do not emit an identity you cannot populate).
//   - The target is an observable network.endpoint keyed on what the observer
//     can see: {server.address, server.port, network.transport}. It is emitted
//     as its own entity in the same cycle — Toise resolves a relation's
//     endpoints by identity and drops an edge whose target was never observed.
//     The consumer resolves the endpoint to the canonical remote listener/host
//     at read time (a read overlay, never written back).
//
// Direction: a TCP ESTABLISHED row whose local port is in our own LISTEN set is
// inbound (someone depends on us — answered consumer-side by incoming
// traversal) and ignored here; otherwise it is outbound and is a dependency.
//
// Durability: an edge is emitted only after its peer endpoint has persisted
// across `threshold` consecutive scrapes (debounce), aggregated per distinct
// peer endpoint — never per socket. This keeps the truth store free of
// ephemeral flow (live per-socket telemetry is out of scope). The edge carries
// no attributes (connection counts/bytes are telemetry, deferred in the spec).
package hostdep

import (
	"fmt"
	"net"
	"net/netip"
	"os"
	"strconv"
	"sync"
	"time"

	gnet "github.com/shirou/gopsutil/v3/net"
	"github.com/shirou/gopsutil/v3/process"
	"github.com/toise-dev/toise/pkg/emit"

	"senhub-agent.go/internal/agent/services/agentstate"
	"senhub-agent.go/internal/agent/services/entity"
	"senhub-agent.go/internal/agent/services/instanceid"
)

const (
	entityTypeServiceInstance = "service.instance"
	entityTypeNetworkEndpoint = "network.endpoint"
	entityTypeHost            = "host"
	idKeyServiceInstanceID    = "service.instance.id"
	idKeyHost                 = "host.id"
	idKeyServerAddress        = "server.address"
	idKeyServerPort           = "server.port"
	idKeyNetworkTransport     = "network.transport"
	attrServiceName           = "service.name"
	relDependsOn              = "depends_on"
	relRunsOn                 = "runs_on"
	transportTCP              = "tcp"

	statusListen      = "LISTEN"
	statusEstablished = "ESTABLISHED"

	// A peer endpoint must be seen this many consecutive scrapes before its edge
	// is emitted — the line between a durable dependency and ephemeral flow.
	// The configured value comes from entities.depends_on_debounce; this is the
	// fallback when the caller passes a non-positive threshold.
	defaultThreshold = 3

	// DefaultThreshold is defaultThreshold for the observers of the same read.
	DefaultThreshold = defaultThreshold
)

// peerKey aggregates per distinct (dependent service, peer endpoint): many
// sockets from the same service to the same peer collapse to one edge.
type peerKey struct {
	svcID, addr, port string
}

// streakState is a peer endpoint's debounce position. hits is how many scrapes
// have confirmed it (capped at the threshold); misses is how many consecutive
// scrapes have not.
//
// The two are separate because the debounce must not be one-sided. An edge that
// took `threshold` scrapes to assert used to be retracted by ONE missed scrape:
// the streak map was rebuilt from what the scrape saw, so anything absent lost
// its progress outright. Since depends_on is retired by absence at the
// consumer, that turned a single missed observation into a removed edge and
// back again — visible as flapping, and as two independent consumers of the
// same fan-out disagreeing on which edges exist (#808).
//
// An observation is worth as much when it is missing as when it arrives, so the
// tolerance for going away is the same as the requirement for appearing.
type streakState struct {
	hits, misses int
	// dep is the last observation of this peer, kept so an edge inside the miss
	// tolerance can still be emitted: the point of tolerating a miss is that the
	// edge stays on the wire, and an edge cannot be rebuilt from a key alone.
	dep dependant
}

// dependant is the minted dependent plus the peer it depends on. foundation is
// set when the dependent is the agent's own process: its identity is the
// foundation service.instance (the agent key), which the foundation detector
// already emits with its runs_on — so hostdep emits only the depends_on edge
// for it, not a duplicate node (#494).
type dependant struct {
	svcID, svcName string
	addr, port     string
	foundation     bool
	// tuple is the socket this observation came from, the join key for the
	// per-edge connection metrics.
	tuple tupleKey
}

// nameEntry caches a pid's resolved executable name across scrapes, guarded by
// the process start time: a recycled pid (same number, new process) has a
// different createTime, so a stale entry misses and is re-resolved (#492).
type nameEntry struct {
	createTime int64
	name       string
}

// Source implements entity.Source for host outbound dependency edges.
type Source struct {
	hostID      func() string
	connections func(string) ([]gnet.ConnectionStat, error) // nil → gnet.Connections
	uidView     func() *uidView                             // nil → buildUIDView
	procName    func(int32) string                          // nil → gopsutil process name
	procCreated func(int32) (int64, bool)                   // nil → gopsutil CreateTime
	agentID     func() string                               // nil → agentstate.GetAgentInstanceID
	selfPID     func() int32                                // nil → os.Getpid
	ephemeral   func() (uint32, uint32)                     // nil → the OS dynamic port range
	now         func() time.Time                            // nil → time.Now
	threshold   int
	exclude     []*net.IPNet // peer endpoints in these ranges are dropped (privacy)
	// onBlind is called once, the first time the source finds it cannot
	// attribute any socket but its own. Nil-safe.
	onBlind  func(observed, unattributable int)
	blindOne sync.Once

	// inbound receives the inbound rows of every successful socket read.
	// noOutbound turns the dependency edges off, for an agent that wants
	// only the inbound rows: the read is shared, the edges are not.
	inbound    InboundSink
	noOutbound bool

	// ebpf is the optional helper view; ebpfView is its snapshot for the
	// scrape in progress, set and read under mu.
	ebpf        EBPFSource
	onEBPFError func(error)
	ebpfView    *ebpfView

	mu     sync.Mutex
	streak map[peerKey]streakState // debounce position per peer endpoint

	// nameLRU caches pid→name across scrapes so a busy host's stable owning
	// processes (a handful of servers owning thousands of sockets) are named
	// once, not on every cycle. Keyed by (pid, createTime); pruned each scrape
	// to the pids still present, so it cannot outgrow the live socket table.
	nameLRU map[int32]nameEntry

	// edges receives, after each successful scrape, the edges now emitted and
	// the sockets attributed to them (see edgemetrics.go).
	edges *edgeRegistry
}

// New builds the host-dependency source. hostID returns the host's stable id,
// used to mint the dependent service.instance.id (so an outbound dependency
// hangs off a service tied to this host). threshold is the debounce length (the
// number of consecutive scrapes a peer must persist before its edge is emitted);
// a non-positive value falls back to defaultThreshold. exclude lists peer IP
// ranges whose flows are dropped (operator privacy filter); nil disables it.
func New(hostID func() string, threshold int, exclude []*net.IPNet) *Source {
	if threshold < 1 {
		threshold = defaultThreshold
	}
	return &Source{
		hostID:    hostID,
		threshold: threshold,
		exclude:   exclude,
		streak:    map[peerKey]streakState{},
		nameLRU:   map[int32]nameEntry{},
		edges:     sharedEdges,
	}
}

// OnBlind registers a callback invoked once, the first time the source observes
// outbound sockets it cannot attribute to any process but its own — the shape a
// non-root daemon sees, since mapping a socket to its owner reads
// /proc/<pid>/fd and that is owner-only. Nil-safe; call before Observe.
func (s *Source) OnBlind(fn func(observed, unattributable int)) { s.onBlind = fn }

// InboundRow is one established connection whose local port is one of this
// host's listening ports: someone connected to a local listener.
type InboundRow struct {
	LocalPort  uint32
	LocalIP    string
	CallerIP   string
	CallerPort uint32
}

// InboundSink receives the inbound rows of one successful socket read, with
// the host id and the time of the read.
type InboundSink func(hostID string, rows []InboundRow, now time.Time)

// SetInboundSink registers the consumer of the inbound rows. They come from
// the read Observe already does, so no second scan of the socket table is
// made. Nil-safe; call before Observe.
func (s *Source) SetInboundSink(sink InboundSink) { s.inbound = sink }

// DisableOutbound keeps the socket read and the inbound sink but makes
// Observe return no dependency edge. Call before Observe.
func (s *Source) DisableOutbound() { s.noOutbound = true }

// inboundRows applies the direction rule of scrape from the other side: an
// ESTABLISHED row whose local port is in the LISTEN set is inbound.
func inboundRows(conns []gnet.ConnectionStat) []InboundRow {
	listenPorts := listenPortSet(conns)
	var rows []InboundRow
	for _, c := range conns {
		if c.Status != statusEstablished || !listenPorts[c.Laddr.Port] {
			continue
		}
		if c.Raddr.IP == "" || c.Raddr.Port == 0 {
			continue
		}
		rows = append(rows, InboundRow{
			LocalPort:  c.Laddr.Port,
			LocalIP:    c.Laddr.IP,
			CallerIP:   c.Raddr.IP,
			CallerPort: c.Raddr.Port,
		})
	}
	return rows
}

func listenPortSet(conns []gnet.ConnectionStat) map[uint32]bool {
	ports := map[uint32]bool{}
	for _, c := range conns {
		if c.Status == statusListen {
			ports[c.Laddr.Port] = true
		}
	}
	return ports
}

// excluded reports whether a peer IP falls in any operator-excluded range.
func (s *Source) excluded(ip string) bool {
	if len(s.exclude) == 0 {
		return false
	}
	parsed := net.ParseIP(ip)
	if parsed == nil {
		return false
	}
	for _, n := range s.exclude {
		if n.Contains(parsed) {
			return true
		}
	}
	return false
}

// Observe reads the socket table once (one scrape), advances the debounce
// streaks, and returns the durable dependency edges as a full snapshot. A
// failed read reports ok=false and leaves the streaks untouched — a transient
// sockets error must not delete every dependency in the consumer, nor reset the
// debounce progress.
func (s *Source) Observe() (entity.Observation, bool) {
	connFn := s.connections
	if connFn == nil {
		connFn = gnet.Connections
	}
	conns, err := connFn("tcp")
	if err != nil {
		return entity.Observation{}, false
	}
	hostID := s.hostID()
	if hostID == "" {
		return entity.Observation{}, false
	}

	if s.inbound != nil {
		nowFn := s.now
		if nowFn == nil {
			nowFn = time.Now
		}
		s.inbound(hostID, inboundRows(conns), nowFn())
	}
	if s.noOutbound {
		return entity.Observation{}.WithScope(entity.ScopeHostDep), true
	}

	// Owners by uid, read only when a socket's owner could not be read
	// directly; outside the lock, as it walks /proc.
	var view *uidView
	for _, c := range conns {
		if c.Status == statusEstablished && c.Pid == 0 {
			viewFn := s.uidView
			if viewFn == nil {
				viewFn = buildUIDView
			}
			view = viewFn()
			break
		}
	}

	eb := s.fetchEBPF()

	s.mu.Lock()
	defer s.mu.Unlock()

	s.ebpfView = eb
	deps, nextLRU, unattributable := s.scrape(conns, hostID, s.nameLRU, view)
	// Replace the LRU with only the pids named this scrape: a vanished pid drops
	// out, keeping the cache bounded by the live socket table.
	s.nameLRU = nextLRU

	// Blind: outbound sockets exist, and not one of them belongs to a process
	// this agent can name — the shape a non-root daemon sees, because mapping a
	// socket to its owner reads /proc/<pid>/fd and that is owner-only (#808).
	// Reporting an empty observation as a SUCCESS here would be a lie with
	// consequences: the tracker would read the absence as "nothing depends on
	// anything any more" and retire every dependency the consumer holds. Say the
	// view failed instead, which is what it did. The detector then serves the
	// last good one until its TTL, and past it stops re-asserting them without
	// a delete (#806) — we stopped being able to look, the dependencies did not
	// end. Only a complete, successful read that no longer lists one removes it.
	if unattributable > 0 && !hasAttributableDependant(deps) {
		s.blindOne.Do(func() {
			if s.onBlind != nil {
				s.onBlind(unattributable+len(deps), unattributable)
			}
		})
		return entity.Observation{}, false
	}

	// Advance the debounce. A peer seen this scrape gains a hit and clears its
	// misses; one that is absent gains a miss and keeps its hits, so an edge
	// asserted over `threshold` scrapes survives up to `threshold` missed ones
	// before it is given up. Past that it is dropped entirely and must earn its
	// way back.
	seen := make(map[peerKey]dependant, len(deps))
	for _, d := range deps {
		seen[peerKey{d.svcID, d.addr, d.port}] = d
	}
	next := make(map[peerKey]streakState, len(s.streak)+len(seen))
	for k, st := range s.streak {
		if _, present := seen[k]; present {
			continue // handled below, with its hit
		}
		if st.misses+1 > s.forgetAfter(st) {
			continue // gone long enough: drop it
		}
		next[k] = streakState{hits: st.hits, misses: st.misses + 1, dep: st.dep}
	}
	for k, d := range seen {
		hits := s.streak[k].hits + 1
		if hits > s.threshold {
			hits = s.threshold
		}
		next[k] = streakState{hits: hits, dep: d}
	}
	s.streak = next
	s.edges.publish(emittedEdges(next, s.threshold, hostID), deps)
	s.edges.setEBPFRetransmits(eb.retransmits())

	return buildObservation(next, s.threshold, hostID).WithScope(entity.ScopeHostDep), true
}

// earnWindow is how many scrapes a peer that has not yet earned its edge
// keeps its progress while absent. A short-lived flow is precisely one
// that is missing from most scrapes: a reverse proxy opening a request
// to a backend and closing it appears in a minority of samples and never
// in two running ones, so a peer that forgot its progress after as many
// misses as the threshold could never assert an edge, however long the
// agent ran. That is not a gap that averages out, it is a bias: the map
// showed what stays open and not what matters (#855).
const earnWindow = 15

// forgetAfter is how many consecutive misses a peer may collect before
// its progress is dropped. It is the same window whether the edge is
// still earning or already asserted, because the thing being counted is
// the same: how long a flow that shows up in a minority of samples may
// be out of sight without being gone.
//
// An asserted edge used to be dropped after as many misses as it took
// hits to assert it — two by default, ten minutes at a five-minute
// cadence — on the grounds that absence should retire it as fast as it
// appeared (#808). The two halves then disagreed about what an absence
// means: acquisition treats it as the normal regime of a brief flow,
// retraction treated two of them as proof. The same reverse proxy that
// needed the wide window to assert its upstream lost it again ten
// minutes later, over and over, while the dependency never stopped
// existing.
//
// The cost is the other way round and is the honest one: a dependency
// that really ends stays in the graph for the width of the window. A
// sampler cannot tell "gone" from "not sampled" faster than the
// phenomenon's own rhythm.
func (s *Source) forgetAfter(streakState) int { return ForgetAfter(s.threshold) }

// ForgetAfter is the miss tolerance for a given debounce threshold. Other
// observers of the same socket read use it so that "present", "absent" and
// "gone" mean the same thing wherever the table is looked at.
func ForgetAfter(threshold int) int {
	if threshold > earnWindow {
		return threshold
	}
	return earnWindow
}

// hasAttributableDependant reports whether the scrape named at least one owning
// process other than the agent itself. The agent can always name its own
// sockets — it owns them — so its presence alone does not mean attribution
// works on this host.
func hasAttributableDependant(deps []dependant) bool {
	for i := range deps {
		if !deps[i].foundation {
			return true
		}
	}
	return false
}

// scrape classifies one socket-table read into candidate outbound dependants.
// priorLRU is the previous scrape's pid→name cache; scrape returns the cache to
// keep (only the pids it named this scrape), which the caller swaps in under the
// lock.
func (s *Source) scrape(conns []gnet.ConnectionStat, hostID string, priorLRU map[int32]nameEntry, view *uidView) (deps []dependant, lru map[int32]nameEntry, unattributable int) {
	listenPorts := listenPortSet(conns)
	nameFn := s.procName
	if nameFn == nil {
		nameFn = processName
	}
	agentIDFn := s.agentID
	if agentIDFn == nil {
		agentIDFn = agentstate.GetAgentInstanceID
	}
	selfPIDFn := s.selfPID
	if selfPIDFn == nil {
		selfPIDFn = func() int32 { return int32(os.Getpid()) }
	}
	createdFn := s.procCreated
	if createdFn == nil {
		createdFn = processCreateTime
	}
	ephemeralFn := s.ephemeral
	if ephemeralFn == nil {
		ephemeralFn = osEphemeralRange
	}
	ephLow, ephHigh := ephemeralFn()
	self := selfPIDFn()
	agentID := agentIDFn()
	nameCache := map[int32]string{}
	nextLRU := make(map[int32]nameEntry)

	var out []dependant
	for _, c := range conns {
		if c.Status != statusEstablished || listenPorts[c.Laddr.Port] {
			continue // not established, or inbound (local port is one of ours)
		}
		if !resolvablePeer(c.Raddr.IP) || c.Raddr.Port == 0 || s.excluded(c.Raddr.IP) {
			continue
		}
		// A loopback peer on an OS dynamic port is the client side of a
		// one-shot local exchange (a port taken per request), not a service
		// anyone depends on: it would mint an endpoint per connection.
		if loopbackPeer(c.Raddr.IP) && c.Raddr.Port >= ephLow && c.Raddr.Port <= ephHigh {
			continue
		}
		name, ok := nameCache[c.Pid]
		if !ok {
			name = cachedName(c.Pid, nameFn, createdFn, priorLRU, nextLRU)
			nameCache[c.Pid] = name
		}
		d := dependant{
			addr: c.Raddr.IP,
			port: strconv.FormatUint(uint64(c.Raddr.Port), 10),
			tuple: tupleKey{
				laddr: normalizeIP(c.Laddr.IP), lport: c.Laddr.Port,
				raddr: normalizeIP(c.Raddr.IP), rport: c.Raddr.Port,
			},
		}
		switch {
		case c.Pid == self && agentID != "":
			// The agent's own outbound dependency: attach it to the foundation
			// service.instance (the agent key) instead of minting a parallel
			// <exe>@host node (#494). No name needed — the foundation owns the
			// node and its runs_on.
			d.svcID = agentID
			d.svcName = name
			d.foundation = true
		case name != "":
			d.svcID = name + "@" + hostID
			d.svcName = name
			// Another agent on this host is the node it reports itself as,
			// not a second <exe>@host one.
			if c.Pid != self {
				if id, ok := instanceid.ResolveForPID(c.Pid, name, agentID); ok {
					d.svcID = id
					d.svcName = instanceid.ServiceName
				}
			}
		default:
			// Owner unreadable without privilege: name it by its uid when
			// every process of that uid shares one executable name.
			if c.Pid == 0 {
				if n, ok := view.nameFor(normalizeIP(c.Laddr.IP), c.Laddr.Port, normalizeIP(c.Raddr.IP), c.Raddr.Port); ok {
					d.svcID = n + "@" + hostID
					d.svcName = n
					out = append(out, d)
					continue
				}
				// Several users share the uid, or the owner is another user's:
				// the helper saw which process connected this very socket.
				if o, ok := s.ebpfView.owner(normalizeIP(c.Laddr.IP), c.Laddr.Port, normalizeIP(c.Raddr.IP), c.Raddr.Port); ok {
					if n, ok := s.ebpfName(o, nameFn, createdFn, priorLRU, nextLRU); ok {
						d.svcID = n + "@" + hostID
						d.svcName = n
						if id, ok := instanceid.ResolveForPID(o.pid, n, agentID); ok {
							d.svcID = id
							d.svcName = instanceid.ServiceName
						}
						out = append(out, d)
						continue
					}
				}
			}
			// Cannot name the dependent: do not fabricate a service.instance.
			// Counted, because the difference between "this host has no
			// outbound dependencies" and "this agent is not allowed to see
			// them" is the whole of #808, and it is invisible downstream.
			unattributable++
			continue
		}
		out = append(out, d)
	}
	return out, nextLRU, unattributable
}

// cachedName resolves a pid's name through the cross-scrape LRU. A hit requires
// the process start time to match the cached one (a recycled pid is re-resolved);
// when the start time cannot be read, it resolves without caching so a stale
// name can never be served. Empty names (kernel withholds the owner from an
// unprivileged agent) are cached too — re-asking every scrape would not help.
func cachedName(pid int32, nameFn func(int32) string, createdFn func(int32) (int64, bool), priorLRU, nextLRU map[int32]nameEntry) string {
	if e, ok := nextLRU[pid]; ok {
		return e.name // already resolved for a different socket in this scrape
	}
	created, ok := createdFn(pid)
	if !ok {
		return nameFn(pid) // cannot guard against pid reuse → do not cache
	}
	if e, ok := priorLRU[pid]; ok && e.createTime == created {
		nextLRU[pid] = e
		return e.name
	}
	name := nameFn(pid)
	nextLRU[pid] = nameEntry{createTime: created, name: name}
	return name
}

// buildObservation emits, for every peer endpoint that has reached the
// durability threshold, the dependent service.instance, the observable
// network.endpoint, and the depends_on edge between them. Each service.instance
// is also anchored to the host it runs on with a runs_on edge (the host comes
// from the foundation entity merged into the same cycle, so it is referenced,
// not re-emitted — mirroring hostsvc's listener runs_on); without it the minted
// dependents would float, unattached to the host they run on. Each
// service.instance and each endpoint is emitted once.
func buildObservation(streak map[peerKey]streakState, threshold int, hostID string) entity.Observation {
	obs := entity.Observation{}
	hostKey := map[string]any{idKeyHost: hostID}
	svcDone := map[string]bool{}
	epDone := map[string]bool{}
	for _, st := range streak {
		if st.hits < threshold {
			continue
		}
		d := st.dep
		svcKey := map[string]any{idKeyServiceInstanceID: d.svcID}
		if !svcDone[d.svcID] {
			svcDone[d.svcID] = true
			// The agent's own dependent is the foundation service.instance; the
			// foundation detector already emits that node and its runs_on, so
			// emitting them here would duplicate the node (#494). The depends_on
			// edge below still folds onto the foundation node (same identity,
			// merged in the same cycle).
			if !d.foundation {
				obs.Entities = append(obs.Entities, entity.Entity{
					Type: entityTypeServiceInstance, ID: svcKey,
					Attributes: map[string]any{attrServiceName: d.svcName},
				})
				obs.Relations = append(obs.Relations, entity.Relation{
					Type:     relRunsOn,
					FromType: entityTypeServiceInstance, FromID: svcKey,
					ToType: entityTypeHost, ToID: hostKey,
				})
			}
		}
		epID := endpointID(d.addr, d.port, hostID)
		epDedup := fmt.Sprintf("%v|%v:%s/%s", epID[idKeyHost], epID[idKeyServerAddress], d.port, transportTCP)
		if !epDone[epDedup] {
			epDone[epDedup] = true
			obs.Entities = append(obs.Entities, entity.Entity{
				Type: entityTypeNetworkEndpoint, ID: epID,
			})
		}
		obs.Relations = append(obs.Relations, entity.Relation{
			Type:     relDependsOn,
			FromType: entityTypeServiceInstance, FromID: svcKey,
			ToType: entityTypeNetworkEndpoint, ToID: epID,
		})
	}
	return obs
}

// endpointID is the identity of the network.endpoint a dependency targets.
// It comes from the consumer's own SDK, so the agent cannot drift from the
// contract: a host-scoped address (loopback, link-local unicast) gets host.id
// as a fourth key, otherwise host A's 127.0.0.1 or the shared 169.254.169.254
// metadata endpoint would collapse onto host B's (ADR 0032); every other
// address stays 3-key. The SDK canonicalises the literal on the way (RFC 5952,
// lowercased zone, IPv4-mapped unmapped).
func endpointID(addr, port, hostID string) map[string]any {
	epID := map[string]any{
		idKeyServerAddress:    addr,
		idKeyServerPort:       port,
		idKeyNetworkTransport: transportTCP,
	}
	if p, err := strconv.Atoi(port); err == nil {
		rel := emit.DependsOnLocalEndpoint(addr, p, transportTCP, hostID)
		epID = make(map[string]any, len(rel.TargetID))
		for k, v := range rel.TargetID {
			epID[k] = v
		}
	}
	return epID
}

// processName resolves a pid to its executable name, best-effort ("" when the
// kernel withholds it — e.g. a foreign process for an unprivileged agent).
func processName(pid int32) string {
	if pid <= 0 {
		return ""
	}
	p, err := process.NewProcess(pid)
	if err != nil {
		return ""
	}
	name, err := p.Name()
	if err != nil {
		return ""
	}
	return name
}

// processCreateTime reads a pid's start time (epoch ms), the LRU key that
// distinguishes a recycled pid from the original. ok=false when it cannot be
// read, signalling the caller to resolve the name without caching it.
func processCreateTime(pid int32) (int64, bool) {
	if pid <= 0 {
		return 0, false
	}
	p, err := process.NewProcess(pid)
	if err != nil {
		return 0, false
	}
	ct, err := p.CreateTime()
	if err != nil {
		return 0, false
	}
	return ct, true
}

// resolvablePeer reports whether a peer IP is worth a dependency edge.
// Loopback and link-local UNICAST are kept: they are emitted host-scoped
// (host.id joins the endpoint identity in buildObservation), so a dependency on
// a local service (127.0.0.1) or the cloud metadata endpoint (169.254.169.254)
// is real, non-collapsing topology. Only the unspecified address and multicast
// (incl. link-local multicast) are dropped as non-topology. netip parses an
// IPv6 zone (fe80::1%eth0), which net.ParseIP rejects.
func resolvablePeer(addr string) bool {
	a, err := netip.ParseAddr(addr)
	if err != nil {
		return false
	}
	a = a.Unmap()
	return !(a.IsUnspecified() || a.IsMulticast())
}
