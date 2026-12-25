package discover

import (
	"fmt"
	"net"
	"strings"
	"unicode"

	gnet "github.com/shirou/gopsutil/v3/net"
	"github.com/shirou/gopsutil/v3/process"
)

// rawConn is one socket as read from the OS, reduced to what we map from.
type rawConn struct {
	Status string
	IP     string
	Port   uint32
	Pid    int32
}

// listenersFromRaw maps raw sockets to Listeners: it keeps only LISTEN sockets,
// collapses the several sockets a service may open on one port into one entry,
// and resolves the process name through nameFn (which reports ok=false when the
// process is not visible). Pure: no I/O.
//
// A port is reported local-only only when EVERY socket on it is a loopback
// bind: a service that also listens on a routable address is exposed, whatever
// order the sockets are enumerated in, and the entry must then describe the
// exposed socket — never hide the exposure behind a loopback one seen first.
func listenersFromRaw(conns []rawConn, nameFn func(pid int32) (name string, ok bool)) []Listener {
	byPort := make(map[uint32]*Listener)
	var order []uint32
	for _, c := range conns {
		if c.Status != "LISTEN" {
			continue
		}
		loop := isLoopback(c.IP)
		cur, ok := byPort[c.Port]
		if !ok {
			l := buildListener(c, nameFn)
			byPort[c.Port] = &l
			order = append(order, c.Port)
			continue
		}
		// Another socket on a port already seen. The port stays local-only only
		// if this bind is also loopback; and the first exposed bind we meet takes
		// over the displayed facts from a loopback bind seen earlier.
		wasLocal := cur.LocalOnly
		cur.LocalOnly = cur.LocalOnly && loop
		if wasLocal && !loop {
			exposed := buildListener(c, nameFn)
			exposed.LocalOnly = cur.LocalOnly
			*cur = exposed
		}
	}
	out := make([]Listener, 0, len(order))
	for _, p := range order {
		out = append(out, *byPort[p])
	}
	return out
}

// buildListener builds one Listener from a raw socket, resolving and sanitizing
// the owning process. An unprivileged agent cannot see the owner of a foreign
// process; that must surface as "unknown" downstream, never be hidden.
func buildListener(c rawConn, nameFn func(pid int32) (name string, ok bool)) Listener {
	l := Listener{
		ListenAddress: sanitizeField(c.IP),
		Port:          c.Port,
		Transport:     "tcp",
		LocalOnly:     isLoopback(c.IP),
	}
	if name, ok := nameFn(c.Pid); ok && name != "" {
		l.Program = sanitizeField(name)
		l.ProcessVisible = true
	}
	return l
}

// ReadListeners reads the host's listening TCP sockets.
// UDP is out of scope for now; only TCP listeners are returned.
func ReadListeners() ([]Listener, error) {
	stats, err := gnet.Connections("tcp")
	if err != nil {
		return nil, fmt.Errorf("reading tcp connections: %w", err)
	}
	raw := make([]rawConn, 0, len(stats))
	for _, s := range stats {
		raw = append(raw, rawConn{
			Status: s.Status,
			IP:     s.Laddr.IP,
			Port:   s.Laddr.Port,
			Pid:    s.Pid,
		})
	}
	return listenersFromRaw(raw, processName), nil
}

// isLoopback reports whether a bind address is a loopback address, i.e. the
// socket is reachable only from this host. A wildcard bind parses to a
// non-loopback address and so is not local-only.
func isLoopback(addr string) bool {
	ip := net.ParseIP(addr)
	return ip != nil && ip.IsLoopback()
}

// sanitizeField makes an OS-sourced string safe to show in a terminal. A
// process can name itself with control or escape sequences (CWE-150); rendered
// raw in the table they could erase lines or spoof output. Non-printable runes
// become '?', and the value is capped so one socket cannot flood the display.
func sanitizeField(s string) string {
	const max = 64
	var b strings.Builder
	n := 0
	for _, r := range s {
		if n >= max {
			b.WriteString("…")
			break
		}
		if unicode.IsPrint(r) {
			b.WriteRune(r)
		} else {
			b.WriteRune('?')
		}
		n++
	}
	return b.String()
}

func processName(pid int32) (string, bool) {
	if pid <= 0 {
		return "", false
	}
	p, err := process.NewProcess(pid)
	if err != nil {
		return "", false
	}
	name, err := p.Name()
	if err != nil || name == "" {
		return "", false
	}
	return name, true
}
