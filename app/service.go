// Service command handling - install, uninstall, start, stop, status, update
package app

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/kardianos/service"
	"golang.org/x/term"

	"senhub-agent.go/internal/agent/capability"
	"senhub-agent.go/internal/agent/cliArgs"
	"senhub-agent.go/internal/agent/selfrestart"
	agentLogger "senhub-agent.go/internal/agent/services/logger"
	"senhub-agent.go/internal/cliexit"
)

// serviceRemover is the part of service.Service removeService needs, so
// the no-unit path is testable without a service manager.
type serviceRemover interface {
	Uninstall() error
}

// removeService removes the system service and then the installed
// files, in that order and independently.
//
// The file cleanup is NOT gated on the service removal succeeding. The
// operator confirmed the removal of the whole configuration directory,
// and the absence of a service unit — removed by hand, an install that
// never completed, a unit registered under another name — is not a
// reason to leave the sealed secret store on the machine. Gating it
// meant `uninstall --yes` on such a machine printed nothing, removed
// nothing and exited 0, which reads exactly like success (#849).
func removeService(s serviceRemover, args *cliArgs.ParsedArgs, out, errOut io.Writer) error {
	err := s.Uninstall()
	if err == nil {
		fmt.Fprintln(out, "Service uninstalled successfully")
	} else {
		fmt.Fprintf(errOut, "Error removing the system service: %v\n", err)
		fmt.Fprintln(out, "Removing the installed files anyway, as confirmed.")
		fmt.Fprintln(out, "If a service registration survives, it will not start without them: remove it by hand.")
	}

	cleanupFiles(args)

	// The store the drop-in points into is gone with the configuration;
	// left behind, it would make the next unit of that name fail to start.
	if dropErr := removeCredentialsDropIn(); dropErr != nil {
		fmt.Fprintf(errOut, "Warning: %v\n", dropErr)
	}

	return err
}

// printLicenseNotice names, at install time, the two licenses the binary
// ships under. The Windows installer shows this on a page the operator
// must pass; on Linux the install is a command, so the same words are
// printed where the operator is looking. Saying "your commercial
// agreement" without naming a document is how a customer ends up unable
// to find one.
// confirmUninstall asks the operator to confirm the destructive cleanup.
// A non-terminal stdin is an error, not a "no": an automation must not
// read a removal that did not happen as success.
func confirmUninstall(in *os.File, out, errOut io.Writer) (proceed bool, code int) {
	return confirmUninstallFrom(in, term.IsTerminal(int(in.Fd())), out, errOut)
}

func confirmUninstallFrom(in io.Reader, terminal bool, out, errOut io.Writer) (proceed bool, code int) {
	fmt.Fprintln(out, "Uninstall will remove the whole agent configuration directory — agent.yaml,")
	fmt.Fprintln(out, "probes.d/, strategies.d/ AND the sealed secret store, which holds the agent")
	fmt.Fprintln(out, "key and every credential the agent sealed (database, BMC, API tokens).")
	fmt.Fprintln(out, "That is irreversible: sealed values cannot be recovered afterwards.")
	fmt.Fprintln(out, "The certs/ directory and log files/directories are removed too.")
	fmt.Fprint(out, "Proceed? [y/N] ")
	ok, interactive := confirmReader(in, terminal, errOut, "--yes")
	if ok {
		return true, cliexit.OK
	}
	if !interactive {
		fmt.Fprintln(errOut, "Error: confirmation required: rerun with --yes; nothing was removed.")
		return false, cliexit.Failure
	}
	fmt.Fprintln(out, "Uninstall cancelled; nothing was removed.")
	return false, cliexit.OK
}

func printLicenseNotice() {
	fmt.Println()
	fmt.Println("Licenses: the SenHub Agent core is open source under Apache 2.0")
	fmt.Println("  (https://github.com/senhub-io/senhub-agent). The Pro and Enterprise")
	fmt.Println("  probes are licensed commercially under the SenHub Agent license")
	fmt.Println("  agreement (https://agent.senhub.io/docs/latest/license/), drawn up in French,")
	fmt.Println("  which is its only binding version. Installing without a license file")
	fmt.Println("  runs the free tier and needs no agreement.")
}

