package logger

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kardianos/service"
	"github.com/rs/zerolog"
	zlog "github.com/rs/zerolog/log"
	"golang.org/x/term"
	"gopkg.in/natefinch/lumberjack.v2"
	"senhub-agent.go/internal/agent/cliArgs"
	"senhub-agent.go/internal/agent/services/debugshipper"
)

// Expose log levels
const (
	DebugLevel = zerolog.DebugLevel
	InfoLevel  = zerolog.InfoLevel
	WarnLevel  = zerolog.WarnLevel
	ErrorLevel = zerolog.ErrorLevel
	FatalLevel = zerolog.FatalLevel
	PanicLevel = zerolog.PanicLevel
)

// Logger is an alias type for zerolog.Logger
type Logger = zerolog.Logger

// LoggerConfig holds the configuration for the logger
type LoggerConfig struct {
	logShipper io.Writer
}

// ModuleLogConfig allows setting specific log levels for different components
type ModuleLogConfig struct {
	Module string `json:"module" yaml:"module"`
	Level  string `json:"level" yaml:"level"`
}

// getLogPath determines the appropriate log file location based on the
// operating system. OS-canonical paths in 0.2.0+:
//   - Linux:   /var/log/senhub-agent/senhubagent.log
//   - Windows: %ProgramData%\SenHub\logs\senhubagent.log
//   - macOS:   /Library/Logs/SenHub/senhubagent.log
//
// Pre-0.2.0 the Linux path was /var/log/senhub (without "-agent" suffix).
// LogBaseDir() exposes the canonical directory so install / uninstall
// can share the same constant.

// logFileNameFor picks the log file this instance writes to.
//
// The default install keeps "senhubagent.log" unchanged — every log
// collector, logrotate rule and support runbook in the field names it,
// and renaming the fleet's log file to fix a second-instance problem
// would be a far worse trade than the problem.
//
// A SECOND instance — a lab, a staging config, a probe under test beside
// the service — necessarily runs with a different config path, or it
// would be the same agent. It gets its own file, keyed by that path.
//
// Sharing one file between two processes is not untidy, it is
// destructive: each carries its own rotator, and lumberjack's rotation
// opens the target with O_TRUNC, so whichever rotates first truncates
// the file the other is appending to and the other's history is gone
// (#838). The agent already carves out the interactive `run` for the
// same reason; this extends the carve-out from mode to instance.
func logFileNameFor(args *cliArgs.ParsedArgs) string {
	const defaultName = "senhubagent.log"
	if args == nil || strings.TrimSpace(args.ConfigPath) == "" {
		return defaultName
	}

	configured, err := cliArgs.GetAbsoluteConfigPath(args.ConfigPath)
	if err != nil {
		return defaultName
	}
	installed, err := cliArgs.GetAbsoluteConfigPath("")
	if err != nil {
		return defaultName
	}
	if filepath.Clean(configured) == filepath.Clean(installed) {
		return defaultName
	}

	// Short, stable, and derived only from the path — two runs of the
	// same instance must land in the same file, and the name must not
	// leak a directory layout into a log directory listing.
	sum := sha256.Sum256([]byte(filepath.Clean(configured)))
	return fmt.Sprintf("senhubagent-%s.log", hex.EncodeToString(sum[:4]))
}

func getLogPath(args *cliArgs.ParsedArgs) string {
	basePath := LogBaseDir()

	name := logFileNameFor(args)

	// Attempt to create the log directory and test write permissions
	logPath := filepath.Join(basePath, name)
	if err := os.MkdirAll(basePath, 0750); err != nil {
		bootstrapLog().Warn().Err(err).Str("dir", basePath).Msg("Unable to create log directory; falling back to the executable directory")
		// Fall back to executable directory
		exePath, _ := os.Executable()
		basePath = filepath.Dir(exePath)
		logPath = filepath.Join(basePath, name)
	} else {
		// Test write permissions by trying to create a test file
		testFile := filepath.Join(basePath, ".write_test")
		if file, err := os.Create(filepath.Clean(testFile)); err != nil { // #nosec G304 - testFile is constructed from safe basePath
			bootstrapLog().Warn().Err(err).Str("dir", basePath).Msg("No write permissions for log directory; falling back to the executable directory")
			// Fall back to executable directory
			exePath, _ := os.Executable()
			basePath = filepath.Dir(exePath)
			logPath = filepath.Join(basePath, name)
		} else {
			_ = file.Close()
			_ = os.Remove(testFile)
		}
	}

	// Only print log file path when not running status command or tests
	if len(os.Args) < 2 || (os.Args[1] != "status" && !isInTestMode()) {
		bootstrapLog().Info().Str("path", logPath).Msg("Using log file")
	}
	return logPath
}

