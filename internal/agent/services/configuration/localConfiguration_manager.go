// senhub-agent/internal/agent/services/configuration/localConfiguration_manager.go
package configuration

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"senhub-agent.go/internal/agent/cliArgs"
	"senhub-agent.go/internal/agent/services/datadir"
	"senhub-agent.go/internal/agent/services/extension"
)

// Configuration Management - Loading, creation, validation, and TLS generation

func (lc *LocalConfiguration) loadOrCreateConfiguration() error {
	// Runs before any file is written so the admin key and sealed secrets
	// never land under the inherited %ProgramData% ACL; on an existing
	// install it repairs the ACL left by earlier versions.
	if err := datadir.Secure(filepath.Dir(lc.configPath), lc.logger); err != nil {
		lc.logger.Warn().Err(err).Str("dir", filepath.Dir(lc.configPath)).Msg("Could not restrict data directory ACL")
	}

	if _, err := os.Stat(lc.configPath); os.IsNotExist(err) {
		lc.logger.Info().Msgf("Configuration file not found, creating default: %s", lc.configPath)
		return lc.createDefaultConfiguration()
	}

	lc.logger.Info().Msgf("Loading configuration from: %s", lc.configPath)
	return lc.loadConfiguration()
}

// loadConfiguration loads configuration from disk.
//
// Since Sprint A this delegates to LoadFromDisk which transparently
// handles both the legacy monolithic agent-config.yaml AND the new
// multi-file layout (agent.yaml + probes.d/ + strategies.d/),
// applying ${env:..} / ${file:..} substitution on the merged result.
// Backward compatibility for existing single-file installs is
// preserved by content-based detection inside LoadFromDisk — no
// operator action needed to keep an older config working.
func (lc *LocalConfiguration) loadConfiguration() error {
	return lc.loadConfigurationFor(false)
}

func (lc *LocalConfiguration) loadConfigurationFor(restoring bool) error {
	// Ensure install-default fragments exist before this load reads probes.d.
	// The call is a no-op for a legacy monolithic configuration.
	EnsureDefaultProbeFragments(lc.configPath, lc.logger, DefaultFragmentOptions{})

	config, err := LoadFromDisk(lc.configPath, lc.logger)
	if err != nil {
		return err // already wrapped with the offending path
	}

	// Check config version
	configVersion := config.ConfigVersion
	if configVersion == 0 {
		// No version field = version 1 format (legacy)
		lc.logger.Warn().Msg("Configuration has no version field, assuming version 1 (legacy format)")
		configVersion = 1
		config.ConfigVersion = 1
	}

	// Validate configuration version compatibility
	if err := ValidateConfigVersion(configVersion); err != nil {
		// Generate compatibility report
		report := CheckCompatibility(configVersion)
		lc.logger.Error().
			Int("config_version", configVersion).
			Int("expected_version", CurrentConfigVersion).
			Str("agent_version", cliArgs.Version).
			Msg(FormatCompatibilityReport(report))
		return fmt.Errorf("incompatible configuration version: %w", err)
	}

	// Log version info
	lc.logger.Info().
		Int("config_version", configVersion).
		Int("current_version", CurrentConfigVersion).
		Bool("needs_migration", NeedsMigration(configVersion)).
		Msg("Configuration version check completed")

	// Fix YAML interface conversion issues
	config = lc.fixYAMLTypes(config)

	// Every service of the agent started with the key in force, so taking another one on a reload
	// would split the agent's identity between them until the restart.
	keyHeldBack := false
	if keyInForce := lc.snapshot().Agent.Key; keyInForce != "" &&
		config.Agent.Key != "" && config.Agent.Key != keyInForce {
		// An empty file key must still reach validation and be rejected.
		config.Agent.Key = keyInForce
		keyHeldBack = true
	}

	lc.refusals.replace(applyOverlays(&config, lc.configPath, lc.refusals.last()))

	// Validate configuration
	if err := ValidateConfiguration(&config); err != nil {
		notifyOverlaysLoaded(false)
		return fmt.Errorf("invalid configuration: %w", err)
	}
	if err := lc.checkOutputKept(&config, restoring); err != nil {
		notifyOverlaysLoaded(false)
		return fmt.Errorf("invalid configuration: %w", err)
	}

	lc.storeData(config)
	notifyOverlaysLoaded(true)
	lc.announceOutputs()

	if lc.agentKeyHeld.Swap(keyHeldBack) != keyHeldBack {
		if keyHeldBack {
			lc.logger.Warn().Msg("The agent key in the configuration file changed; the new key is not in force, restart the agent to apply it")
		} else {
			lc.logger.Info().Msg("The agent key in the configuration file matches the key in force again; no restart needed")
		}
	}

	if !lc.agentKeyHeld.Load() {
		lc.logger.Info().Msg("Configuration loaded successfully")
	}
	return nil
}

