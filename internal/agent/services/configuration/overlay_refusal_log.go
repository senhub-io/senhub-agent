package configuration

import "sync"

// refusalLog remembers the refusals of the last load, so a reload that changes nothing does not repeat them.
type refusalLog struct {
	mu       sync.Mutex
	reported map[string]string
}

func (l *refusalLog) last() map[string]string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.reported
}

func (l *refusalLog) replace(current map[string]string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.reported = current
}

func (t *overlayTarget) newRefusal(kind, name, reason string) bool {
	key := t.extension + "\x00" + elementKey(kind, name)
	if t.reported == nil {
		t.reported = make(map[string]string)
	}
	t.reported[key] = reason
	previous, ok := t.previous[key]
	return !ok || previous != reason
}
