package app

import (
	"fmt"
	"io"
	"os"
	"text/tabwriter"

	"github.com/rs/zerolog"

	"senhub-agent.go/internal/agent/services/configuration"
	"senhub-agent.go/internal/agent/services/discover"
	agentLogger "senhub-agent.go/internal/agent/services/logger"
	"senhub-agent.go/internal/cliexit"
)

func init() {
	RegisterCommand(ExtraCommand{Name: "discover", ReadOnly: true, Run: runDiscover, Usage: discoverUsage})
}

func discoverUsage(w io.Writer) {
	fmt.Fprint(w, `Usage: agent discover [--json] [config-path]

Lists the services listening on this host and, for each, whether a probe
covers it. A verdict is one of:
  covered         a probe targets the service (not a guarantee it is reachable)
  uncovered       a probe type exists for it but none is configured
  unknown         the owning process is not visible (insufficient privilege)
  not_in_catalog  no probe type exists for this service

discover opens no connection and enables no probe. It never prints a command
line or environment variable.
`)
}

func runDiscover() {
	if code := discoverMain(os.Args[2:], os.Stdout); code != cliexit.OK {
		os.Exit(code)
	}
}

// discoverMain parses flags, gathers the inputs and renders. Flag parsing and
// --help happen before any I/O, so they are testable.
func discoverMain(args []string, out io.Writer) int {
	args, jsonMode := extractJSONFlag(args)

	configPath := ""
	for _, a := range args {
		switch a {
		case "-h", "--help":
			discoverUsage(out)
			return cliexit.OK
		default:
			if len(a) > 2 && a[:2] == "--" {
				return reportFailure("discover", jsonMode, out, fmt.Errorf("discover: unknown flag %q", a))
			}
			configPath = a
		}
	}

	catalog := discover.CatalogFromRegistry()

	listeners, err := discover.ReadListeners()
	if err != nil {
		return reportFailure("discover", jsonMode, out, fmt.Errorf("discover: reading listeners: %w", err))
	}

	resolved, _, err := resolveCLIConfigPath(configPath)
	if err != nil {
		return reportFailure("discover", jsonMode, out, err)
	}

	zlog := zerolog.New(os.Stderr).Level(zerolog.WarnLevel)
	base := (*agentLogger.Logger)(&zlog)
	log := agentLogger.NewModuleLogger(base, "discover")

	data, err := configuration.LoadForShow(resolved, configuration.ShowResolved, log)
	if err != nil {
		return reportFailure("discover", jsonMode, out, err)
	}

	targets := discover.TargetsFromConfig(data.Probes, catalog)
	rep := discover.Classify(listeners, targets, catalog)

	return renderDiscover(rep, jsonMode, out)
}

// renderDiscover writes the report as text (default) or JSON. Pure: it only
// writes to out from the given report.
func renderDiscover(rep discover.Report, jsonMode bool, out io.Writer) int {
	if jsonMode {
		type discoverVerdictJSON struct {
			Program       string `json:"program,omitempty"`
			ListenAddress string `json:"listen_address,omitempty"`
			Port          uint32 `json:"port"`
			Transport     string `json:"transport"`
			Status        string `json:"status"`
			Reason        string `json:"reason"`
			ProbeType     string `json:"probe_type,omitempty"`
		}
		type discoverReport struct {
			jsonHeader
			UncoveredCount int                   `json:"uncovered_count"`
			Services       []discoverVerdictJSON `json:"services"`
		}
		report := discoverReport{
			jsonHeader:     newJSONHeader("discover", cliexit.OK),
			UncoveredCount: rep.UncoveredCount,
			Services:       make([]discoverVerdictJSON, 0, len(rep.Verdicts)),
		}
		for _, v := range rep.Verdicts {
			report.Services = append(report.Services, discoverVerdictJSON{
				Program:       v.Program,
				ListenAddress: v.ListenAddress,
				Port:          v.Port,
				Transport:     v.Transport,
				Status:        string(v.Status),
				Reason:        v.Reason,
				ProbeType:     v.ProbeType,
			})
		}
		if err := writeJSON(out, report); err != nil {
			return reportFailure("discover", true, out, err)
		}
		return cliexit.OK
	}

	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "PORT\tTRANSPORT\tSTATUS\tPROGRAM\tPROBE\tDETAIL")
	for _, v := range rep.Verdicts {
		program := v.Program
		if program == "" {
			program = "-"
		}
		probe := v.ProbeType
		if probe == "" {
			probe = "-"
		}
		fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\t%s\n", v.Port, v.Transport, v.Status, program, probe, v.Reason)
	}
	tw.Flush()
	fmt.Fprintf(out, "\n%d uncovered service(s). \"covered\" means a probe targets the service, not that it is reachable.\n", rep.UncoveredCount)
	return cliexit.OK
}