// isInTestMode detects if the current execution is running in test mode
func isInTestMode() bool {
	for _, arg := range os.Args {
		if strings.Contains(arg, "test") || strings.HasSuffix(arg, ".test") {
			return true
		}
	}
	return false
}

// NewLogger creates a new logger instance based on the provided arguments.
// It switches between development and production configurations based on the environment.
// setupDebugLogShipper creates a new DebugLogShipper based on CLI arguments
func setupDebugLogShipper(args *cliArgs.ParsedArgs) (io.Writer, error) {
	if args.DebugLogShipperUrl == "" {
		return nil, nil // No debug log shipping configured
	}

	// Create config for debug log shipper
	config := debugshipper.DefaultConfig()
	config.Endpoint = args.DebugLogShipperUrl

	if args.DebugLogShipperBuffer > 0 {
		config.BufferSize = args.DebugLogShipperBuffer
	}

	// Set tags if provided
	if len(args.DebugLogShipperTags) > 0 {
		config.Tags = args.DebugLogShipperTags

		// For VictoriaLogs, add agent_name, host_name, and env tags if not present
		if _, ok := config.Tags["agent_name"]; !ok {
			config.Tags["agent_name"] = "senhub-agent"
		}

		if _, ok := config.Tags["host_name"]; !ok {
			hostname, err := os.Hostname()
			if err == nil && hostname != "" {
				config.Tags["host_name"] = hostname
			}
		}

		if _, ok := config.Tags["env"]; !ok {
			config.Tags["env"] = args.Env
		}
	}

	bootstrapLog().Info().Str("endpoint", args.DebugLogShipperUrl).Msg("Initializing debug log shipper")

	// Initialize the debug log shipper
	shipper, err := debugshipper.NewDebugLogShipper(config)
	if err != nil {
		bootstrapLog().Error().Err(err).Msg("Failed to initialize debug log shipper")
		return nil, err
	}

	return shipper, nil
}

