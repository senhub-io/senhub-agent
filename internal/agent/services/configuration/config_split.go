package configuration

// Monolithic → multi-file harmonisation. Converts a legacy single
// agent-config.yaml (top-level `probes:` + `storage:`) into the
// 0.2.x+ layout: agent.yaml (globals) + probes.d/ + strategies.d/.
//
// This lives in the configuration domain — not the CLI layer — so the
// boot-time seal can force every install onto one layout before
// sealing secrets, and the `agent config migrate` CLI is a thin
// wrapper over the same engine.

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"time"

	"gopkg.in/yaml.v2"

	"senhub-agent.go/internal/agent/services/logger"
)

// MigrateResult summarises what MigrateToMultiFile did.
// AlreadyMultiFile is true when no migration was needed (idempotent
// no-op). BackupPath is set when the migration touched disk — it
// points at the timestamped copy of the source file. StrategyCount
// counts the files written under strategies.d/, ProbeCount those
// written under probes.d/.
type MigrateResult struct {
	AlreadyMultiFile bool
	BackupPath       string
	StrategyCount    int
	ProbeCount       int
	WroteProbes      bool
}

// MigrateToMultiFile converts a monolithic configuration into the
// multi-file layout. It is the testable engine behind both the
// `agent config migrate` CLI and the boot-time harmonisation step.
//
// Steps:
//  1. Read configPath; refuse if missing.
//  2. If the file is already multi-file (no top-level probes/storage),
//     report AlreadyMultiFile and return — idempotent no-op.
//  3. Snapshot the merged view via LoadFromDisk (for the post-write
//     equality check).
//  4. Backup the source to <configPath>.pre-multi-file.<ts>.
//  5. Rewrite configPath as agent.yaml (globals only).
//  6. Write one probes.d/NN-<name>.yaml per probe, in source order.
//  7. Write one strategies.d/NN-<name>.yaml per strategy, in order.
//  8. Verify the new layout loads to the same merged data as the
//     snapshot; on mismatch, restore the backup and return an error.
//
// Source-file comments are not carried into the fragments — they live
// in the backup. Fragments get their own header comments.
func MigrateToMultiFile(configPath string, log *logger.ModuleLogger) (result MigrateResult, migrateErr error) {
	if configPath == "" {
		return result, fmt.Errorf("no config path provided")
	}

	raw, err := os.ReadFile(configPath) // #nosec G304 - operator-provided config path
	if err != nil {
		return result, fmt.Errorf("cannot read %s: %w", configPath, err)
	}

	if !HasMonolithicMarkers(raw) {
		result.AlreadyMultiFile = true
		return result, nil
	}

	// The legacy loader ignores probes.d/ and strategies.d/, but the
	// equality check below loads them. A fragment an operator wrote there
	// would make the migrated agent start what it ignores today, so it is
	// refused before anything is written. Fragments a failed migration
	// left behind are removed: they made every later attempt fail the
	// same check, and each attempt left one more backup (#974).
	fragmentsDir := filepath.Dir(configPath)
	owned, defaults, userFragments := fragmentsBeside(fragmentsDir)
	if len(userFragments) > 0 {
		return result, &FragmentsBesideMonolithicError{ConfigPath: configPath, Fragments: userFragments}
	}
	// The files `install` creates are ignored in legacy mode and hold
	// nothing of the operator's: they are set aside, not a reason to
	// refuse. A migration that does not complete puts them back.
	var movedAside [][2]string
	defer func() {
		if migrateErr == nil {
			return
		}
		if err := restoreMovedAside(movedAside); err != nil {
			migrateErr = errors.Join(migrateErr, fmt.Errorf("rollback incomplete: %w", err))
		}
	}()
	for _, p := range defaults {
		aside := p + installDefaultSuffix
		if _, err := os.Stat(aside); err == nil {
			aside = p + "." + time.Now().Format("20060102-150405") + installDefaultSuffix
		}
		if err := os.Rename(p, aside); err != nil {
			return result, fmt.Errorf("setting aside %s, created by install: %w", p, err)
		}
		movedAside = append(movedAside, [2]string{p, aside})
	}
	for _, p := range owned {
		if err := os.Remove(p); err != nil {
			return result, fmt.Errorf("removing %s, left by an earlier migration attempt: %w", p, err)
		}
	}

	// Snapshot the merged view BEFORE we touch anything. The legacy-layout
	// warning is withheld: the split about to run is the migration it asks
	// the operator to do.
	before, err := LoadFromDisk(configPath, nil)
	if err != nil {
		return result, fmt.Errorf("failed to load current configuration: %w", err)
	}

	timestamp := time.Now().Format("20060102-150405")
	backupPath := configPath + ".pre-multi-file." + timestamp
	if err := os.WriteFile(backupPath, raw, 0600); err != nil {
		return result, fmt.Errorf("failed to write backup at %s: %w", backupPath, err)
	}
	result.BackupPath = backupPath

	// Parse the source as a free-form map.
	var srcMap map[string]interface{}
	if err := yaml.Unmarshal(raw, &srcMap); err != nil {
		abandonSplit(configPath, backupPath, log)
		return result, fmt.Errorf("parse source: %w", err)
	}

	probesRaw := srcMap["probes"]
	storageRaw := srcMap["storage"]
	delete(srcMap, "probes")
	delete(srcMap, "storage")

	// New agent.yaml (globals only).
	globalsYAML, err := yaml.Marshal(srcMap)
	if err != nil {
		abandonSplit(configPath, backupPath, log)
		return result, fmt.Errorf("marshal globals: %w", err)
	}
	agentYAML := append([]byte("# SenHub Agent — globals (migrated to multi-file layout on "+timestamp+")\n"+
		"# Probes live in probes.d/ ; storage strategies in strategies.d/.\n"+
		"# Original monolithic file kept as "+filepath.Base(backupPath)+".\n\n"), globalsYAML...)
	if err := atomicWriteFile(configPath, agentYAML, 0600); err != nil {
		abandonSplit(configPath, backupPath, log)
		return result, fmt.Errorf("write agent.yaml: %w", err)
	}

	configDir := filepath.Dir(configPath)
	probesDir := filepath.Join(configDir, "probes.d")
	strategiesDir := filepath.Join(configDir, "strategies.d")
	if err := os.MkdirAll(probesDir, 0750); err != nil {
		abandonSplit(configPath, backupPath, log)
		return result, fmt.Errorf("mkdir %s: %w", probesDir, err)
	}
	if err := os.MkdirAll(strategiesDir, 0750); err != nil {
		abandonSplit(configPath, backupPath, log)
		return result, fmt.Errorf("mkdir %s: %w", strategiesDir, err)
	}

	// probes.d/NN-<name>.yaml — one file per probe.
	if probesRaw != nil {
		count, err := splitProbes(probesRaw, probesDir, timestamp)
		if err != nil {
			abandonSplit(configPath, backupPath, log)
			return result, err
		}
		result.ProbeCount = count
		result.WroteProbes = count > 0
	}

	// strategies.d/NN-<name>.yaml — one file per strategy.
	count, err := splitStrategies(storageRaw, strategiesDir, timestamp)
	if err != nil {
		abandonSplit(configPath, backupPath, log)
		return result, err
	}
	result.StrategyCount = count

	// Equality check.
	after, err := LoadFromDisk(configPath, log)
	if err != nil {
		abandonSplit(configPath, backupPath, log)
		return result, fmt.Errorf("post-write load failed: %w", err)
	}
	if !reflect.DeepEqual(before, after) {
		abandonSplit(configPath, backupPath, log)
		return result, fmt.Errorf("post-write data drifted from pre-write snapshot — backup restored")
	}

	return result, nil
}

