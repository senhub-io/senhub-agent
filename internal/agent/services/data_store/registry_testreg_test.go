package data_store

import (
	"senhub-agent.go/internal/agent/services/configuration"
	"senhub-agent.go/internal/agent/services/data_store/strategies/http"
	"senhub-agent.go/internal/agent/services/data_store/strategies/otlp"
	"senhub-agent.go/internal/agent/services/data_store/strategies/prtg"
)

// The strategies register themselves from `strategyreg`, which imports
// this package — so a test living IN this package cannot import it back.
// The registrations are repeated here instead, deliberately identical, so
// the hub's tests exercise the real strategies rather than fakes.
//
// A strategy added to strategyreg and forgotten here shows up as a test
// that cannot build its own configuration, which is a loud failure; the
// shipped set is pinned by strategyreg's own test.
func init() {
	RegisterStrategy("prtg", func(params configuration.StorageConfigParams, deps StrategyDeps) (SyncStrategy, error) {
		return prtg.NewSyncStrategyPrtg(deps.AgentConfig, params, deps.Logger, deps.Registry), nil
	})
	RegisterStrategy("http", func(params configuration.StorageConfigParams, deps StrategyDeps) (SyncStrategy, error) {
		return http.NewHTTPSyncStrategy(deps.AgentConfig, params, deps.Logger).(SyncStrategy), nil
	})
	RegisterStrategy("otlp", func(params configuration.StorageConfigParams, deps StrategyDeps) (SyncStrategy, error) {
		return otlp.NewOTLPSyncStrategy(deps.AgentConfig, params, deps.Logger).(SyncStrategy), nil
	})
}