func NewLogger(args *cliArgs.ParsedArgs) *Logger {
	var logger *Logger

	// Create debug log shipper if configured
	shipper, err := setupDebugLogShipper(args)
	if err != nil {
		bootstrapLog().Warn().Err(err).Msg("Failed to create debug log shipper")
	}

	// Create logger configuration
	config := &LoggerConfig{
		logShipper: shipper,
	}

	selfLogs := newSelfLogWriter(selfLogLevelFromEnv())

	switch args.Env {
	case "development":
		logger = buildDevelopmentLogger(args, config, selfLogs)
	default:
		logger = buildProductionLogger(args, config, selfLogs)
	}

	// Reset the selective-debug state for this logger construction.
	mutateLevelState(func(st *levelState) {
		st.selective = false
		st.debugModules = map[string]bool{}
	})

	// Configure debug logging based on CLI flags
	if args.Verbose {
		if len(args.DebugModules) > 0 {
			// Selective debug mode: --verbose with --debug-modules
			// Only specified modules will output debug logs
			// All modules continue to output Info/Warn/Error

			// The global level is a hard floor in zerolog: should() drops
			// any event below it before the logger's own level is even
			// consulted. Pinning it to Info here — which is what this code
			// did — vetoed every debug line the filter was supposed to let
			// through, so --filter produced nothing at all, ever.
			//
			// The floor goes to Debug and the FILTERING moves where it can
			// actually discriminate: the module gate in ModuleLogger.Debug().
			// Non-module debug lines are kept quiet by the base logger's own
			// level, set to Info just below.
			zerolog.SetGlobalLevel(zerolog.DebugLevel)
			quiet := logger.Level(zerolog.InfoLevel)
			logger = &quiet

			// Enable debug only for specified modules
			mutateLevelState(func(st *levelState) {
				st.selective = true
				for _, module := range args.DebugModules {
					st.levels[module] = zerolog.DebugLevel
					st.debugModules[module] = true
				}
			})

			logger.Info().
				Str("modules", strings.Join(args.DebugModules, ",")).
				Int("module_count", len(args.DebugModules)).
				Msg("Selective debug mode enabled - debug logging for specific modules only")
		} else {
			// Full verbose mode: --verbose without --debug-modules
			// All modules output debug logs (no filtering)

			zerolog.SetGlobalLevel(zerolog.DebugLevel)
			verbose := logger.Level(zerolog.DebugLevel)
			logger = &verbose

			// No walk over the level map here. Raising the sixteen names it
			// happened to contain is exactly what made --verbose look like it
			// worked while every other module stayed silent: the map is a set
			// of overrides, and clearing it is what lets every module follow
			// the logger's level.
			mutateLevelState(func(st *levelState) {
				st.selective = false
				st.debugModules = map[string]bool{}
				st.levels = map[string]zerolog.Level{}
			})

			logger.Info().Msg("Full verbose mode enabled - debug logging for all modules")
		}
	} else if len(args.DebugModules) > 0 {
		// --debug-modules requires --verbose flag
		logger.Warn().Msg("--debug-modules requires --verbose flag. Ignoring debug modules configuration.")
	}

	// The package-level zerolog logger writes raw JSON to stderr; the few
	// call sites that use it (panic recovery, DPAPI, operstate) must go
	// through the same masked outputs as everything else.
	zlog.Logger = *logger

	return logger
}

// buildDevelopmentLogger creates a development-oriented logger configuration
// that writes formatted logs to stderr with debug level enabled
func buildDevelopmentLogger(_ *cliArgs.ParsedArgs, config *LoggerConfig, selfLogs *selfLogWriter) *Logger {
	zerolog.SetGlobalLevel(zerolog.DebugLevel)

	consoleWriter := zerolog.ConsoleWriter{Out: os.Stderr, TimeFormat: consoleTimeFormat}
	writers := []io.Writer{consoleWriter}

	if config.logShipper != nil {
		writers = append(writers, config.logShipper)
		bootstrapLog().Info().Msg("Debug log shipping enabled in development mode")
	}

	if selfLogs != nil {
		writers = append(writers, selfLogs)
	}

	// One masking step in front of the fan-out, so every output, the
	// self-log rail included, receives the same masked record.
	writer := io.Writer(NewMaskingWriter(zerolog.MultiLevelWriter(writers...)))

	logger := zerolog.
		New(writer).
		With().
		Timestamp().
		Logger()
	return &logger
}

// interactiveLogPath derives a dedicated log file path for a foreground `run`
// by inserting "-console" before the extension, so it never rotates the same
// file a running service holds open.
func interactiveLogPath(p string) string {
	ext := filepath.Ext(p)
	return strings.TrimSuffix(p, ext) + "-console" + ext
}

// buildProductionLogger creates a production-oriented logger configuration with:
// - Log rotation (10MB file size trigger)
// - Compression of rotated logs
// - Maximum of 5 backup files
// - 30-day retention period
// - Masking of sensitive information
// Console output is automatically added when running in interactive mode (run command)
// journaldAttached reports whether the service manager connected our
// standard error to the journal. systemd sets JOURNAL_STREAM for exactly
// that, so the test needs no platform guard.
func journaldAttached() bool {
	return os.Getenv("JOURNAL_STREAM") != ""
}