// createDefaultConfiguration writes a fresh multi-file configuration
// layout: `agent.yaml` (globals only) next to the configured config
// path, plus sibling `probes.d/00-host.yaml` (default host probes)
// and `strategies.d/00-http.yaml` (default HTTP strategy).
//
// Pre-0.2.x the install path wrote a monolithic agent-config.yaml
// with everything inline. The multi-file layout is the supported
// default from 0.2.x onward — operators can drop fragments into the
// `.d/` directories without editing the central file. Legacy
// monolithic configs are still LOADED transparently by loader.go's
// auto-detection; only the install-time *writer* has switched.
//
// The agent key is always freshly generated (UUID v4). Pre-0.2.0
// the caller could seed it via --authentication-key; that flag was
// removed with the legacy remote-config loader.
func (lc *LocalConfiguration) createDefaultConfiguration() error {
	agentKey, err := lc.generateAgentKey()
	if err != nil {
		return fmt.Errorf("failed to generate agent key: %w", err)
	}

	// The administration key is generated here too, and is deliberately
	// NOT the agent key. The agent key is what a monitoring tool is
	// given to read this agent and travels in the URL path; this one
	// opens the console, the configuration API, the log levels and the
	// cache. Both are sealed into the OS store by the same pass.
	adminKey, err := lc.generateAgentKey()
	if err != nil {
		return fmt.Errorf("failed to generate administration key: %w", err)
	}

	configDir := filepath.Dir(lc.configPath)
	probesDir := filepath.Join(configDir, "probes.d")
	strategiesDir := filepath.Join(configDir, "strategies.d")

	for _, dir := range []string{configDir, probesDir, strategiesDir} {
		if err := os.MkdirAll(dir, 0750); err != nil {
			return fmt.Errorf("failed to create directory %s: %w", dir, err)
		}
	}

	// 1. agent.yaml — globals only.
	agentYAML, err := lc.generateAgentYAML(agentKey)
	if err != nil {
		return fmt.Errorf("failed to generate agent.yaml: %w", err)
	}
	if err := os.WriteFile(lc.configPath, agentYAML, 0600); err != nil {
		return fmt.Errorf("failed to write agent.yaml: %w", err)
	}

	// 2. probes.d/00-host.yaml — default host probes.
	probesPath := filepath.Join(probesDir, "00-host.yaml")
	if err := os.WriteFile(probesPath, []byte(HostProbesFragmentTemplate), 0600); err != nil {
		return fmt.Errorf("failed to write %s: %w", probesPath, err)
	}

	// 3. strategies.d/00-http.yaml — default HTTP strategy.
	httpPath := filepath.Join(strategiesDir, "00-http.yaml")
	httpYAML := lc.generateHTTPStrategyFragment(adminKey)
	if err := os.WriteFile(httpPath, []byte(httpYAML), 0600); err != nil {
		return fmt.Errorf("failed to write %s: %w", httpPath, err)
	}

	// 4. Platform default fragments (05-services.yaml and, on Linux
	// Docker hosts, 06-swarm.yaml). Best-effort: write failures are
	// logged by the function and do not stop a fresh install.
	EnsureDefaultProbeFragments(lc.configPath, lc.logger, DefaultFragmentOptions{})

	// Populate the in-memory data so the rest of Start() works without
	// re-reading the files we just wrote.
	lc.storeData(LocalConfigurationData{
		ConfigVersion: CurrentConfigVersion,
		Agent: LocalAgentConfig{
			Key: agentKey,
		},
		Storage:    lc.createDefaultStorageConfig(),
		Probes:     lc.createDefaultProbesConfig(),
		AutoUpdate: lc.createDefaultAutoUpdateConfig(),
		Cache:      lc.createDefaultCacheConfig(),
	})

	lc.logger.Info().
		Str("agent_yaml", lc.configPath).
		Str("probes_d", probesDir).
		Str("strategies_d", strategiesDir).
		Msg("Default multi-file configuration created")

	// A supplied pair is used as it is: generating a self-signed one
	// beside it would write files nothing reads and suggest the agent
	// serves them.
	if lc.args.EnableHttps && (lc.args.CertFile == "" || lc.args.KeyFile == "") {
		if err := lc.generateTLSCertificates(); err != nil {
			lc.logger.Warn().Err(err).Msg("Failed to generate TLS certificates")
		}
	}

	return nil
}

