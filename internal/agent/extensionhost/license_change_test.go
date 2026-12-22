package extensionhost

import (
	"testing"
	"time"

	"senhub-agent.go/internal/agent/services/exporthook"
	"senhub-agent.go/internal/agent/services/license"
)

// Force the configuration observer to run before licence publication: that
// order previously hid the new licence from the extension.
func TestAnExtensionSeesTheNewLicenceWhateverTheOrder(t *testing.T) {
	t.Cleanup(func() {
		license.ResetCurrentForTest()
		exporthook.SetAuthorizer(nil)
	})

	exporthook.SetAuthorizer(func(string) bool { return false })

	cfg := &fakeConfig{}
	h := &host{deps: Deps{Logger: nopLogger(), Config: cfg}}
	authorized := make(chan bool, 1)
	h.OnConfigChange(func() {
		authorized <- h.Authorized("opamp")
	})

	for _, callback := range cfg.callbacks {
		callback("")
	}

	select {
	case got := <-authorized:
		if got {
			t.Fatal("expected the extension to see authorized false before licence publication, got true")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("expected the extension configuration callback to report authorized false")
	}

	exporthook.SetAuthorizer(func(string) bool { return true })
	license.Publish(license.InForce{State: license.StateValid})

	select {
	case got := <-authorized:
		if !got {
			t.Fatal("expected the extension to see authorized true after licence publication, got false")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("expected the extension to be notified of authorized true within 5 seconds")
	}
}