func buildProductionLogger(args *cliArgs.ParsedArgs, config *LoggerConfig, selfLogs *selfLogWriter) *Logger {
	logPath := getLogPath(args)

	// Detect interactive (`run`) vs service (daemon) mode.
	isInteractive := service.Interactive()

	// An interactive `run` must NOT share the service's rotating log file: on
	// Windows, two processes that both rotate the same file collide on the
	// rename ("the process cannot access the file because it is being used by
	// another process"), flooding both with rotation errors. Give an
	// interactive run its own log file next to the service one.
	if isInteractive {
		logPath = interactiveLogPath(logPath)
	}
	setActiveLogFile(logPath, args != nil && args.LogFormat == cliArgs.LogFormatJSON)

	logRotator := rotatorFor(logPath)

	writers := []io.Writer{fileWriter(logRotator, args)}

	// Add console output in interactive mode (run command)
	// This ensures logs are visible in console when using: ./agent run
	if isInteractive {
		consoleWriter := zerolog.ConsoleWriter{Out: os.Stderr, NoColor: !stderrIsTerminal(), TimeFormat: consoleTimeFormat}
		writers = append(writers, consoleWriter)
		bootstrapLog().Info().Msg("Running in interactive mode - console output enabled")
	} else if journaldAttached() {
		// systemd says it captures our standard error into the journal.
		// Without this an operator running journalctl -u sees the unit
		// start and stop and nothing in between, which is where a
		// refused port or a broken output would have been said.
		consoleWriter := zerolog.ConsoleWriter{Out: os.Stderr, NoColor: true, TimeFormat: consoleTimeFormat}
		writers = append(writers, consoleWriter)
	}

	// Add debug log shipper if configured
	if config.logShipper != nil {
		writers = append(writers, config.logShipper)
		bootstrapLog().Info().Msg("Debug log shipping enabled in production mode")
	}

	if selfLogs != nil {
		writers = append(writers, selfLogs)
	}

	// zerolog's global level is a hard floor: should() drops any event below
	// it before a logger's own level is consulted. Pinning it to Info (as
	// this used to) made a per-module debug override, set at runtime through
	// the log-level endpoint, accepted with HTTP 200 and never written.
	//
	// The floor therefore stays at Debug and the quiet default moves onto the
	// base logger's own level. Every logger derived from it inherits Info, so
	// a disabled Debug() still costs one integer comparison and builds no
	// event; ModuleLogger.Debug() lifts its own copy only for a module whose
	// override asks for debug.
	zerolog.SetGlobalLevel(zerolog.DebugLevel)

	// One masking step in front of the fan-out: console, file, shipper and
	// the self-log rail all receive the same masked record.
	logWriter := NewMaskingWriter(zerolog.MultiLevelWriter(writers...))

	logger := zerolog.
		New(logWriter).
		Level(zerolog.InfoLevel).
		With().
		Timestamp().
		Logger()

	return &logger
}

// rotators holds one log rotator per file path, for the lifetime of the
// process.
//
// Sharing is not an optimisation, it is the correct model, for two
// independent reasons:
//
//   - Two rotators writing one file fight over the rotation rename. That
//     is why an interactive `run` already gets its own path (see above);
//     handing out a second rotator for the SAME path would reintroduce
//     exactly the collision that carve-out avoids.
//   - lumberjack starts a background "mill" goroutine on first write and
//     keeps it for the rotator's lifetime. Its Close() closes the file
//     but does NOT close the channel the mill ranges over, so the
//     goroutine outlives Close and there is no upstream way to stop it.
//     One rotator per path therefore means one mill goroutine per path,
//     where building a rotator per logger meant one per construction —
//     invisible in the daemon, which builds exactly one logger, and a
//     steady leak in anything that builds them repeatedly (#835).
//
// There is deliberately no Close: the rotator is shared, so no single
// holder may close it, and closing it would not stop the mill anyway.
var rotators = struct {
	mu sync.Mutex
	m  map[string]*lumberjack.Logger
}{m: map[string]*lumberjack.Logger{}}

// rotatorFor returns the process-wide rotator for logPath, creating it
// on first use.
func rotatorFor(logPath string) *lumberjack.Logger {
	rotators.mu.Lock()
	defer rotators.mu.Unlock()

	if r, ok := rotators.m[logPath]; ok {
		return r
	}
	r := &lumberjack.Logger{
		Filename:   logPath, // Path to the log file
		MaxSize:    10,      // Megabytes before rotation
		MaxBackups: 5,       // Number of backup files to keep
		MaxAge:     30,      // Days to keep backup files
		Compress:   true,    // Enable compression of rotated logs
	}
	rotators.m[logPath] = r
	return r
}