func handleServiceCommand(command string, args *cliArgs.ParsedArgs) {
	// Build the ExecStart arguments for the installed service: pass
	// --config-path with the resolved absolute path so the service
	// finds the file regardless of working directory.
	jsonStatus := command == "status" && hasArg(jsonFlag)
	executablePath, err := os.Executable()
	if err != nil {
		if jsonStatus {
			os.Exit(reportFailure("status", true, os.Stdout, fmt.Errorf("getting executable path: %w", err)))
		}
		fmt.Fprintf(os.Stderr, "Error getting executable path: %v\n", err)
		os.Exit(cliexit.Failure)
	}
	workingDir := filepath.Dir(executablePath)

	configPath, err := cliArgs.GetAbsoluteConfigPath(args.ConfigPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error getting absolute config path: %v\n", err)
		if args.ConfigPath == "" {
			configPath = filepath.Join(workingDir, "agent-config.yaml")
		} else if !filepath.IsAbs(args.ConfigPath) {
			configPath = filepath.Join(workingDir, args.ConfigPath)
		} else {
			configPath = args.ConfigPath
		}
	}

	serviceArgs := []string{"run", "--config-path", configPath}

	if args.Verbose {
		serviceArgs = append(serviceArgs, "--verbose")
	}
	if len(args.DebugModules) > 0 {
		serviceArgs = append(serviceArgs, "--debug-modules", strings.Join(args.DebugModules, ","))
	}

	svcConfig := &service.Config{
		Name:             "senhub-agent",
		DisplayName:      "SenHub Agent",
		Description:      "SenHub Agent Service for monitoring and management",
		Executable:       executablePath,
		Arguments:        serviceArgs,
		WorkingDirectory: workingDir,
		Option: map[string]interface{}{
			"LogOutput":        true,
			"ServiceName":      "senhub-agent.service",
			"SystemdScript":    true,
			"Restart":          "always",
			"OnFailure":        "restart",
			"RecoveryActions":  []string{"restart", "restart", "restart", "restart", "none"},
			"RecoveryCallback": "",
			"ResetPeriod":      86400,
			"RestartDelay":     10000,
			"Actions":          []string{"restart"},
		},
	}

	// On Linux the installer emits the hardened unit shipped in the
	// .deb/.rpm packages (User=senhub, capabilities dropped — #223)
	// instead of an implicit root unit. `install --user root` keeps
	// the legacy root unit for operators whose probes need blanket
	// root (e.g. icmp_check raw sockets without granting CAP_NET_RAW).
	serviceUser := args.ServiceUser
	if serviceUser == "" {
		serviceUser = defaultServiceUser
	}

	// A second install on a machine that already is in the requested state
	// changes nothing: no binary copy, no unit write, no configuration
	// touch. It says so and exits with the Unchanged code, or OK under
	// --ok-if-unchanged.
	var state installState
	run := newInstallRun(command == "install" && hasArg(jsonFlag), hasArg(okIfUnchangedFlag), configPath)
	if command == "install" {
		if msg := existingServiceConflict(registeredServiceImagePath(), executablePath, hostMsiManaged()); msg != "" {
			fmt.Fprintln(os.Stderr, msg)
			os.Exit(run.finish(cliexit.Failure, errors.New("a senhub-agent service from another install is already registered")))
		}
		probe, probeErr := service.New(&program{done: make(chan bool, 1), args: args}, svcConfig)
		if probeErr == nil {
			state = detectInstallState(probe, configPath, installProbes{
				binaryCurrent:  func() bool { return installBinaryCurrent(executablePath, serviceUser) },
				unitCurrent:    func() bool { return installUnitCurrent(serviceUser, serviceArgs) },
				serviceEnabled: serviceEnabledOnHost,
			})
			if state.alreadyDone() {
				fmt.Printf("The service is already installed and the configuration is present at %s; nothing to do.\n", configPath)
				if runtime.GOOS == "linux" {
					fmt.Println("To change the installed unit use 'refresh-unit'; to change the binary use 'update'.")
				} else {
					fmt.Println("To change the binary use 'update'.")
				}
				os.Exit(run.unchanged())
			}
		}
		portErr := chooseInstallHTTPPort(args, configPath, checkDefaultHTTPPortFree)
		if portErr != nil {
			fmt.Fprintf(os.Stderr, "Error: %v; nothing was installed.\n", portErr)
			os.Exit(run.finish(cliexit.Failure, portErr))
		}
	}
	if runtime.GOOS == "linux" {
		// Never fall back to kardianos's built-in systemd script: it
		// places StartLimitInterval/StartLimitBurst in [Service], where
		// systemd does not honour them (#577), so the root unit gets a
		// corrected template too.
		systemdScript := linuxSystemdScript(serviceUser)
		if command == "install" {
			systemdScript = unitForSystemd(systemdScript, hostSystemdVersion())
		}
		svcConfig.Option["SystemdScript"] = systemdScript

		// Install the ONE binary at a root-owned system path and point
		// ExecStart there (#794). The daemon must not be able to write
		// the executable systemd runs: it is the process exposed to
		// untrusted input, and write access to its own binary is
		// persistence across restarts for whoever compromises it.
		if command == "install" {
			// The dedicated user must exist before installManagedBinary
			// chowns the staged binary to it, and before systemd
			// validates the unit's User= (#575). No-op for root.
			if userErr := ensureServiceUser(serviceUser); userErr != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", userErr)
				fmt.Fprintln(os.Stderr, "Re-run with '--user root' to install the legacy root service if a dedicated user cannot be created.")
				os.Exit(run.finish(cliexit.Failure, userErr))
			}

			// ExecStart MUST point at the installed system binary, never
			// at the installer's invocation path (which may be /tmp and
			// vanish, leaving systemd with 203/EXEC — #576). This holds
			// for the root unit as well. An install failure here is fatal:
			// a unit written with the temp path would crash-loop, which is
			// worse than aborting the install.
			binaryWasCurrent := installBinaryCurrent(executablePath, serviceUser)
			installed, err := installSystemBinary(executablePath)
			if err == nil && !binaryWasCurrent {
				run.add(installed)
			}
			if err != nil {
				fmt.Fprintf(os.Stderr, "Error: could not install the agent binary to %s: %v\n", systemBinaryDir, err)
				fmt.Fprintln(os.Stderr, "The service was NOT installed (a unit pointing at the installer's temp path would fail to start).")
				os.Exit(run.finish(cliexit.Failure, err))
			}
			svcConfig.Executable = installed
			svcConfig.WorkingDirectory = systemBinaryDir

			// A host upgrading from the pre-0.5.4 layout still carries the
			// service-user-owned second copy. Leaving it behind would leave
			// an executable the daemon can write, which is what this change
			// exists to remove. Cleanup failure is reported, not fatal: the
			// unit already points at the system binary, so the host is in
			// the right shape and an orphan file is untidy, not dangerous.
			if err := removeLegacyManagedBinary(); err != nil {
				fmt.Fprintf(os.Stderr, "Warning: %v\n", err)
				fmt.Fprintf(os.Stderr, "Remove %s by hand: it is no longer executed, but it is writable by the service user.\n", legacyManagedBinaryDir)
			}
		}
	}

	prg := &program{
		done: make(chan bool, 1),
		args: args,
	}

	s, err := service.New(prg, svcConfig)
	if err != nil {
		if jsonStatus {
			os.Exit(reportFailure("status", true, os.Stdout, err))
		}
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(cliexit.Failure)
	}

	switch command {
	case "install":
		// A service already registered is reconciled, not re-installed:
		// the service manager refuses to install over an existing unit,
		// and what is wrong (a drifted unit, a disabled service) is
		// fixed in place. Nothing is restarted either way.
		if state.serviceInstalled && (runtime.GOOS == "linux" || runtime.GOOS == "windows") {
			var reconciled []string
			reconciled, err = reconcileInstalledServiceOnHost(serviceUser, serviceArgs)
			run.add(reconciled...)
			if err == nil {
				fmt.Println("Service already installed; its unit and boot enablement now match this install.")
				if len(reconciled) > 0 {
					fmt.Println("Restart the service to apply a changed unit: senhub-agent restart")
				}
			}
		} else {
			err = s.Install()
			if err == nil {
				run.add("service " + installServiceName)
				fmt.Println("Service installed successfully")
				if recErr := applyRecoveryAfterInstall(); recErr != nil {
					fmt.Fprintf(os.Stderr, "Warning: the service recovery actions could not be set: %v\n", recErr)
				}
			}
		}
		if err == nil {
			printSyscallFilterNotice()
			printLicenseNotice()

			// A fresh configuration is about to be written: say now if
			// its HTTP port is already taken, while the operator is
			// still reading. The service would otherwise start, log
			// one line and answer nothing.
			if _, statErr := os.Stat(configPath); os.IsNotExist(statErr) {
				bindAddress, port := defaultHTTPBindAddress, args.HttpPort
				if port == 0 {
					port = defaultHTTPPort
				}
				if args.EnableHttps {
					bindAddress, port = "0.0.0.0", args.HttpsPort
				}
				if portErr := checkHTTPPortFree(bindAddress, port); portErr != nil {
					fmt.Fprintln(os.Stderr, takenPortWarning(portErr, bindAddress, port, configPath))
				}
			}

			// Always generate the local configuration at install time
			if written, err := generateConfigurationWritten(args, configPath, generateConfiguration); err != nil {
				fmt.Fprintf(os.Stderr, "Warning: Failed to generate configuration: %v\n", err)
			} else {
				run.add(written...)
				if len(written) > 0 {
					fmt.Printf("Configuration generated: %s\n", configPath)
				} else {
					fmt.Printf("Configuration already present, unchanged: %s\n", configPath)
				}
				if args.HttpPortInsteadOf != 0 {
					fmt.Println(replacedPortNotice(args.HttpPortInsteadOf, args.HttpPort, defaultHTTPBindAddress, configPath))
				}
				if args.EnableHttps {
					fmt.Printf("HTTPS certificates generated in %s\n", filepath.Join(filepath.Dir(configPath), "certs"))
				}
				// The console opens with the administration key, which the
				// service generates at its first start: an address built
				// here, on the agent key, could never be opened.
				exe := svcConfig.Executable
				if exe == "" {
					exe = os.Args[0]
				}
				fmt.Printf("\nOnce the service has started, open the console with:\n    %s console\n(or '%s console --print' for its address)\n", exe, exe)
			}

			// The installer runs as root but the daemon does not; the
			// generated 0600 config (and certs/logs) must belong to
			// the service user or the first start fails on a read.
			if chownErr := chownServiceTree(serviceUser, configPath, args.EnableHttps); chownErr != nil {
				fmt.Fprintf(os.Stderr, "Warning: failed to hand install files to user %q: %v\n", serviceUser, chownErr)
				fmt.Printf("Fix manually with: chown %s:%s %s (and the log/certs directories the install created)\n", serviceUser, serviceUser, configPath)
			}

			// A reinstall over a sealed systemd-creds store must come
			// back able to read it.
			followCredentialStore(configPath)

			fmt.Print(installedHint(svcConfig.Executable))
		}
	case "uninstall":
		// Confirm the destructive cleanup BEFORE touching the running
		// service. Answering "n" (or a non-TTY stdin, which resolves to
		// abort) must leave monitoring exactly as it was — running, config
		// and certs and logs intact. Stopping first and prompting after
		// left the service DOWN on a cancelled uninstall; --yes skips the
		// prompt for unattended removal. Without a terminal and without
		// --yes the command fails instead of looking like a user's "no".
		if !args.Yes {
			if proceed, code := confirmUninstall(os.Stdin, os.Stdout, os.Stderr); !proceed {
				if code != cliexit.OK {
					os.Exit(code)
				}
				return
			}
		}

		// Confirmed: stop a running service before removing it.
		status, err := s.Status()
		if err == nil && status == service.StatusRunning {
			fmt.Println("Stopping service before uninstall...")
			err = s.Stop()
			if err != nil {
				fmt.Fprintf(os.Stderr, "Error stopping service: %v\n", err)
				os.Exit(cliexit.Failure)
			}
			time.Sleep(2 * time.Second)
		}

		if removeService(s, args, os.Stdout, os.Stderr) != nil {
			os.Exit(cliexit.Failure)
		}
	case "start":
		// Heal a pre-0.2.x Windows registration whose command line
		// lacks the `run` subcommand before attempting the start —
		// otherwise the binary prints usage, exits, and the SCM
		// reports a connect timeout (#309).
		migrateLegacyServiceRegistration()
		err = s.Start()
		if err == nil {
			fmt.Println("Service started successfully")
		}
	case "stop":
		err = s.Stop()
		if err == nil {
			fmt.Println("Service stopped successfully")
		}
	case "restart":
		// First check if service is running
		status, statusErr := s.Status()
		if statusErr != nil {
			fmt.Fprintf(os.Stderr, "Error checking service status: %v\n", statusErr)
			os.Exit(cliexit.Failure)
		}

		fmt.Printf("Current service status: %s\n", getServiceStatusText(status))

		// Stop the service if it's running
		if status == service.StatusRunning {
			fmt.Println("Stopping service...")
			err = s.Stop()
			if err != nil {
				fmt.Fprintf(os.Stderr, "Error stopping service: %v\n", err)
				os.Exit(cliexit.Failure)
			}

			// Wait and verify the service has stopped
			fmt.Println("Waiting for service to stop...")
			maxWaitTime := 10 * time.Second
			waitInterval := 500 * time.Millisecond
			elapsed := time.Duration(0)

			for elapsed < maxWaitTime {
				time.Sleep(waitInterval)
				elapsed += waitInterval

				currentStatus, _ := s.Status()
				if currentStatus == service.StatusStopped {
					fmt.Println("Service stopped successfully")
					break
				}

				if elapsed >= maxWaitTime {
					fmt.Println("Warning: Service may not have stopped completely, proceeding anyway...")
				}
			}
		} else if status == service.StatusStopped {
			fmt.Println("Service is already stopped")
		}

		// Start the service
		fmt.Println("Starting service...")
		migrateLegacyServiceRegistration() // see the "start" case (#309)
		err = s.Start()
		if err == nil {
			fmt.Println("Service restarted successfully")

			// Verify the service started
			time.Sleep(1 * time.Second)
			finalStatus, _ := s.Status()
			fmt.Printf("Final service status: %s\n", getServiceStatusText(finalStatus))
		}
	case "status":
		if code := runStatus(s, args, jsonStatus, os.Stdout); code != cliexit.OK {
			os.Exit(code)
		}
	case "run":
		// The agent expects to find its YAML configuration on disk; the
		// install path generates a default one if missing, so a
		// missing file here means run was invoked before install.
		//
		// We check the RESOLVED path (configPath), not args.ConfigPath
		// — the latter is empty when the operator runs `agent run`
		// with no --config-path flag, and os.Stat("") always returns
		// ENOENT, which would reject a perfectly valid install at the
		// OS-canonical location.
		if _, err := os.Stat(configPath); os.IsNotExist(err) {
			fmt.Fprintf(os.Stderr, "Error: Configuration file not found: %s\n", configPath)
			fmt.Printf("\nInstall the agent first to generate the configuration:\n")
			fmt.Printf("    %s install\n", os.Args[0])
			fmt.Printf("\nThen you can run the agent:\n")
			fmt.Printf("    %s run\n", os.Args[0])
			os.Exit(cliexit.Failure)
		}

		// Pin the resolved absolute path so every downstream consumer
		// (logger, LocalConfiguration) sees the same file the
		// existence check above validated.
		args.ConfigPath = configPath
		runAgent(args)
		return
	}

	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(run.finish(cliexit.Failure, err))
	}
	if command == "install" {
		run.finish(cliexit.OK, nil)
	}
}

