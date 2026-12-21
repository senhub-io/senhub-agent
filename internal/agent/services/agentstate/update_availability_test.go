package agentstate

import "testing"

func TestUpdateAvailability(t *testing.T) {
	ResetUpdateAvailabilityForTest()
	t.Cleanup(ResetUpdateAvailabilityForTest)

	if _, _, known := GetUpdateAvailability(); known {
		t.Fatal("availability known before any SetUpdateAvailability call")
	}

	SetUpdateAvailability("1.1.0", true)
	offered, newer, known := GetUpdateAvailability()
	if !known || offered != "1.1.0" || !newer {
		t.Fatalf("GetUpdateAvailability = (%q, %v, %v), want (\"1.1.0\", true, true)", offered, newer, known)
	}

	SetUpdateAvailability("1.2.0", false)
	offered, newer, known = GetUpdateAvailability()
	if !known || offered != "1.2.0" || newer {
		t.Fatalf("GetUpdateAvailability = (%q, %v, %v), want (\"1.2.0\", false, true)", offered, newer, known)
	}

	SetUpdateAvailability("", true)
	offered, newer, known = GetUpdateAvailability()
	if !known || offered != "1.2.0" || newer {
		t.Fatalf("empty offered version changed state: (%q, %v, %v)", offered, newer, known)
	}

	ResetUpdateAvailabilityForTest()
	if _, _, known = GetUpdateAvailability(); known {
		t.Fatal("availability still known after reset")
	}
}