// consoleTimeFormat dates every console line too: a line pasted into a ticket
// without its date is a line nobody can correlate with anything.
const consoleTimeFormat = "2006-01-02 15:04:05.000"

// bootstrapLog reports on the construction of the logger itself —
// picking the log file, falling back when the canonical directory is
// unwritable, wiring the debug shipper. None of it can go through the
// configured logger, which does not exist yet, so it goes to stderr in
// the same shape the rest of the agent uses. Built once: the writer is
// stateless and every caller here runs during start-up.
var bootstrapLog = sync.OnceValue(func() *ModuleLogger {
	l := zerolog.
		New(NewMaskingWriter(zerolog.ConsoleWriter{Out: os.Stderr, NoColor: !stderrIsTerminal(), TimeFormat: consoleTimeFormat})).
		With().
		Timestamp().
		Logger()
	return NewModuleLogger((*Logger)(&l), "logger.bootstrap")
})

// stderrIsTerminal says whether colour codes will reach a person. A
// container runs the agent in the foreground with standard error captured
// by the runtime, and the codes then land verbatim in docker logs and in
// whatever collects them.
func stderrIsTerminal() bool {
	return term.IsTerminal(int(os.Stderr.Fd()))
}

// fileWriter wraps the rotating file in the layout chosen by --log-format.
//
// The default is readable text, because a log file is read by a person opening
// it during an incident. JSON was not merely dense: the masking writer
// re-encodes each entry through a map, and Go marshals map keys in alphabetical
// order, so the timestamp landed at the END of every line and the level sat in
// the middle. Nothing aligned from one line to the next, which is what made the
// file unusable rather than just verbose.
//
// The console writer sits BETWEEN the masker and the file: the masker still
// receives structured JSON, so it masks fields rather than pattern-matching
// text, and only the already-masked entry is rendered. Reversing the two would
// hand the masker a formatted string and weaken the redaction.
//
// --log-format json restores the machine-parseable form for anyone shipping
// the file to an aggregator.
func fileWriter(rotator io.Writer, args *cliArgs.ParsedArgs) io.Writer {
	if args != nil && args.LogFormat == cliArgs.LogFormatJSON {
		return rotator
	}
	return zerolog.ConsoleWriter{
		Out:        rotator,
		NoColor:    true,
		TimeFormat: "2006-01-02 15:04:05.000",
	}
}

// levelState is the immutable snapshot of the module-level
// configuration. Readers load it atomically on every Debug() call
// (allocation-free); writers copy-on-write under levelStateMu and swap
// the pointer. The previous package-level maps were mutated by the
// runtime HTTP log-level endpoint while every Debug() read them — a
// concurrent map read/write panic waiting to happen (audit C7, #274).
type levelState struct {
	levels       map[string]zerolog.Level
	selective    bool
	debugModules map[string]bool
	// overall, when set, is one level for every module logger. It wins
	// over the module overrides and the selective filter, and clearing it
	// puts both back as they were.
	overall *zerolog.Level
	// window layers a temporary debug level above all other settings.
	window *debugWindow
}

var (
	// levelStateMu serializes WRITERS only; readers go through the
	// atomic pointer without taking it.
	levelStateMu sync.Mutex
	levelStatePo atomic.Pointer[levelState]
)

// Sub-second precision on the stored timestamp. Without it zerolog writes whole
// seconds and every rendered line shows a constant ".000" — three digits
// claiming a precision the value does not have, on exactly the lines where
// ordering matters: two events inside the same second.
//
// Set here rather than in NewLogger, against this package's usual preference
// for constructors, because it is a package global of a third-party library
// that EVERY writer reads on every line. Assigning it from a constructor is a
// write racing those reads — the race detector caught exactly that, with
// ConsoleWriter reading it while a second NewLogger call wrote it. init runs
// before any goroutine exists, so there is nothing to race with.
func init() {
	zerolog.TimeFieldFormat = time.RFC3339Nano
}