// HasMonolithicMarkers detects a top-level `probes:` or `storage:`
// block — the signal that the file is still in the legacy monolithic
// layout. We unmarshal into a tiny shape rather than scanning bytes so
// YAML edge cases (comments, multi-line literals) don't confuse the
// detection.
func HasMonolithicMarkers(raw []byte) bool {
	var probe struct {
		Probes  []interface{} `yaml:"probes"`
		Storage []interface{} `yaml:"storage"`
	}
	if err := yaml.Unmarshal(raw, &probe); err != nil {
		// If we cannot parse, assume monolithic so the migrate path
		// surfaces the parse error rather than silently exiting "ok".
		return true
	}
	return probe.Probes != nil || probe.Storage != nil
}

// splitProbes writes each entry of a yaml.v2 free-form `probes:` list as
// its own one-element array fragment, probes.d/NN-<name>.yaml. NN is a
// fixed-width counter starting at 10 (below it stay the 00-host, 05-services
// and 06-swarm defaults) so the alphabetical load order is the source
// order. Each block is marshalled as the whole-list marshal did, so params,
// governance and ${secret:...} references are unchanged.
func splitProbes(probesRaw interface{}, probesDir, timestamp string) (int, error) {
	list, ok := probesRaw.([]interface{})
	if !ok {
		return 0, fmt.Errorf("source `probes:` block is not a list (%T)", probesRaw)
	}
	first, width := 10, 2
	for first+len(list) > pow10(width) {
		first, width = pow10(width), width+1
	}
	for i, entry := range list {
		name := probeEntryName(entry)
		body, err := yaml.Marshal([]interface{}{entry})
		if err != nil {
			return i, fmt.Errorf("marshal probe %d (%s): %w", i, name, err)
		}
		header := "# Probe " + safeFilenameComponent(name) + " migrated from monolithic config on " + timestamp + ".\n" +
			"# Add new probes by creating additional files in this directory\n" +
			"# (e.g. 60-mydb.yaml). Files load alphabetically.\n\n"
		path := filepath.Join(probesDir, fmt.Sprintf("%0*d-%s.yaml", width, first+i, safeFilenameComponent(name)))
		if err := atomicWriteFile(path, append([]byte(header), body...), 0600); err != nil {
			return i, fmt.Errorf("write %s: %w", path, err)
		}
	}
	return len(list), nil
}

