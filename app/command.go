package app

import (
	"fmt"
	"io"
)

// ExtraCommand is a top-level subcommand contributed from outside the
// core dispatch. It exists so a build can add a verb to the shared CLI
// without the core importing the package that implements it — the
// enterprise build registers its `ibmi` command this way, keeping the
// IBM i runtime bridge (and its bundled jt400.jar) out of the
// open-source binary entirely.
//
// This mirrors the probe self-registration pattern (probes.RegisterProbe):
// the command package calls RegisterCommand from an init(), and the
// entrypoint blank-imports it.
type ExtraCommand struct {
	// Name is the os.Args[1] verb that triggers this command.
	Name string
	// ReadOnly bypasses the privilege gate. Set it only for pure
	// diagnostics that read state and print to stdout without touching
	// the service, network, log dir, or binary.
	ReadOnly bool
	// RequiredTier gates the command behind a licence tier. Empty means no
	// gate (the default, so existing commands are unaffected). Set it to
	// "pro" or "enterprise" to require at least that tier; the core refuses
	// the command before Run when no licence in force grants it. Any other
	// value is treated as unknown and always refuses (fail-closed).
	RequiredTier string
	// Run executes the command. Like the built-in handlers it reads
	// os.Args itself, so it can parse its own sub-verbs and flags.
	Run func()
	// Usage, when set, is printed for `<verb> -h|--help` instead of running the command.
	Usage func(w io.Writer)
}

// extraCommands holds the registered top-level subcommands, keyed by
// verb. Populated by RegisterCommand from init() callbacks.
var extraCommands = map[string]ExtraCommand{}

// RegisterCommand wires a top-level subcommand into the shared CLI.
// Intended to be called from an init() in the command's own package:
//
//	func init() {
//	    app.RegisterCommand(app.ExtraCommand{Name: "myverb", Run: runMyVerb})
//	}
//
// Panics on a programmer error — empty name, nil Run, a name that
// shadows a built-in verb, or a duplicate registration. Detection at
// init time is the point: an ambiguous CLI must fail before Main runs.
func RegisterCommand(c ExtraCommand) {
	if c.Name == "" {
		panic("app.RegisterCommand: empty name")
	}
	if c.Run == nil {
		panic(fmt.Sprintf("app.RegisterCommand(%q): nil Run", c.Name))
	}
	if _, builtin := knownTopLevelArgs[c.Name]; builtin {
		panic(fmt.Sprintf("app.RegisterCommand(%q): shadows a built-in command or flag", c.Name))
	}
	if _, exists := extraCommands[c.Name]; exists {
		panic(fmt.Sprintf("app.RegisterCommand(%q): duplicate registration", c.Name))
	}
	extraCommands[c.Name] = c
}
