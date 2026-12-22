package sensor

import (
	"context"
	"sync"
	"testing"
	"time"

	"senhub-agent.go/internal/agent/services/configuration"
	"senhub-agent.go/internal/agent/services/license"
)

type changingProvider struct {
	*MockConfigProvider
	mu        sync.Mutex
	current   configuration.ConfigurationData
	next      configuration.ConfigurationData
	changed   bool
	callbacks []func(string)
}

func (p *changingProvider) GetConfiguration() configuration.ConfigurationData {
	p.mu.Lock()
	current := p.current
	first := !p.changed
	if first {
		p.changed = true
		p.current = p.next
	}
	callbacks := append([]func(string){}, p.callbacks...)
	p.mu.Unlock()

	if first {
		for _, callback := range callbacks {
			go callback("configuration")
		}
	}
	return current
}

func (p *changingProvider) OnConfigChanged(callback func(string)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.callbacks = append(p.callbacks, callback)
}

func TestAChangeDuringTheFirstSyncIsApplied(t *testing.T) {
	key, _, _, s := testLicenseSetup(t)

	provider := &changingProvider{}
	provider.current = configuration.ConfigurationData{}
	provider.next.Agent.License = signTestToken(t, key, "", testLicenseClaims("enterprise", "j1", "subject"))
	s.configProvider = provider
	s.retryWake = make(chan struct{}, 1)

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	t.Cleanup(func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.stopped = true
		if s.licenceTimer != nil {
			s.licenceTimer.Stop()
		}
	})

	if err := s.Start(ctx); err != nil {
		t.Fatalf("Start failed: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if current, ok := license.Current(); ok && current.State == license.StateValid {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("configuration change during the first sync was not applied")
}
