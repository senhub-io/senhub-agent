package agentstate

import (
	"sync"
	"time"
)

// QueueReader reports how many items an output keeps in its on-disk queue
// and when the oldest of them was queued (zero time when none).
type QueueReader func() (items int, oldest time.Time)

// QueueScanner reads, from the files alone, the on-disk queue an output of
// one type would replay with these parameters. ok is false when the output
// keeps no disk queue with these parameters.
type QueueScanner func(params map[string]any) (items int, oldest time.Time, ok bool)

var (
	outputQueuesMu     sync.Mutex
	outputQueueReaders map[string]struct {
		owner any
		read  QueueReader
	}
	outputQueueScanners map[string]QueueScanner
)

func SetOutputQueueReader(name string, owner any, read QueueReader) {
	outputQueuesMu.Lock()
	defer outputQueuesMu.Unlock()

	if outputQueueReaders == nil {
		outputQueueReaders = make(map[string]struct {
			owner any
			read  QueueReader
		})
	}
	outputQueueReaders[name] = struct {
		owner any
		read  QueueReader
	}{owner: owner, read: read}
}

// ClearOutputQueueReader prevents a replaced instance from removing its successor's reader.
func ClearOutputQueueReader(name string, owner any) {
	outputQueuesMu.Lock()
	defer outputQueuesMu.Unlock()

	entry, ok := outputQueueReaders[name]
	if ok && entry.owner == owner {
		delete(outputQueueReaders, name)
	}
}

func OutputQueue(name string) (items int, oldest time.Time, ok bool) {
	outputQueuesMu.Lock()
	entry, ok := outputQueueReaders[name]
	outputQueuesMu.Unlock()

	if !ok || entry.read == nil {
		return 0, time.Time{}, false
	}

	// Running output code outside the lock permits callbacks into this package.
	items, oldest = entry.read()
	return items, oldest, true
}

func RegisterQueueScanner(outputType string, scan QueueScanner) {
	outputQueuesMu.Lock()
	defer outputQueuesMu.Unlock()

	if outputQueueScanners == nil {
		outputQueueScanners = make(map[string]QueueScanner)
	}
	outputQueueScanners[outputType] = scan
}

func ScanOutputQueue(outputType string, params map[string]any) (items int, oldest time.Time, ok bool) {
	outputQueuesMu.Lock()
	scan := outputQueueScanners[outputType]
	outputQueuesMu.Unlock()

	if scan == nil {
		return 0, time.Time{}, false
	}
	return scan(params)
}

func ResetOutputQueuesForTest() {
	outputQueuesMu.Lock()
	defer outputQueuesMu.Unlock()

	outputQueueReaders = nil
	outputQueueScanners = nil
}