// generateAgentYAML renders the globals-only top-level file for a
// fresh install. The TLS knobs go into the HTTP strategy fragment
// (generateHTTPStrategyFragment), not here — agent.yaml is strictly
// globals.
func (lc *LocalConfiguration) generateAgentYAML(agentKey string) ([]byte, error) {
	autoUpdate := lc.createDefaultAutoUpdateConfig()
	cache := lc.createDefaultCacheConfig()

	agentVersion := "unknown"
	if lc.args != nil && lc.args.Version != "" {
		agentVersion = lc.args.Version
	}
	timestamp := time.Now().Format("2006-01-02 15:04:05 MST")

	out := fmt.Sprintf(AgentYAMLTemplate,
		CurrentConfigVersion,
		agentVersion,
		timestamp,
		CurrentConfigVersion,
		agentKey,
		LicenseDocumentationTemplate,
		autoUpdate.Enabled,
		autoUpdate.IncludeBeta,
		autoUpdate.URL,
		cache.RetentionMinutes,
	)
	return []byte(out), nil
}

// generateHTTPStrategyFragment renders the default HTTP strategy
// fragment (strategies.d/00-http.yaml). When --enable-https is set,
// the strategy gets a TLS block + flips to the HTTPS port. The bind
// address is unaffected: loopback unless the operator chose another.
func (lc *LocalConfiguration) generateHTTPStrategyFragment(adminKey string) string {
	port := lc.defaultHTTPPort()
	bindAddress := "127.0.0.1"
	if lc.args != nil && lc.args.HttpBindAddress != "" {
		bindAddress = lc.args.HttpBindAddress
	}
	tlsSection := ""

	if lc.args != nil && lc.args.EnableHttps {
		port = lc.args.HttpsPort

		// A certificate the operator supplied wins over the self-signed
		// pair. It used to be parsed and then read by nobody, so
		// `install --enable-https --cert-file ... --key-file ...` served
		// the generated certificate instead: a browser warning on a host
		// where a CA-signed pair had been provided, and nothing in the
		// logs saying why (#867).
		certsDir := filepath.Join(filepath.Dir(lc.configPath), "certs")
		certPath := filepath.Join(certsDir, "agent-cert.pem")
		keyPath := filepath.Join(certsDir, "agent-key.pem")
		if lc.args.CertFile != "" && lc.args.KeyFile != "" {
			certPath, keyPath = lc.args.CertFile, lc.args.KeyFile
		}
		// Escape backslashes for Windows paths.
		certPathYAML := strings.ReplaceAll(certPath, "\\", "\\\\")
		keyPathYAML := strings.ReplaceAll(keyPath, "\\", "\\\\")

		tlsSection = "  tls:\n" +
			"    enabled: true\n" +
			"    min_tls_version: \"" + lc.args.MinTlsVersion + "\"\n" +
			"    cert_file: \"" + certPathYAML + "\"\n" +
			"    key_file: \"" + keyPathYAML + "\"\n"
	}

	// Every endpoint answers from the start. The listen address and the
	// keys are what restrict access, not this list: on loopback nobody
	// else can read them, and each route but /health needs a key.
	// Leaving one out only added a step to every deployment.
	endpointsCSV := `"prtg", "web", "nagios", "prometheus"`
	rendered := fmt.Sprintf(HTTPStrategyFragmentTemplate, port, bindAddress, endpointsCSV, adminKey, tlsSection)
	if lc.args != nil && !lc.args.EnableHttps && lc.args.HttpPortInsteadOf > 0 {
		portLine := fmt.Sprintf("  port: %d\n", port)
		note := chosenHTTPPortNote(lc.args.HttpPortInsteadOf, port)
		rendered = strings.Replace(rendered, portLine, portLine+note+"\n", 1)
	}
	return rendered
}