func init() {
	levelStatePo.Store(&levelState{
		levels:       defaultModuleLogLevels(),
		debugModules: map[string]bool{},
	})
}

func defaultModuleLogLevels() map[string]zerolog.Level {
	return map[string]zerolog.Level{
		"strategy.http":   zerolog.InfoLevel, // HTTP strategy logs
		"strategy.prtg":   zerolog.InfoLevel, // PRTG strategy logs
		"strategy.senhub": zerolog.InfoLevel, // SenHub strategy logs
		"probe.redfish":   zerolog.InfoLevel, // Redfish probe logs
		"probe.host":      zerolog.InfoLevel, // Host probes (CPU, memory, etc.)
		"probe.network":   zerolog.InfoLevel, // Network probes
		"probe.webapp":    zerolog.InfoLevel, // WebApp probes
		"probe.otel":      zerolog.InfoLevel, // OpenTelemetry probe
		"probe.gateway":   zerolog.InfoLevel, // Gateway probe
		"probe.veeam":     zerolog.InfoLevel, // Veeam Backup probe
		"probe.syslog":    zerolog.InfoLevel, // Syslog probe
		"cache":           zerolog.InfoLevel, // Cache operations
		"transformer":     zerolog.InfoLevel, // Metric transformers
		"scheduler":       zerolog.InfoLevel, // Probe scheduler
		"configuration":   zerolog.InfoLevel, // Configuration loading
	}
}

// mutateLevelState clones the current state, applies fn to the clone
// and swaps it in. Writers are rare (startup + the runtime log-level
// endpoint); readers never block.
func mutateLevelState(fn func(*levelState)) {
	levelStateMu.Lock()
	defer levelStateMu.Unlock()
	cur := levelStatePo.Load()
	next := &levelState{
		levels:       make(map[string]zerolog.Level, len(cur.levels)),
		selective:    cur.selective,
		debugModules: make(map[string]bool, len(cur.debugModules)),
		overall:      cur.overall,
		window:       cur.window,
	}
	for k, v := range cur.levels {
		next.levels[k] = v
	}
	for k, v := range cur.debugModules {
		next.debugModules[k] = v
	}
	fn(next)
	levelStatePo.Store(next)
}

// SetOverallLevel sets one level for every module logger, debug, info,
// warn or error, until ClearOverallLevel.
func SetOverallLevel(levelStr string) error {
	var level zerolog.Level
	switch levelStr {
	case "debug":
		level = zerolog.DebugLevel
	case "info":
		level = zerolog.InfoLevel
	case "warn":
		level = zerolog.WarnLevel
	case "error":
		level = zerolog.ErrorLevel
	default:
		return fmt.Errorf("log level %q: want debug, info, warn or error", levelStr)
	}
	mutateLevelState(func(st *levelState) { st.overall = &level })
	return nil
}

// ClearOverallLevel puts back the per-module levels in force before
// SetOverallLevel.
func ClearOverallLevel() {
	mutateLevelState(func(st *levelState) { st.overall = nil })
}

// SetModuleLogLevel sets the log level for a specific module
func SetModuleLogLevel(module string, level zerolog.Level) {
	mutateLevelState(func(st *levelState) {
		st.levels[module] = level
	})
}

// SetModuleLogLevels sets multiple module log levels from configuration
func SetModuleLogLevels(configs []ModuleLogConfig) error {
	parsed := make(map[string]zerolog.Level, len(configs))
	for _, config := range configs {
		level, err := parseLogLevel(config.Level)
		if err != nil {
			return err
		}
		parsed[config.Module] = level
	}
	mutateLevelState(func(st *levelState) {
		for module, level := range parsed {
			st.levels[module] = level
		}
	})
	return nil
}

// parseLogLevel converts string level to zerolog.Level
func parseLogLevel(levelStr string) (zerolog.Level, error) {
	switch levelStr {
	case "debug":
		return zerolog.DebugLevel, nil
	case "info":
		return zerolog.InfoLevel, nil
	case "warn":
		return zerolog.WarnLevel, nil
	case "error":
		return zerolog.ErrorLevel, nil
	case "fatal":
		return zerolog.FatalLevel, nil
	case "panic":
		return zerolog.PanicLevel, nil
	case "disabled":
		return zerolog.Disabled, nil
	default:
		return zerolog.InfoLevel, nil
	}
}

