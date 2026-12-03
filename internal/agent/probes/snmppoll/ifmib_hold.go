package snmppoll

// ifTableHoldMinRows is the smallest previous table a sudden drop is
// judged on: below it, losing half the rows is a couple of ports.
const ifTableHoldMinRows = 4

// ifTableCollapsed reports whether a read of the interface table looks
// incomplete next to the previous sweep: the walk failed, or it returned
// less than half the rows the previous sweep held.
func ifTableCollapsed(prevRows, rows int, walkErr error) bool {
	if prevRows < ifTableHoldMinRows {
		return false
	}
	if walkErr != nil {
		return true
	}
	return rows*2 < prevRows
}