// generateAgentKey creates a unique agent key
func (lc *LocalConfiguration) generateAgentKey() (string, error) {
	key, err := NewAgentKey()
	if err != nil {
		return "", err
	}
	lc.logger.Info().Msg("Generated agent key (UUID)")
	return key, nil
}

// createDefaultStorageConfig creates default storage configuration
// defaultHTTPPort is the plain-HTTP port a fresh configuration listens
// on: the one the installer asked for, else 8080.
func (lc *LocalConfiguration) defaultHTTPPort() int {
	if lc.args != nil && lc.args.HttpPort > 0 {
		return lc.args.HttpPort
	}
	return 8080
}

func (lc *LocalConfiguration) createDefaultStorageConfig() []StorageConfig {
	httpParams := map[string]interface{}{
		"port":         lc.defaultHTTPPort(),
		"bind_address": "127.0.0.1",
		"endpoints":    []string{"prtg", "web", "nagios", "prometheus"},
	}

	// Add TLS configuration if HTTPS is enabled
	if lc.args.EnableHttps {
		httpParams["port"] = lc.args.HttpsPort

		tlsConfig := TLSConfig{
			Enabled:       true,
			MinTlsVersion: lc.args.MinTlsVersion,
		}

		httpParams["tls"] = tlsConfig
	}

	return []StorageConfig{
		{
			Name:   "http",
			Params: httpParams,
		},
	}
}

// createDefaultProbesConfig creates the default probes present on a
// fresh install for the current platform.
func (lc *LocalConfiguration) createDefaultProbesConfig() []ProbeConfig {
	probes := []ProbeConfig{
		{
			Name:   "cpu", // Display name
			Type:   "cpu", // Probe type
			Params: map[string]interface{}{"interval": 30},
		},
		{
			Name:   "memory", // Display name
			Type:   "memory", // Probe type
			Params: map[string]interface{}{"interval": 30},
		},
		{
			Name:   "network", // Display name
			Type:   "network", // Probe type
			Params: map[string]interface{}{"interval": 60},
		},
		{
			Name:   "logicaldisk", // Display name
			Type:   "logicaldisk", // Probe type
			Params: map[string]interface{}{"interval": 30},
		},
	}

	if strings.EqualFold(os.Getenv(defaultProbesEnv), "off") {
		return probes
	}
	for _, spec := range defaultFragmentSpecs(DefaultFragmentOptions{}) {
		if !spec.enabled {
			continue
		}
		probes = append(probes, ProbeConfig{
			Name:   spec.name,
			Type:   spec.probeType,
			Params: map[string]interface{}{"interval": 60},
		})
	}

	return probes
}

// createDefaultAutoUpdateConfig creates default auto-update configuration
func (lc *LocalConfiguration) createDefaultAutoUpdateConfig() *AutoUpdateConfig {
	enabled := false
	if lc.args != nil && lc.args.AutoUpdate != nil {
		enabled = *lc.args.AutoUpdate
	}
	return &AutoUpdateConfig{
		Enabled:     enabled,
		IncludeBeta: false,
		URL:         "https://eu-west-1.intake.senhub.io",
	}
}

// createDefaultCacheConfig creates default cache configuration
func (lc *LocalConfiguration) createDefaultCacheConfig() *CacheConfig {
	return &CacheConfig{
		RetentionMinutes: 5, // Default 5 minutes retention
	}
}

// fixYAMLTypes converts map[interface{}]interface{} to map[string]interface{}
// This is needed because yaml.v2 unmarshals into map[interface{}]interface{}
// but Go JSON expects map[string]interface{}
func (lc *LocalConfiguration) fixYAMLTypes(config LocalConfigurationData) LocalConfigurationData {
	return normalizeYAMLTypes(config)
}

