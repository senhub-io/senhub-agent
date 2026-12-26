package app

import (
	"fmt"
	"io"
	"os"
	"strings"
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
	fmt.Fprint(w, `Usage: agent discover [--json] [--all] [config-path]

Lists the services listening on this host and, for each, whether a probe
covers it. A verdict is one of:
  covered         a probe targets the service (not a guarantee it is reachable)
  uncovered       a probe type exists for it but none is configured
  unknown         the owning process is not visible (insufficient privilege)
  not_in_catalog  no probe is known for this port

By default services whose port no probe is known for are summarised on one line;
--all lists them. SCOPE shows "local" when a service listens only on loopback.
discover opens no connection and enables no probe. It never prints a command
line or environment variable.
`)
}

func runDiscover() {
	if code := discoverMain(os.Args[2:], os.Stdout); code != cliexit.OK {
		os.Exit(code)
	}
}

type discoverRenderOptions struct {
	jsonMode      bool
	showAll       bool
	configPresent bool
}

type discoverVerdictJSON struct {
	Program       string `json:"program,omitempty"`
	ListenAddress string `json:"listen_address,omitempty"`
	Port          uint32 `json:"port"`
	Transport     string `json:"transport"`
	LocalOnly     bool   `json:"local_only"`
	Status        string `json:"status"`
	Reason        string `json:"reason"`
	ProbeType     string `json:"probe_type,omitempty"`
}

type discoverReport struct {
	jsonHeader
	ConfigPresent  bool                  `json:"config_present"`
	UncoveredCount int                   `json:"uncovered_count"`
	Services       []discoverVerdictJSON `json:"services"`
}

func discoverMain(args []string, out io.Writer) int {
	args, jsonMode := extractJSONFlag(args)

	var configPath string
	var showAll bool
	for _, a := range args {
		switch {
		case a == "-h" || a == "--help":
			discoverUsage(out)
			return cliexit.OK
		case a == "--all":
			showAll = true
		case strings.HasPrefix(a, "--"):
			return reportFailure("discover", jsonMode, out, fmt.Errorf("discover: unknown flag %q", a))
		default:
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

	var probesCfg []configuration.ProbeConfig
	var configPresent bool
	_, statErr := os.Stat(resolved)
	switch {
	case os.IsNotExist(statErr):
		// No configuration file: everything is simply unmonitored so far.
	case statErr != nil:
		return reportFailure("discover", jsonMode, out, fmt.Errorf("discover: %w", statErr))
	default:
		zlog := zerolog.New(os.Stderr).Level(zerolog.WarnLevel)
		base := (*agentLogger.Logger)(&zlog)
		log := agentLogger.NewModuleLogger(base, "discover")
		data, err := configuration.LoadForShow(resolved, configuration.ShowResolved, log)
		if err != nil {
			return reportFailure("discover", jsonMode, out, err)
		}
		configPresent = true
		probesCfg = data.Probes
	}

	targets := discover.TargetsFromConfig(probesCfg, catalog)
	rep := discover.Classify(listeners, targets, catalog, discover.CurrentLocalHost())

	return renderDiscover(rep, discoverRenderOptions{jsonMode: jsonMode, showAll: showAll, configPresent: configPresent}, out)
}

func renderDiscover(rep discover.Report, opts discoverRenderOptions, out io.Writer) int {
	if opts.jsonMode {
		services := make([]discoverVerdictJSON, 0, len(rep.Verdicts))
		for _, v := range rep.Verdicts {
			services = append(services, discoverVerdictJSON{
				Program:       v.Program,
				ListenAddress: v.ListenAddress,
				Port:          v.Port,
				Transport:     v.Transport,
				LocalOnly:     v.LocalOnly,
				Status:        string(v.Status),
				Reason:        v.Reason,
				ProbeType:     v.ProbeType,
			})
		}
		report := discoverReport{
			jsonHeader:     newJSONHeader("discover", cliexit.OK),
			ConfigPresent:  opts.configPresent,
			UncoveredCount: rep.UncoveredCount,
			Services:       services,
		}
		if err := writeJSON(out, report); err != nil {
			return reportFailure("discover", true, out, err)
		}
		return cliexit.OK
	}

	if !opts.configPresent {
		fmt.Fprintln(out, "No configuration file found, nothing is monitored yet.")
		fmt.Fprintln(out)
	}

	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "PORT\tTRANSPORT\tSCOPE\tSTATUS\tPROGRAM\tPROBE\tDETAIL")

	skipped := 0
	for _, v := range rep.Verdicts {
		if v.Status == discover.StatusNotInCatalog && !opts.showAll {
			skipped++
			continue
		}
		scope := "-"
		if v.LocalOnly {
			scope = "local"
		}
		program := v.Program
		if program == "" {
			program = "-"
		}
		probe := v.ProbeType
		if probe == "" {
			probe = "-"
		}
		fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\t%s\t%s\n", v.Port, v.Transport, scope, v.Status, program, probe, v.Reason)
	}
	if err := tw.Flush(); err != nil {
		return reportFailure("discover", false, out, fmt.Errorf("discover: writing output: %w", err))
	}
	fmt.Fprintln(out)

	if !opts.showAll && skipped > 0 {
		fmt.Fprintf(out, "%d service(s) have no probe known for their port (use --all to list them).\n", skipped)
	}
	fmt.Fprintf(out, "%d uncovered service(s). \"covered\" means a probe targets the service, not that it is reachable.\n", rep.UncoveredCount)
	return cliexit.OK
}