func pow10(n int) int {
	v := 1
	for ; n > 0; n-- {
		v *= 10
	}
	return v
}

// probeEntryName reads the name of a free-form probe block, "probe" when
// it has none.
func probeEntryName(entry interface{}) string {
	switch m := entry.(type) {
	case map[interface{}]interface{}:
		if n, ok := m["name"].(string); ok && n != "" {
			return n
		}
	case map[string]interface{}:
		if n, ok := m["name"].(string); ok && n != "" {
			return n
		}
	}
	return "probe"
}

// splitStrategies turns a yaml.v2 free-form `storage:` value into
// per-strategy files under strategiesDir. yaml.v2 unmarshals a
// list-of-maps as []interface{} of map[interface{}]interface{}; we
// coerce each entry into a {Name, Params} pair and emit one file per
// strategy, named NN-<name>.yaml where NN preserves source order.
func splitStrategies(storageRaw interface{}, strategiesDir, timestamp string) (int, error) {
	if storageRaw == nil {
		return 0, nil
	}
	list, ok := storageRaw.([]interface{})
	if !ok {
		return 0, fmt.Errorf("source `storage:` block is not a list (%T)", storageRaw)
	}

	type entry struct {
		name   string
		params map[string]interface{}
	}
	var entries []entry
	for i, raw := range list {
		m, ok := raw.(map[interface{}]interface{})
		if !ok {
			// yaml.v3 returns map[string]interface{} — accept both.
			if mss, ok2 := raw.(map[string]interface{}); ok2 {
				m = make(map[interface{}]interface{}, len(mss))
				for k, v := range mss {
					m[k] = v
				}
			} else {
				return 0, fmt.Errorf("strategy #%d is not a map (%T)", i, raw)
			}
		}
		nameVal, hasName := m["name"]
		if !hasName {
			return 0, fmt.Errorf("strategy #%d has no `name` field", i)
		}
		name, ok := nameVal.(string)
		if !ok {
			return 0, fmt.Errorf("strategy #%d name is not a string (%T)", i, nameVal)
		}
		paramsRaw := m["params"]
		params, _ := coerceMap(paramsRaw)
		entries = append(entries, entry{name: name, params: params})
	}

	// Dedup: two storage entries with the same name. The loader
	// tolerates the same name across files, picking the later one; we
	// keep the LAST occurrence to match that "later wins" semantics.
	finalByName := map[string]entry{}
	order := []string{}
	for _, e := range entries {
		if _, seen := finalByName[e.name]; !seen {
			order = append(order, e.name)
		}
		finalByName[e.name] = e
	}

	for i, name := range order {
		e := finalByName[name]
		prefix := fmt.Sprintf("%02d", (i+1)*10)
		filename := prefix + "-" + safeFilenameComponent(name) + ".yaml"
		path := filepath.Join(strategiesDir, filename)

		single := map[string]interface{}{name: e.params}
		body, err := yaml.Marshal(single)
		if err != nil {
			return 0, fmt.Errorf("marshal strategy %q: %w", name, err)
		}
		header := []byte("# Strategy '" + name + "' migrated from monolithic config on " + timestamp + ".\n" +
			"# This file MUST have exactly one top-level key — the strategy name.\n\n")
		if err := atomicWriteFile(path, append(header, body...), 0600); err != nil {
			return 0, fmt.Errorf("write %s: %w", path, err)
		}
	}
	return len(order), nil
}