// normalizeYAMLTypes rewrites every map yaml.v2 keyed by interface{} into
// the string-keyed map the rest of the agent (and encoding/json) expects:
// strategy params, probe params and the probe governance block, which
// nests maps the same way. It runs in the loader so every reader of a
// configuration gets the same shapes, not only the running agent.
func normalizeYAMLTypes(config LocalConfigurationData) LocalConfigurationData {
	config.Extensions = claimedBlocks(config.Extensions)
	if config.Governance != nil {
		if converted, ok := convertMapTypes(config.Governance).(map[string]interface{}); ok {
			config.Governance = converted
		}
	}
	for i, storage := range config.Storage {
		if converted, ok := convertMapTypes(storage.Params).(map[string]interface{}); ok {
			config.Storage[i].Params = converted
		}
	}
	for i, probe := range config.Probes {
		if converted, ok := convertMapTypes(probe.Params).(map[string]interface{}); ok {
			config.Probes[i].Params = converted
		}
		if probe.Governance != nil {
			if converted, ok := convertMapTypes(probe.Governance).(map[string]interface{}); ok {
				config.Probes[i].Governance = converted
			}
		}
	}
	return config
}

// convertMapTypes recursively converts map[interface{}]interface{} to map[string]interface{}
func convertMapTypes(input interface{}) interface{} {
	switch v := input.(type) {
	case map[interface{}]interface{}:
		result := make(map[string]interface{})
		for key, value := range v {
			if keyStr, ok := key.(string); ok {
				result[keyStr] = convertMapTypes(value)
			}
		}
		return result
	case map[string]interface{}:
		result := make(map[string]interface{})
		for key, value := range v {
			result[key] = convertMapTypes(value)
		}
		return result
	case []interface{}:
		result := make([]interface{}, len(v))
		for i, item := range v {
			result[i] = convertMapTypes(item)
		}
		return result
	default:
		return v
	}
}

// ValidateConfiguration is the set of conditions under which the agent
// refuses to load a configuration. It is exported so that `config check`
// can be held to it: a validator that passes what the loader refuses is
// wrong.
func ValidateConfiguration(config *LocalConfigurationData) error {
	if config == nil {
		return fmt.Errorf("configuration cannot be nil")
	}

	// Validate agent config
	if config.Agent.Key == "" {
		return fmt.Errorf("agent key cannot be empty")
	}

	// Validate storage config
	if len(config.Storage) == 0 && KeptReachableBy(*config) == "" {
		return extension.ErrNoOutput
	}

	for _, storage := range config.Storage {
		if storage.Name == "" {
			return fmt.Errorf("storage strategy name cannot be empty")
		}
	}

	// Validate probes config (version 2 format requires both 'name' and 'type')
	for i, probe := range config.Probes {
		if probe.Name == "" {
			return fmt.Errorf("probe %d: name cannot be empty", i)
		}
		if probe.Type == "" {
			return fmt.Errorf("probe %d (%s): type cannot be empty - configuration migration may be needed", i, probe.Name)
		}
	}

	return nil
}

// EnsureSelfSignedCert writes a self-signed pair at the given paths if
// either is missing, and does nothing if both are already there.
//
// It exists because "tls.enabled: true" with no certificate was a silent
// outage: the listener could not start, and an operator who had asked for
// TLS got no console, no PRTG endpoint and no Nagios endpoint while the
// service still reported healthy (#879). Refusing to start was correct and
// still is when the operator named their own files — a missing file at a
// path they chose is a mistake to report, not to paper over. This is for
// the case where they named nothing.
//
// The pair goes next to the configuration for the reason generateTLSCertificates
// already records: a hardened unit runs with ProtectHome=true, and anything
// written under a home directory is unreadable by the service user.
func EnsureSelfSignedCert(certPath, keyPath string, hosts []string) error {
	_, certErr := os.Stat(certPath)
	_, keyErr := os.Stat(keyPath)
	if certErr == nil && keyErr == nil {
		return nil
	}

	if err := os.MkdirAll(filepath.Dir(certPath), 0750); err != nil {
		return fmt.Errorf("creating the certificate directory %s: %w", filepath.Dir(certPath), err)
	}

	certPEM, keyPEM, err := SelfSignedPEM(hosts)
	if err != nil {
		return fmt.Errorf("generating a self-signed certificate: %w", err)
	}
	if err := os.WriteFile(certPath, certPEM, 0600); err != nil {
		return fmt.Errorf("writing %s: %w", certPath, err)
	}
	if err := os.WriteFile(keyPath, keyPEM, 0600); err != nil {
		return fmt.Errorf("writing %s: %w", keyPath, err)
	}
	return nil
}