// NewModuleLogger creates a logger for a specific module with appropriate filtering
// GetModuleLogLevel returns the current log level for a module
func GetModuleLogLevel(module string) zerolog.Level {
	st := levelStatePo.Load()
	moduleLevel, exists := st.levels[module]
	if !exists {
		return zerolog.InfoLevel // Default level
	}
	return moduleLevel
}

// ModuleLogger wraps a zerolog.Logger with dynamic level checking for a specific module.
// Reads from global state on every call — no snapshots, no staling.
type ModuleLogger struct {
	*zerolog.Logger
	module string
}

func NewModuleLogger(baseLogger *Logger, module string) *ModuleLogger {
	// Nil-safe: callers (notably probe constructors driven by tests or
	// embedding code) may pass a nil base logger. Fall back to a no-op
	// logger instead of panicking before any work happens.
	if baseLogger == nil {
		nop := zerolog.Nop()
		baseLogger = &nop
	}

	logger := baseLogger.With().
		Str("module", module).
		Logger()

	return &ModuleLogger{
		Logger: &logger,
		module: module,
	}
}

// isModuleEnabled checks if a module should output debug logs.
// Supports prefix matching: "probe" matches "probe.veeam", "probe.citrix", etc.
func isModuleEnabled(st *levelState, module string) bool {
	if st.debugModules[module] {
		return true
	}
	for prefix := range st.debugModules {
		if strings.HasPrefix(module, prefix+".") {
			return true
		}
	}
	return false
}

// Debug logs a debug message if the module's current level allows it
func (m *ModuleLogger) Debug() *zerolog.Event {
	st := levelStatePo.Load()
	if debugWindowCovers(st, m.module) {
		return m.at(zerolog.DebugLevel, zerolog.DebugLevel)
	}
	if st.overall != nil {
		return m.at(*st.overall, zerolog.DebugLevel)
	}
	// In selective debug mode, only allow debug logs for enabled modules (with prefix matching)
	if st.selective {
		if !isModuleEnabled(st, m.module) {
			return m.disabled()
		}
		// Selective mode keeps the BASE logger at Info so that debug lines
		// emitted outside any module stay out of the way. A selected module
		// therefore has to raise its own copy, otherwise it inherits that
		// Info level and the filter selects nothing at all.
		lifted := m.Logger.Level(zerolog.DebugLevel)
		return lifted.Debug()
	}

	// st.levels is an OVERRIDE map, not an allowlist. A module absent from it
	// defers to the logger's own level, so --verbose reaches every module.
	//
	// It used to default an absent module to Info and disable Debug on that
	// basis, which made the map an allowlist of sixteen names while the code
	// creates module loggers under more than a hundred. Every module written
	// after that map was frozen — every probe added in the last two years —
	// stayed silent under --verbose, with no way for an operator to tell that
	// from "this code path logs nothing".
	if level, ok := st.levels[m.module]; ok {
		if level > zerolog.DebugLevel {
			return m.disabled()
		}
		// An explicit debug override must win over a quieter base logger,
		// which is how the runtime log-level endpoint raises one module.
		lifted := m.Logger.Level(zerolog.DebugLevel)
		return lifted.Debug()
	}
	return m.Logger.Debug()
}

// at returns an event of the given level under an overall level: none
// when the overall level is above it, otherwise one written whatever the
// base logger's own level.
func (m *ModuleLogger) at(overall, level zerolog.Level) *zerolog.Event {
	if level < overall {
		return m.disabled()
	}
	lifted := m.Logger.Level(level)
	return lifted.WithLevel(level)
}

// disabled returns an event that will never be written.
func (m *ModuleLogger) disabled() *zerolog.Event {
	off := m.Logger.Level(zerolog.Disabled)
	return off.Debug()
}