// coerceMap normalises yaml.v2's map[interface{}]interface{} into the
// map[string]interface{} the rest of the agent expects.
func coerceMap(raw interface{}) (map[string]interface{}, bool) {
	if raw == nil {
		return nil, false
	}
	if m, ok := raw.(map[string]interface{}); ok {
		return m, true
	}
	mi, ok := raw.(map[interface{}]interface{})
	if !ok {
		return nil, false
	}
	out := make(map[string]interface{}, len(mi))
	for k, v := range mi {
		ks, _ := k.(string)
		if ks == "" {
			continue
		}
		out[ks] = v
	}
	return out, true
}

// safeFilenameComponent reduces a strategy name to characters safe for
// a filename. The loader matches strategies by their top-level YAML
// key, not the filename, so the filename is cosmetic — we still
// sanitise to avoid OS quirks.
func safeFilenameComponent(name string) string {
	var b strings.Builder
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z',
			r >= 'A' && r <= 'Z',
			r >= '0' && r <= '9',
			r == '-' || r == '_':
			b.WriteRune(r)
		default:
			b.WriteRune('-')
		}
	}
	s := b.String()
	if s == "" {
		return "strategy"
	}
	return s
}

// restoreSplitBackup tries to put the original monolithic file back at
// configPath if anything went wrong mid-migration. Best-effort: it
// logs failures through the module logger when one is supplied, else
// falls back to stderr so the operator running the CLI still sees it.
func restoreSplitBackup(configPath, backupPath string, log *logger.ModuleLogger) bool {
	data, err := os.ReadFile(backupPath) // #nosec G304 - path generated above
	if err != nil {
		warnRestore(log, fmt.Sprintf("backup restore failed (cannot read %s): %v", backupPath, err))
		return false
	}
	if err := atomicWriteFile(configPath, data, 0600); err != nil {
		warnRestore(log, fmt.Sprintf("backup restore failed (cannot write %s): %v", configPath, err))
		return false
	}
	warnRestore(log, fmt.Sprintf("backup restored from %s", backupPath))
	return true
}

// abandonSplit undoes a migration that did not complete: the original
// file is restored, the fragments this attempt wrote are removed, and the
// backup, now identical to the restored file, is deleted. A failed
// attempt leaves the host as it found it, so the next start does not
// fail the same way on its leftovers. The backup stays when the restore
// itself failed.
func abandonSplit(configPath, backupPath string, log *logger.ModuleLogger) {
	if !restoreSplitBackup(configPath, backupPath, log) {
		return
	}
	owned, _ := classifyFragments(filepath.Dir(configPath))
	for _, p := range owned {
		if err := os.Remove(p); err != nil {
			warnRestore(log, fmt.Sprintf("could not remove %s after the failed migration: %v", p, err))
		}
	}
	if err := os.Remove(backupPath); err != nil {
		warnRestore(log, fmt.Sprintf("could not remove %s, identical to the restored file: %v", backupPath, err))
	}
}

// migratedFragmentMarker is in the first line of every fragment the
// migration writes, which is how its leftovers are told from an
// operator's files.
const migratedFragmentMarker = " migrated from monolithic config on "