// generateTLSCertificates generates certificates for HTTPS (always when HTTPS enabled)
func (lc *LocalConfiguration) generateTLSCertificates() error {
	if !lc.args.EnableHttps {
		return nil // Skip if HTTPS disabled
	}

	lc.logger.Info().Msg("Generating TLS certificates (replace with your own if needed)")

	// Certs live next to the config, not under the install-time cwd:
	// a hardened (non-root) unit runs with ProtectHome=true, and certs
	// generated under /root or a user home are unreadable by the
	// service user — the HTTPS strategy then fails at start (#280
	// review finding). The config directory is the one place the
	// service user is guaranteed to read.
	certsDir := filepath.Join(filepath.Dir(lc.configPath), "certs")
	if err := os.MkdirAll(certsDir, 0750); err != nil {
		return fmt.Errorf("failed to create certs directory: %w", err)
	}

	// Generate certificate
	certPEM, keyPEM, err := lc.generateSelfSignedCert()
	if err != nil {
		return fmt.Errorf("failed to generate certificate: %w", err)
	}

	// Write certificate files
	certPath := filepath.Join(certsDir, "agent-cert.pem")
	keyPath := filepath.Join(certsDir, "agent-key.pem")

	if err := os.WriteFile(certPath, certPEM, 0600); err != nil {
		return fmt.Errorf("failed to write certificate: %w", err)
	}

	if err := os.WriteFile(keyPath, keyPEM, 0600); err != nil {
		return fmt.Errorf("failed to write private key: %w", err)
	}

	lc.logger.Info().Msgf("TLS certificates generated: %s, %s", certPath, keyPath)
	lc.logger.Info().Msg("To use your own certificates, replace these files with your own")
	return nil
}

// generateSelfSignedCert generates a self-signed certificate
func (lc *LocalConfiguration) generateSelfSignedCert() ([]byte, []byte, error) {
	return SelfSignedPEM(lc.args.HttpsHosts)
}

// SelfSignedPEM builds a self-signed certificate and its key, in PEM. It is
// the single implementation behind both callers: the installer, which writes
// a pair when it creates a configuration, and the HTTPS listener, which
// writes one when tls is enabled and none was ever produced. Two generators
// would drift, and the one nobody looks at is the one that would.
func SelfSignedPEM(hosts []string) ([]byte, []byte, error) {
	// Generate RSA private key
	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to generate private key: %w", err)
	}

	// Create certificate template
	template := x509.Certificate{
		SerialNumber: big.NewInt(time.Now().Unix()),
		Subject: pkix.Name{
			Organization:  []string{"SenHub Agent"},
			Country:       []string{"US"},
			Province:      []string{""},
			Locality:      []string{""},
			StreetAddress: []string{""},
			PostalCode:    []string{""},
			CommonName:    "localhost",
		},
		NotBefore:             time.Now(),
		NotAfter:              time.Now().Add(365 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}

	// Add Subject Alternative Names
	for _, host := range hosts {
		if ip := net.ParseIP(host); ip != nil {
			template.IPAddresses = append(template.IPAddresses, ip)
		} else {
			template.DNSNames = append(template.DNSNames, host)
		}
	}

	// Generate certificate
	certDER, err := x509.CreateCertificate(rand.Reader, &template, &template, &privateKey.PublicKey, privateKey)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to create certificate: %w", err)
	}

	// Encode to PEM format
	certPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "CERTIFICATE",
		Bytes: certDER,
	})

	keyPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(privateKey),
	})

	return certPEM, keyPEM, nil
}
