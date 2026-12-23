package auto_update

import (
	"errors"
	"net/http"

	"github.com/ybbus/httpretry"
)

// errSettingChanged ends a check; it is not a failure of the update.
var errSettingChanged = errors.New(
	"the update setting the check started with is no longer in force",
)

// checkScope records a check's initial update setting and any retry to undo.
type checkScope struct {
	// directive is nil when the local file ruled.
	directive *Directive
	// undoRetry gives back a retry used by the check; nil when none.
	undoRetry func()
}

// settingChanged reads the setting where SetDirective and SetPaused write it.
// Setting a value again unchanged does not stop a check.
func (a *autoUpdate) settingChanged() error {
	if a.scope == nil {
		return nil
	}
	if a.stopRequested.Load() || Paused() ||
		!sameDirective(CurrentDirective(), a.scope.directive) {
		return errSettingChanged
	}
	return nil
}

// guardedTransport checks the update setting before each request.
type guardedTransport struct {
	next    http.RoundTripper
	changed func() error
}

func (t *guardedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := t.changed(); err != nil {
		return nil, err
	}
	return t.next.RoundTrip(req)
}

// registryClient returns a client whose requests test the check's setting.
func (a *autoUpdate) registryClient() *http.Client {
	if a.scope == nil {
		return a.httpClient
	}

	c := *a.httpClient
	changed := a.settingChanged
	if retry, ok := c.Transport.(*httpretry.RetryRoundtripper); ok {
		r := *retry
		r.Next = &guardedTransport{next: retry.Next, changed: changed}
		shouldRetry := retry.ShouldRetry
		r.ShouldRetry = func(statusCode int, err error) bool {
			if errors.Is(err, errSettingChanged) {
				return false
			}
			return shouldRetry != nil && shouldRetry(statusCode, err)
		}
		c.Transport = &r
		return &c
	}

	next := c.Transport
	if next == nil {
		next = http.DefaultTransport
	}
	c.Transport = &guardedTransport{next: next, changed: changed}
	return &c
}

// reportFailure records a failure unless the update setting changed.
func reportFailure(target string, err error) {
	if errors.Is(err, errSettingChanged) {
		return
	}
	setStatus(Status{
		State:  StateFailed,
		Target: target,
		Reason: failureReason(err),
	})
}

// outsideCheck returns a copy for a rollback that may run while a check is
// in progress. The copy has no scope, so no update setting stops the rollback.
func (a *autoUpdate) outsideCheck() *autoUpdate {
	return &autoUpdate{
		configSource:   a.configSource,
		logger:         a.logger,
		httpClient:     a.httpClient,
		dryRun:         a.dryRun,
		stateDir:       a.stateDir,
		targetPath:     a.targetPath,
		archiveBase:    a.archiveBase,
		launchRollback: a.launchRollback,
		readMsiVersion: a.readMsiVersion,
		extractMsi:     a.extractMsi,
	}
}
