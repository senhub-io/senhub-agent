package hostsw

// pkg is one installed software entry, already keyed.
type pkg struct {
	Type        string // artifact.type: "deb", "rpm", "msi" or "exe"
	ID          string // senhub.software.id, derived from the native key
	Name        string // artifact.name
	Version     string // artifact.version
	Arch        string // senhub.software.arch, "" when unknown
	Vendor      string // senhub.software.vendor, "" when unknown
	InstallTime int64  // senhub.software.install_time, Unix seconds, 0 when unknown
	PURL        string // artifact.purl, "" when it cannot be built
}