func runAgent(args *cliArgs.ParsedArgs) {
	// Create logger early for better logging
	appLogger := agentLogger.NewLogger(args)

	// Only the daemon holds the capabilities its unit grants; a CLI
	// command has nothing to keep from its children.
	if err := capability.ClearAmbient(); err != nil {
		appLogger.Warn().Err(err).Msg("commands the agent launches may inherit its capabilities")
	}

	if args.Verbose {
		appLogger.Debug().Msg("Verbose logging enabled")
	}

	svcConfig := &service.Config{
		Name:        "SenHubService",
		DisplayName: "SenHub Agent Service",
		Description: "SenHub Agent Service for monitoring and management",
	}

	prg := &program{
		done: make(chan bool, 1),
		args: args,
	}

	s, err := service.New(prg, svcConfig)
	if err != nil {
		fatalf("%v", err)
	}

	svcLogger, err := s.Logger(nil)
	if err != nil {
		appLogger.Error().Err(err).Msg("Failed to create service logger")
		os.Exit(cliexit.Failure)
	}

	restart := restartAgentProcess(prg, appLogger)
	installDiagnosticSources(s, args, appLogger)

	// Interactive mode (run command or direct execution)
	if service.Interactive() {
		appLogger.Info().Msg("Running in interactive mode")
		selfrestart.Install(supervisedLinux, restart)

		// Start agent directly
		if err := prg.Start(s); err != nil {
			appLogger.Error().Err(err).Msg("Failed to start agent")
			os.Exit(cliexit.Failure)
		}

		// Setup signal handling
		sigChan := make(chan os.Signal, 1)
		signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)

		go func() {
			sig := <-sigChan
			appLogger.Info().Str("signal", sig.String()).Msg("Received signal, initiating shutdown")
			if err := prg.Stop(s); err != nil {
				appLogger.Error().Err(err).Msg("Error stopping service")
			}
		}()

		// Wait for completion
		<-prg.done
		appLogger.Info().Msg("Agent stopped")
		return
	}

	// Normal service mode
	//
	// The agent runs as LocalSystem and can repair a recovery policy left
	// behind by the MSI or an older installer: without the non-crash flag
	// the SCM does not restart a clean exit with an error code.
	recoveryOK := ensureServiceRecovery(appLogger)
	if runtime.GOOS == "windows" {
		selfrestart.Install(supervisedWindowsService(recoveryOK), restart)
	} else {
		selfrestart.Install(supervisedLinux, restart)
	}

	if err := svcLogger.Info("Starting service"); err != nil {
		appLogger.Warn().Err(err).Msg("Failed to log service start message")
	}
	if err := s.Run(); err != nil {
		if logErr := svcLogger.Error("Error running service: ", err); logErr != nil {
			appLogger.Warn().Err(logErr).Msg("Failed to log service error")
		}
		appLogger.Error().Err(err).Msg("Service failed to run")
		os.Exit(cliexit.Failure)
	}
}

func getServiceStatusText(status service.Status) string {
	switch status {
	case service.StatusUnknown:
		return "Unknown"
	case service.StatusRunning:
		return "Running"
	case service.StatusStopped:
		return "Stopped"
	default:
		return fmt.Sprintf("Unknown Status (%d)", int(status))
	}
}
