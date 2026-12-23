// senhub-agent/internal/agent/services/configuration/localConfiguration_watcher.go
package configuration

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"github.com/fsnotify/fsnotify"

	"senhub-agent.go/internal/agent/services/agentstate"
)

// watchConfigFile monitors the directory holding the configuration file
// (agent.yaml and its license sidecars), AND the multi-file fragment
// directories (probes.d/, strategies.d/) for changes. Any event from
// either source triggers a reload; the loader re-merges fragments and
// the observers fire if the merged data changed.
//
// Events that come from inside the fragment directories carry the
// fragment file path in event.Name. We filter out dotfiles and
// `*.disabled` entries (the loader ignores them anyway) so a
// `mv 00-host.yaml 00-host.yaml.disabled` triggers exactly one
// useful reload rather than two noisy ones.
func (lc *LocalConfiguration) watchConfigFile() {
	defer lc.watcherWG.Done()
	lc.logger.Debug().Msg("Started configuration file watching goroutine")

	for {
		select {
		case <-lc.stopCh:
			lc.logger.Debug().Msg("Configuration file watching stopped (shutdown)")
			return

		case event, ok := <-lc.watcher.Events:
			if !ok {
				lc.logger.Debug().Msg("File watcher events channel closed")
				return
			}

			if shouldIgnoreEvent(event) {
				lc.logger.Debug().
					Str("event", event.String()).
					Msg("Configuration event ignored (dotfile / .disabled)")
				continue
			}

			// The directory of agent.yaml also holds backups, secrets
			// and unrelated files: drop their events without a log line.
			if !topLevelEventWanted(lc.configPath, event.Name) {
				continue
			}

			lc.logger.Debug().
				Str("event", event.String()).
				Msg("Configuration event received")

			isMainFile := event.Name == lc.configPath

			// Handle various file change events
			if event.Has(fsnotify.Write) || event.Has(fsnotify.Create) || event.Has(fsnotify.Chmod) {
				lc.logger.Info().
					Str("path", event.Name).
					Str("event_type", event.Op.String()).
					Bool("main_file", isMainFile).
					Msg("Configuration changed, reloading...")

				// Small delay to ensure file write is complete
				time.Sleep(200 * time.Millisecond)

				// For events on the MAIN file only: an editor that
				// deletes-then-recreates the file briefly produces a
				// missing-file state. Skip the reload: the directory watch
				// delivers the Create that follows.
				if isMainFile {
					if _, err := os.Stat(lc.configPath); os.IsNotExist(err) {
						lc.logger.Warn().Msg("Configuration file was deleted, skipping reload")
						continue
					}
				}

				lc.reloadAndReport()
			} else if event.Has(fsnotify.Remove) || event.Has(fsnotify.Rename) {
				if isMainFile {
					// The directory watch stays active, so a recreated
					// file arrives as a Create event on its own.
					lc.logger.Warn().
						Str("event_type", event.Op.String()).
						Msg("Configuration file removed or renamed; the configuration in force stays until it comes back")
				} else {
					// Fragment or license file removed or renamed. The
					// directory watch is still active; reload so the
					// operator sees the new effective configuration
					// immediately.
					lc.logger.Info().
						Str("path", event.Name).
						Str("event_type", event.Op.String()).
						Msg("Configuration file removed or renamed, reloading...")
					time.Sleep(200 * time.Millisecond)
					if err := lc.Reload(); err != nil {
						lc.logger.Error().Err(err).Msg("Failed to reload configuration after file removal")
					}
				}
			}

		case err, ok := <-lc.watcher.Errors:
			if !ok {
				lc.logger.Debug().Msg("File watcher errors channel closed")
				return
			}
			lc.logger.Warn().
				Err(err).
				Msg("Configuration file watcher error")
		}
	}
}

// shouldIgnoreEvent returns true for events the loader will not act
// on: dotfiles (e.g. an editor's `.swp`), `*.disabled` fragments, and
// non-YAML files. fsnotify on a directory fires for every entry —
// without this filter, an editor saving its swap file would trigger
// a reload-and-no-op cycle on every keystroke.
func shouldIgnoreEvent(event fsnotify.Event) bool {
	base := filepath.Base(event.Name)
	if strings.HasPrefix(base, ".") {
		return true
	}
	if strings.HasSuffix(base, ".disabled") {
		return true
	}
	// The main config file may be agent.yaml or agent-config.yaml or
	// any path the operator chose — we can't filter on extension at
	// the top level. But fragment files MUST be .yaml/.yml; anything
	// else dropped in probes.d/ or strategies.d/ would be ignored
	// by the loader. Filter them here so an editor's `~` backup
	// doesn't cause noise.
	dir := filepath.Base(filepath.Dir(event.Name))
	if dir == "probes.d" || dir == "strategies.d" {
		ext := strings.ToLower(filepath.Ext(base))
		if ext != ".yaml" && ext != ".yml" {
			return true
		}
	}
	return false
}

// Reload reads the configuration again and notifies the observers when
// it changed. On error the configuration in force is kept; an error is
// also returned when a reload is already running, instead of blocking.
func (lc *LocalConfiguration) Reload() error {
	_, err := lc.reloadConfiguration(false)
	return err
}