// classifyFragments lists the YAML fragments in probes.d/ and
// strategies.d/, split between those a migration wrote and the others.
func classifyFragments(configDir string) (owned, foreign []string) {
	for _, sub := range []string{"probes.d", "strategies.d"} {
		entries, err := os.ReadDir(filepath.Join(configDir, sub))
		if err != nil {
			continue
		}
		for _, e := range entries {
			name := e.Name()
			if e.IsDir() || strings.HasPrefix(name, ".") || !(strings.HasSuffix(name, ".yaml") || strings.HasSuffix(name, ".yml")) {
				continue
			}
			p := filepath.Join(configDir, sub, name)
			if firstLineHas(p, migratedFragmentMarker) {
				owned = append(owned, p)
			} else {
				foreign = append(foreign, p)
			}
		}
	}
	return owned, foreign
}

// installDefaultSuffix marks a fragment `install` created and a migration
// moved aside.
const installDefaultSuffix = ".install-default"

// installHTTPFragmentPattern matches strategies.d/00-http.yaml as install
// writes it: the template text with its values (port, bind address,
// endpoints, admin key, TLS block) left free.
func installHTTPFragmentPattern() *regexp.Regexp {
	return templatePattern(HTTPStrategyFragmentTemplate)
}

// installHTTPFragmentPattern05 matches 00-http.yaml as a 0.5.x install
// wrote it. Hosts installed then and upgraded through 0.6.0 still carry it
// beside a monolithic agent.yaml; not recognising it refused their split
// at every start.
func installHTTPFragmentPattern05() *regexp.Regexp {
	return templatePattern(httpStrategyFragmentTemplate05)
}

// installHTTPFragmentPattern07 matches 00-http.yaml as install wrote it
// up to 0.7.4, before the comment required an active strategy.
func installHTTPFragmentPattern07() *regexp.Regexp {
	return templatePattern(httpStrategyFragmentTemplate07)
}

// installServicesFragmentPattern matches probes.d/05-services.yaml as
// install writes it, with the OS-specific probe type left free.
func installServicesFragmentPattern() *regexp.Regexp {
	return templatePattern(ServicesProbeFragmentTemplate)
}

// installSwarmFragmentPattern matches probes.d/06-swarm.yaml as install
// writes it.
func installSwarmFragmentPattern() *regexp.Regexp {
	return templatePattern(SwarmProbeFragmentTemplate)
}

// httpStrategyFragmentTemplate05 is the 00-http.yaml the 0.5.x installer
// wrote, values left as verbs.
const httpStrategyFragmentTemplate05 = `# Default HTTP strategy — exposes PRTG / Nagios / Web UI endpoints.
# Each file in strategies.d/ MUST have exactly ONE top-level key (the
# strategy name). Add other strategies (otlp, prtg, ...) by creating
# new files. Disable a strategy by renaming the file to *.disabled.

http:
  port: %d
  bind_address: %s
  endpoints: %s
`

// httpStrategyFragmentTemplate07 is the 00-http.yaml written by install up
// to 0.7.4, before the comment said that one strategy must stay active.
const httpStrategyFragmentTemplate07 = `# Default HTTP strategy — exposes PRTG / Nagios / Prometheus / Web UI endpoints.
# Each file in strategies.d/ MUST have exactly ONE top-level key (the
# strategy name). Add other strategies (otlp, prtg, ...) by creating
# new files. Disable a strategy by renaming the file to *.disabled.

http:
  port: %d
  bind_address: "%s"
  endpoints: [%s]
  # Opens the console, the configuration API, the log levels and the
  # cache. The agent key is what a monitoring tool reads with; this one
  # is what changes the agent. Give it to nobody who only needs to read.
  admin_key: "%s"
%s`

// templatePattern turns a fragment template into a pattern matching it
// with every formatting verb left free.
func templatePattern(tmpl string) *regexp.Regexp {
	verbs := regexp.MustCompile(`%[dsv]`)
	var b strings.Builder
	b.WriteString(`(?s)\A\s*`)
	last := 0
	for _, loc := range verbs.FindAllStringIndex(tmpl, -1) {
		b.WriteString(regexp.QuoteMeta(tmpl[last:loc[0]]))
		b.WriteString(`.*?`)
		last = loc[1]
	}
	b.WriteString(regexp.QuoteMeta(tmpl[last:]))
	b.WriteString(`\s*\z`)
	return regexp.MustCompile(b.String())
}