// Info logs an info message (always enabled for all modules)
func (m *ModuleLogger) Info() *zerolog.Event {
	// Info level is never filtered by module - all modules can log info
	// messages; only an overall level above it silences them.
	st := levelStatePo.Load()
	if debugWindowCovers(st, m.module) {
		return m.at(zerolog.DebugLevel, zerolog.InfoLevel)
	}
	if st.overall != nil {
		return m.at(*st.overall, zerolog.InfoLevel)
	}
	return m.Logger.Info()
}

// Warn logs a warning message (always enabled for all modules)
func (m *ModuleLogger) Warn() *zerolog.Event {
	// Warn level is never filtered by module - all modules can log
	// warnings; only an overall level above it silences them.
	st := levelStatePo.Load()
	if debugWindowCovers(st, m.module) {
		return m.at(zerolog.DebugLevel, zerolog.WarnLevel)
	}
	if st.overall != nil {
		return m.at(*st.overall, zerolog.WarnLevel)
	}
	return m.Logger.Warn()
}

// Error logs an error message (always enabled for all modules)
func (m *ModuleLogger) Error() *zerolog.Event {
	// Error level is never filtered - all modules can log errors
	return m.Logger.Error()
}

// GetModuleLogLevels returns current module log level configuration
func GetModuleLogLevels() map[string]zerolog.Level {
	st := levelStatePo.Load()
	result := make(map[string]zerolog.Level, len(st.levels))
	for k, v := range st.levels {
		result[k] = v
	}
	return result
}

// ModuleInfo describes a debug module with its category
type ModuleInfo struct {
	Name     string
	Category string
}

// GetAvailableModules returns all available debug modules with categories
func GetAvailableModulesInfo() []ModuleInfo {
	return []ModuleInfo{
		// Agent core
		{"sensor", "Agent Core"},
		{"server", "Agent Core"},
		{"data_store", "Agent Core"},
		{"service.auto_update", "Agent Core"},

		// Configuration
		{"configuration.local", "Configuration"},
		{"configuration.remote", "Configuration"},
		{"configuration.agent", "Configuration"},
		{"configuration.migrator", "Configuration"},

		// Strategies
		{"strategy.http", "Strategies"},
		{"strategy.prtg", "Strategies"},
		{"strategy.senhub", "Strategies"},
		{"strategy.event", "Strategies"},

		// Transformers & cache
		{"transformer", "Data Processing"},
		{"transformer.definition", "Data Processing"},
		{"lookups", "Data Processing"},
		{"status.service", "Data Processing"},
		{"status.helper", "Data Processing"},
		{"status.cache_adapter", "Data Processing"},

		// System probes
		{"probe.cpu", "System Probes"},
		{"probe.memory", "System Probes"},
		{"probe.network", "System Probes"},
		{"probe.logicaldisk", "System Probes"},
		{"probe.wifi", "System Probes"},
		{"probe.host", "System Probes (Windows)"},

		// Infrastructure probes
		{"probe.netscaler", "Infrastructure Probes"},
		{"probe.redfish", "Infrastructure Probes"},
		{"probe.redfish.client", "Infrastructure Probes"},
		{"probe.veeam", "Infrastructure Probes"},
		{"probe.veeam.client", "Infrastructure Probes"},

		// Application probes
		{"probe.citrix", "Application Probes"},
		{"probe.citrix.client", "Application Probes"},
		{"probe.citrix.ddc", "Application Probes"},
		{"probe.citrix.filters", "Application Probes"},
		{"probe.citrix.inventory", "Application Probes"},
		{"probe.citrix.metrics", "Application Probes"},
		{"probe.citrix.common", "Application Probes"},
		{"probe.webapp", "Application Probes"},
		{"probe.loadwebapp", "Application Probes"},
		{"probe.gateway", "Application Probes"},

		// Event probes
		{"probe.syslog", "Event Probes"},
		{"probe.event", "Event Probes"},
		{"probe.otel", "Event Probes"},

		// Platform specific
		{"pdh.windows", "Platform Specific"},
	}
}

// GetAvailableModules returns a flat list of module names (backward compat)
func GetAvailableModules() []string {
	modules := GetAvailableModulesInfo()
	names := make([]string, len(modules))
	for i, m := range modules {
		names[i] = m.Name
	}
	return names
}