// Restore reloads changes an extension is putting back. Unlike Reload, it
// may return to a configuration without an output when an extension keeps
// the agent reachable.
func (lc *LocalConfiguration) Restore() error {
	_, err := lc.reloadConfiguration(true)
	return err
}

// reloadConfiguration reloads the configuration and notifies observers
func (lc *LocalConfiguration) reloadConfiguration(restoring bool) (nothingApplied bool, err error) {
	// The mutex is not re-entrant: an overlay asking for a reload from
	// inside a running one would deadlock on Lock, so a busy reload is
	// refused with an error instead.
	if !lc.reloadMu.TryLock() {
		return false, errors.New("a configuration reload is already in progress")
	}
	defer lc.reloadMu.Unlock()

	// Store previous configuration for comparison
	previousData := *lc.snapshot()

	// Load new configuration
	if err := lc.loadConfigurationFor(restoring); err != nil {
		return false, fmt.Errorf("failed to load configuration: %w", err)
	}
	currentData := *lc.snapshot()

	// Check if configuration actually changed
	if lc.hasConfigurationChanged(previousData, currentData) {
		lc.logger.Info().
			Any("old_storage", SanitizeStorageForLog(previousData.Storage)).
			Any("new_storage", SanitizeStorageForLog(currentData.Storage)).
			Any("old_probes", SanitizeProbesForLog(previousData.Probes)).
			Any("new_probes", SanitizeProbesForLog(currentData.Probes)).
			Msg("Configuration changes detected, notifying observers")

		// Notify all observers about the configuration change
		lc.eventNotifier.NotifyObservers("Configuration file changed")
		return false, nil
	}

	if lc.agentKeyHeld.Load() {
		lc.logger.Info().Msg("No other configuration change to apply")
		return true, nil
	}

	lc.logger.Info().Msg("Configuration file changed but content is identical")
	return false, nil
}

// reloadAndReport reloads the configuration after a file event and reports success only when
// something from the file is in force. A reload limited to holding back a changed agent key is
// not a success.
func (lc *LocalConfiguration) reloadAndReport() {
	nothingApplied, err := lc.reloadConfiguration(false)
	if err != nil {
		lc.logger.Error().
			Err(err).
			Msg("Failed to reload configuration")
		return
	}
	if nothingApplied {
		return
	}

	lc.logger.Info().Msg("Configuration reloaded successfully")
	agentstate.RecordEvent(agentstate.EventInfo, agentstate.EventKindConfig, "reload", "configuration reloaded from disk")
}

// hasConfigurationChanged compares two configurations for differences
func (lc *LocalConfiguration) hasConfigurationChanged(old, new LocalConfigurationData) bool {
	// Use reflect.DeepEqual for comprehensive comparison
	// This detects ALL changes including:
	// - Added/removed probes or storage
	// - Modified parameters (interval, url, etc.)
	// - Modified probe types
	// - Modified storage configuration
	// - Cache configuration changes

	if !reflect.DeepEqual(old.Storage, new.Storage) {
		lc.logger.Debug().Msg("Storage configuration changed")
		return true
	}

	if !reflect.DeepEqual(old.Probes, new.Probes) {
		lc.logger.Debug().Msg("Probes configuration changed")
		return true
	}

	if !reflect.DeepEqual(old.Cache, new.Cache) {
		lc.logger.Debug().Msg("Cache configuration changed")
		return true
	}

	if !reflect.DeepEqual(old.Logs, new.Logs) {
		lc.logger.Debug().Msg("Logs configuration changed")
		return true
	}

	if !reflect.DeepEqual(old.Governance, new.Governance) {
		lc.logger.Debug().Msg("Governance configuration changed")
		return true
	}

	if !reflect.DeepEqual(old.Entities, new.Entities) {
		lc.logger.Debug().Msg("Entities configuration changed")
		return true
	}

	if !reflect.DeepEqual(old.Extensions, new.Extensions) {
		lc.logger.Debug().Msg("Extension configuration changed")
		return true
	}

	// A licence or revocation list received at runtime must reach the
	// sensor without a restart.
	if old.Agent.License != new.Agent.License || old.Agent.LicenseRevocations != new.Agent.LicenseRevocations {
		lc.logger.Debug().Msg("Licence or revocation list changed")
		return true
	}

	if !reflect.DeepEqual(old.Agent.GlobalTags, new.Agent.GlobalTags) {
		lc.logger.Debug().Msg("Global tags changed")
		return true
	}

	// The auto-update service checks on notification: without it a new
	// target version or a disable waits for the next periodic tick.
	if !reflect.DeepEqual(old.AutoUpdate, new.AutoUpdate) {
		lc.logger.Debug().Msg("Auto-update configuration changed")
		return true
	}

	return false
}

// topLevelEventWanted filters events from the directory holding
// agent.yaml: only the config file itself and the two license sidecars
// matter there. Events from other directories (probes.d/,
// strategies.d/) pass through and are left to shouldIgnoreEvent.
func topLevelEventWanted(configPath, name string) bool {
	if filepath.Dir(name) != filepath.Dir(configPath) {
		return true
	}
	base := filepath.Base(name)
	return base == filepath.Base(configPath) ||
		base == licenseSidecarName ||
		base == revocationsSidecarName
}