// isInstallDefaultFragment reports whether path is a fragment `install`
// creates and nobody edited: probes.d/00-host.yaml with the default host
// probes, probes.d/05-services.yaml with the default service supervisor
// probe, probes.d/06-swarm.yaml with the default Docker Swarm probe,
// strategies.d/00-http.yaml with the default HTTP strategy, or a file
// holding nothing but comments.
func isInstallDefaultFragment(path string) bool {
	data, err := os.ReadFile(path) // #nosec G304 - a fragment of the agent's own configuration
	if err != nil {
		return false
	}
	if len(strings.TrimSpace(stripYAMLComments(string(data)))) == 0 {
		return true
	}
	switch filepath.Base(filepath.Dir(path)) + "/" + filepath.Base(path) {
	case "probes.d/00-host.yaml":
		return strings.TrimSpace(string(data)) == strings.TrimSpace(HostProbesFragmentTemplate)
	case "probes.d/05-services.yaml":
		return installServicesFragmentPattern().Match(data)
	case "probes.d/06-swarm.yaml":
		return installSwarmFragmentPattern().Match(data)
	case "strategies.d/00-http.yaml":
		return installHTTPFragmentPattern().Match(data) ||
			installHTTPFragmentPattern05().Match(data) ||
			installHTTPFragmentPattern07().Match(data)
	}
	return false
}

func stripYAMLComments(s string) string {
	var b strings.Builder
	for _, line := range strings.Split(s, "\n") {
		if t := strings.TrimSpace(line); t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return b.String()
}

func firstLineHas(path, marker string) bool {
	data, err := os.ReadFile(path) // #nosec G304 - a fragment of the agent's own configuration
	if err != nil {
		return false
	}
	first, _, _ := strings.Cut(string(data), "\n")
	return strings.Contains(first, marker)
}

// FragmentsBesideMonolithicError is returned when a legacy configuration
// that still holds probes: or storage: has fragments in probes.d/ or
// strategies.d/ that the agent ignores today; migrating would start
// them, so it is left to the operator.
type FragmentsBesideMonolithicError struct {
	ConfigPath string
	Fragments  []string
}

func (e *FragmentsBesideMonolithicError) Error() string {
	return fmt.Sprintf("%s still holds probes:/storage:, and %s exist beside it; the agent ignores those files today and migrating would start them. Move what they hold into %s, or remove them, then run 'senhub-agent config migrate'",
		filepath.Base(e.ConfigPath), strings.Join(e.Fragments, ", "), filepath.Base(e.ConfigPath))
}

// fragmentsBeside classifies the fragments in configDir into files a
// migration wrote (owned), install defaults, and everything else the
// operator wrote (user).
func fragmentsBeside(configDir string) (owned, defaults, user []string) {
	owned, foreign := classifyFragments(configDir)
	for _, p := range foreign {
		if isInstallDefaultFragment(p) {
			defaults = append(defaults, p)
		} else {
			user = append(user, p)
		}
	}
	return owned, defaults, user
}

// MonolithicSplitBlocker reports why a start-time split of configPath
// would be refused: operator-written fragments beside a monolithic
// file. It reads nothing but the file and its directory, writes
// nothing, and returns nil when no split is blocked.
func MonolithicSplitBlocker(configPath string) error {
	raw, err := os.ReadFile(configPath) // #nosec G304 - operator-provided config path
	if configPath == "" || err != nil || !HasMonolithicMarkers(raw) {
		return nil //nolint:nilerr // an unreadable file is reported by the load, not here
	}
	if _, _, user := fragmentsBeside(filepath.Dir(configPath)); len(user) > 0 {
		return &FragmentsBesideMonolithicError{ConfigPath: configPath, Fragments: user}
	}
	return nil
}

func warnRestore(log *logger.ModuleLogger, msg string) {
	if log != nil {
		log.Warn().Msg(msg)
		return
	}
	fmt.Fprintf(os.Stderr, "config migrate: %s\n", msg)
}

func restoreMovedAside(movedAside [][2]string) error {
	var errs []error
	for _, m := range movedAside {
		if _, err := os.Stat(m[0]); os.IsNotExist(err) {
			if err := os.Rename(m[1], m[0]); err != nil {
				errs = append(errs, fmt.Errorf("restoring %s from %s: %w", m[0], m[1], err))
			}
		}
	}
	return errors.Join(errs...)
}
