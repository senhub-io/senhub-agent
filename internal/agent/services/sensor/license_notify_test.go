package sensor

import (
	"context"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"senhub-agent.go/internal/agent/services/exporthook"
	"senhub-agent.go/internal/agent/services/license"
)

func TestLicenceChangeIsAnnouncedOnceInForce(t *testing.T) {
	type changeContext struct {
		setLicense      func(string)
		setRevocations  func(string)
		licenseToken    func(string, string, []string) string
		revocationToken func(string) string
	}
	type announcement struct {
		state      license.State
		authorized bool
	}

	tests := []struct {
		name           string
		before         func(jwt.MapClaims)
		noLicense      bool
		change         func(*changeContext)
		wantState      license.State
		wantAuthorized bool
	}{
		{
			name: "withdrawn",
			change: func(c *changeContext) {
				c.setLicense("")
			},
			wantState: license.StateNone,
		},
		{
			name:      "restored",
			noLicense: true,
			change: func(c *changeContext) {
				c.setLicense(c.licenseToken("enterprise", "j1", []string{"*"}))
			},
			wantState:      license.StateValid,
			wantAuthorized: true,
		},
		{
			name: "replaced by another tier",
			change: func(c *changeContext) {
				c.setLicense(c.licenseToken("pro", "j2", []string{"veeam"}))
			},
			wantState: license.StateValid,
		},
		{
			name: "revoked",
			change: func(c *changeContext) {
				c.setRevocations(c.revocationToken("j1"))
			},
			wantState: license.StateRevoked,
		},
		{
			name: "expires into its grace period while running",
			before: func(claims jwt.MapClaims) {
				claims["exp"] = time.Now().Add(2 * time.Second).Unix()
			},
			wantState:      license.StateGrace,
			wantAuthorized: true,
		},
		{
			name: "grace period ends while running",
			before: func(claims jwt.MapClaims) {
				claims["exp"] = time.Now().Add(-7*24*time.Hour + 2*time.Second).Unix()
			},
			wantState: license.StateExpired,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			key, _, provider, s := testLicenseSetup(t)

			runCtx, cancel := context.WithCancel(context.Background())
			s.runCtx = runCtx
			t.Cleanup(cancel)
			t.Cleanup(func() {
				s.mu.Lock()
				s.stopped = true
				if s.licenceTimer != nil {
					s.licenceTimer.Stop()
				}
				s.mu.Unlock()
			})
			t.Cleanup(func() {
				exporthook.SetAuthorizer(nil)
			})

			provider.config.Agent.License = ""
			provider.config.Agent.LicenseRevocations = ""

			claims := testLicenseClaims("enterprise", "j1", "subject")
			claims["authorized_probes"] = []string{"*"}
			if tc.before != nil {
				tc.before(claims)
			}
			if !tc.noLicense {
				provider.config.Agent.License = signTestToken(t, key, "", claims)
			}

			changes := &changeContext{
				setLicense: func(value string) {
					provider.config.Agent.License = value
				},
				setRevocations: func(value string) {
					provider.config.Agent.LicenseRevocations = value
				},
				licenseToken: func(tier, jti string, probes []string) string {
					claims := testLicenseClaims(tier, jti, "subject")
					claims["authorized_probes"] = probes
					return signTestToken(t, key, "", claims)
				},
				revocationToken: func(jti string) string {
					claims := testRevocationClaims(1, []string{jti})
					return signTestToken(t, key, license.RevocationsHeaderType, claims)
				},
			}

			sync := func() {
				t.Helper()
				if err := s.SyncConfiguration(); err != nil {
					t.Errorf("SyncConfiguration: %v", err)
				}
			}

			sync()

			announcements := make(chan announcement, 10)
			license.OnChange(func() {
				sync()
				inForce, _ := license.Current()
				announcements <- announcement{
					state:      inForce.State,
					authorized: exporthook.Authorized("opamp"),
				}
			})

			if tc.change != nil {
				tc.change(changes)
				sync()
			}

			var got announcement
			select {
			case got = <-announcements:
			case <-time.After(10 * time.Second):
				t.Fatalf("expected one announcement with state %v and authorized %v, got none", tc.wantState, tc.wantAuthorized)
			}
			if got.state != tc.wantState || got.authorized != tc.wantAuthorized {
				t.Fatalf("expected state %v and authorized %v, got state %v and authorized %v", tc.wantState, tc.wantAuthorized, got.state, got.authorized)
			}

			select {
			case second := <-announcements:
				t.Fatalf("expected no second announcement, got state %v and authorized %v", second.state, second.authorized)
			case <-time.After(200 * time.Millisecond):
			}
		})
	}
}
