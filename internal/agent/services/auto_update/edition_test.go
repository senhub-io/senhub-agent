package auto_update

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"senhub-agent.go/internal/agent/services/agentstate"
)

// buildAgent compiles a minimal agent with the requested main package path.
func buildAgent(t *testing.T, mainPackage string) []byte {
	t.Helper()

	dir := t.TempDir()
	modulePath := strings.TrimSuffix(mainPackage, "/cmd/agent")
	mainDir := filepath.Join(dir, "cmd", "agent")
	if err := os.MkdirAll(mainDir, 0o750); err != nil {
		t.Fatalf("create main package directory: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module "+modulePath+"\n\ngo 1.21\n"), 0o600); err != nil {
		t.Fatalf("write go.mod: %v", err)
	}
	if err := os.WriteFile(filepath.Join(mainDir, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o600); err != nil {
		t.Fatalf("write main.go: %v", err)
	}

	out := filepath.Join(dir, "agent.bin")
	cmd := exec.Command("go", "build", "-o", out, "./cmd/agent") // #nosec G204 -- output path in a test directory
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=", "GOTOOLCHAIN=local")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build agent: %v\n%s", err, output)
	}
	return readTestFile(t, out)
}

// readTestFile reads path and fails the test if it cannot be read.
func readTestFile(t *testing.T, path string) []byte {
	t.Helper()
	content, err := os.ReadFile(path) // #nosec G304 -- path in a test directory
	if err != nil {
		t.Fatalf("read test file: %v", err)
	}
	return content
}

// newEditionAutoUpdate constructs an updater for an edition test.
func newEditionAutoUpdate(t *testing.T, edition string) *autoUpdate {
	t.Helper()
	t.Cleanup(func() { registerMsiRollback(nil) })
	return NewAutoUpdate(AutoUpdateConfig{
		ConfigSource: newMockConfiguration("", ""),
		Logger:       createTestLogger(),
		Edition:      edition,
	}).(*autoUpdate)
}

// TestArchiveBaseForEdition checks supported and unknown edition names.
func TestArchiveBaseForEdition(t *testing.T) {
	tests := []struct {
		edition string
		want    string
	}{
		{edition: EditionOSS, want: archiveOSS},
		{edition: EditionFull, want: archiveFull},
		{edition: "", want: ""},
		{edition: "pro", want: ""},
	}
	for _, tc := range tests {
		t.Run(tc.edition, func(t *testing.T) {
			if got := archiveBaseForEdition(tc.edition); got != tc.want {
				t.Fatalf("archiveBaseForEdition(%q) = %q, want %q", tc.edition, got, tc.want)
			}
		})
	}
}

// TestArchiveBaseOfBinary checks edition detection and unreadable binaries.
func TestArchiveBaseOfBinary(t *testing.T) {
	tests := []struct {
		name        string
		mainPackage string
		randomText  bool
		want        string
		wantErr     bool
		errContains string
	}{
		{name: "oss", mainPackage: mainPackageOSS, want: archiveOSS},
		{name: "full", mainPackage: mainPackageFull, want: archiveFull},
		{name: "fork", mainPackage: "example.com/fork/cmd/agent", wantErr: true, errContains: "example.com/fork/cmd/agent"},
		{name: "random text", randomText: true, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var content []byte
			if tc.randomText {
				content = []byte("this is not a Go executable\n")
			} else {
				content = buildAgent(t, tc.mainPackage)
			}
			path := filepath.Join(t.TempDir(), "agent.bin")
			if err := os.WriteFile(path, content, 0o600); err != nil {
				t.Fatalf("write test binary: %v", err)
			}

			got, err := archiveBaseOfBinary(path)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("archiveBaseOfBinary() = %q, want an error", got)
				}
				if tc.errContains != "" && !strings.Contains(err.Error(), tc.errContains) {
					t.Fatalf("error %q does not contain %q", err, tc.errContains)
				}
				return
			}
			if err != nil {
				t.Fatalf("archiveBaseOfBinary() error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("archiveBaseOfBinary() = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestUpdateURLsFollowTheEdition checks MSI and archive URL construction.
func TestUpdateURLsFollowTheEdition(t *testing.T) {
	for _, edition := range []string{EditionOSS, EditionFull} {
		t.Run(edition, func(t *testing.T) {
			u := newEditionAutoUpdate(t, edition)
			base := archiveBaseForEdition(edition)

			msiURL, err := u.GetMsiUrl("https://reg.example.io", "0.7.5")
			if err != nil {
				t.Fatalf("GetMsiUrl() error: %v", err)
			}
			wantMSI := "https://reg.example.io/download/0.7.5/" + base + "-0.7.5-" + runtime.GOARCH + ".msi"
			if msiURL != wantMSI {
				t.Fatalf("GetMsiUrl() = %q, want %q", msiURL, wantMSI)
			}

			binaryURL, err := u.GetBinaryUrl("https://reg.example.io", "0.7.5")
			if err != nil {
				t.Fatalf("GetBinaryUrl() error: %v", err)
			}
			wantBinary := "https://reg.example.io/download/0.7.5/" + base + "-" + runtime.GOOS + "-" + runtime.GOARCH + ".zip"
			if binaryURL != wantBinary {
				t.Fatalf("GetBinaryUrl() = %q, want %q", binaryURL, wantBinary)
			}
		})
	}

	u := &autoUpdate{}
	msiURL, err := u.GetMsiUrl("https://reg.example.io", "0.7.5")
	if msiURL != "" || !errors.Is(err, errEditionUnknown) {
		t.Fatalf("GetMsiUrl() = %q, %v; want empty URL and errEditionUnknown", msiURL, err)
	}
	binaryURL, err := u.GetBinaryUrl("https://reg.example.io", "0.7.5")
	if binaryURL != "" || !errors.Is(err, errEditionUnknown) {
		t.Fatalf("GetBinaryUrl() = %q, %v; want empty URL and errEditionUnknown", binaryURL, err)
	}
}

// TestNewAutoUpdateTakesItsFilesFromTheEditionOfTheBuild checks updater initialization.
func TestNewAutoUpdateTakesItsFilesFromTheEditionOfTheBuild(t *testing.T) {
	for _, edition := range []string{EditionOSS, EditionFull, ""} {
		t.Run(edition, func(t *testing.T) {
			u := newEditionAutoUpdate(t, edition)
			want := archiveBaseForEdition(edition)
			if u.archiveBase != want {
				t.Fatalf("archiveBase = %q, want %q", u.archiveBase, want)
			}
			outside := u.outsideCheck()
			if outside == nil {
				t.Fatal("outsideCheck() returned nil")
			}
			if outside.archiveBase != want {
				t.Fatalf("outside archiveBase = %q, want %q", outside.archiveBase, want)
			}
		})
	}
}

// TestPeriodicMsiUpdateKeepsTheEdition checks periodic MSI update URLs.
func TestPeriodicMsiUpdateKeepsTheEdition(t *testing.T) {
	for _, base := range []string{archiveOSS, archiveFull} {
		t.Run(base, func(t *testing.T) {
			cleanUpdateState(t)
			withRunningVersion(t, "0.7.1")
			withMsiManaged(t, true)

			f := newRegistryFake(t)
			f.useOwnKey(t, list("0.7.2", "0.7.1"), nil)
			u := f.updater(t, "windows", true)
			u.archiveBase = base

			var installedURL string
			u.installMSI = func(msiURL, _ string) error {
				installedURL = msiURL
				return nil
			}

			updated, err := u.Update("latest", f.srv.URL)
			if err != nil {
				t.Fatalf("Update() error: %v", err)
			}
			if !updated {
				t.Fatal("Update() did not perform an update")
			}
			wantSuffix := "/" + base + "-0.7.2-" + runtime.GOARCH + ".msi"
			if !strings.HasSuffix(installedURL, wantSuffix) {
				t.Fatalf("installed URL %q does not end with %q", installedURL, wantSuffix)
			}
		})
	}
}

// TestServerTargetOfTheFullEditionStaysFull checks directive-driven MSI updates.
func TestServerTargetOfTheFullEditionStaysFull(t *testing.T) {
	cleanUpdateState(t)
	withRunningVersion(t, "0.7.1")
	withInstallKind(t, KindMSI)

	f := newRegistryFake(t)
	f.useOwnKey(t, list("0.7.2", "0.7.1"), nil)
	u := f.updater(t, "windows", true)
	u.archiveBase = archiveFull

	var installedURL string
	u.installMSI = func(msiURL, _ string) error {
		installedURL = msiURL
		return nil
	}

	updated, err := u.updateForDirective(Directive{Auto: true, TargetVersion: "0.7.2"}, f.srv.URL)
	if err != nil {
		t.Fatalf("updateForDirective() error: %v", err)
	}
	if !updated {
		t.Fatal("updateForDirective() did not perform an update")
	}
	wantSuffix := "/senhub-agent-0.7.2-" + runtime.GOARCH + ".msi"
	if !strings.HasSuffix(installedURL, wantSuffix) {
		t.Fatalf("installed URL %q does not end with %q", installedURL, wantSuffix)
	}
}

// TestOperatorArchiveUpdateKeepsTheEdition checks operator-driven archive downloads.
func TestOperatorArchiveUpdateKeepsTheEdition(t *testing.T) {
	for _, base := range []string{archiveOSS, archiveFull} {
		t.Run(base, func(t *testing.T) {
			cleanUpdateState(t)
			withMsiManaged(t, false)
			withRunningVersion(t, "0.7.1")

			f := newRegistryFake(t)
			f.useOwnKey(t, list("0.7.2", "0.7.1"), nil)
			u := f.updater(t, runtime.GOOS, false)
			u.operatorDriven = true
			u.archiveBase = base
			withArchiveBaseReader(t, func(string) (string, error) { return base, nil })

			updated, err := u.Update("latest", f.srv.URL)
			if err != nil {
				t.Fatalf("Update() error: %v", err)
			}
			if !updated {
				t.Fatal("Update() did not perform an update")
			}
			downloads := f.downloads()
			if len(downloads) != 1 {
				t.Fatalf("downloads = %v, want exactly one", downloads)
			}
			wantSuffix := "/" + base + "-" + runtime.GOOS + "-" + runtime.GOARCH + ".zip"
			if !strings.HasSuffix(downloads[0], wantSuffix) {
				t.Fatalf("download path %q does not end with %q", downloads[0], wantSuffix)
			}
		})
	}
}

// TestDoUpdateRefusesTheOtherEdition checks edition validation during installation.
func TestDoUpdateRefusesTheOtherEdition(t *testing.T) {
	tests := []struct {
		name        string
		ownBase     string
		mainPackage string
		wantRefused bool
		reason      string
	}{
		{name: "oss refuses full", ownBase: archiveOSS, mainPackage: mainPackageFull, wantRefused: true, reason: "edition_mismatch"},
		{name: "full refuses oss", ownBase: archiveFull, mainPackage: mainPackageOSS, wantRefused: true, reason: "edition_mismatch"},
		{name: "oss installs oss", ownBase: archiveOSS, mainPackage: mainPackageOSS},
		{name: "full installs full", ownBase: archiveFull, mainPackage: mainPackageFull},
		{name: "oss refuses unreadable edition", ownBase: archiveOSS, mainPackage: "example.com/fork/cmd/agent", wantRefused: true, reason: "edition_unreadable"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cleanUpdateState(t)
			agentstate.ResetUpdateRejectedForTest()
			t.Cleanup(agentstate.ResetUpdateRejectedForTest)
			withArchiveBaseReader(t, archiveBaseOfBinary)

			binary := buildAgent(t, tc.mainPackage)
			if len(binary) < 1536*1024 {
				binary = append(binary, make([]byte, 1536*1024-len(binary))...)
			}
			archive := releaseArchive(t, binary)
			signature := prehashedSignature(t, withSigningKey(t), archive)
			srv := releaseServer(t, archive, signature)

			dir := t.TempDir()
			target := filepath.Join(dir, "agent")
			if err := os.WriteFile(target, []byte("old binary"), 0o600); err != nil {
				t.Fatalf("write target: %v", err)
			}
			if err := os.WriteFile(target+".previous", []byte("older binary"), 0o600); err != nil {
				t.Fatalf("write previous target: %v", err)
			}

			u := updaterFor(t, srv, target)
			u.archiveBase = tc.ownBase
			u.stateDir = t.TempDir()
			err := u.doUpdate(srv.URL+"/senhub-agent.zip", "0.7.2")

			if tc.wantRefused {
				if err == nil {
					t.Fatal("doUpdate() succeeded, want refusal")
				}
				if !strings.Contains(err.Error(), "REJECTED") {
					t.Fatalf("doUpdate() error %q does not contain REJECTED", err)
				}
				if got := agentstate.GetUpdateRejectedByReason()[tc.reason]; got != 1 {
					t.Fatalf("rejection counter for %q = %d, want 1", tc.reason, got)
				}
				gotTarget := readTestFile(t, target)
				if string(gotTarget) != "old binary" {
					t.Fatalf("target = %q, want old binary", gotTarget)
				}
				gotPrevious := readTestFile(t, target+".previous")
				if string(gotPrevious) != "older binary" {
					t.Fatalf("previous target = %q, want older binary", gotPrevious)
				}
				entries, readErr := os.ReadDir(dir)
				if readErr != nil {
					t.Fatalf("read target directory: %v", readErr)
				}
				for _, entry := range entries {
					if strings.HasPrefix(entry.Name(), ".") {
						t.Errorf("temporary file %q was left behind", entry.Name())
					}
				}
				return
			}

			if err != nil {
				t.Fatalf("doUpdate() error: %v", err)
			}
			gotTarget := readTestFile(t, target)
			if !bytes.Equal(gotTarget, binary) {
				t.Fatal("target does not contain the downloaded binary")
			}
			gotPrevious := readTestFile(t, target+".previous")
			if string(gotPrevious) != "old binary" {
				t.Fatalf("previous target = %q, want old binary", gotPrevious)
			}
			reasons := agentstate.GetUpdateRejectedByReason()
			for _, reason := range []string{"edition_mismatch", "edition_unreadable"} {
				if reasons[reason] != 0 {
					t.Fatalf("rejection counter for %q = %d, want 0", reason, reasons[reason])
				}
			}
		})
	}
}

// TestMainPackageOfTheOpenSourceEditionIsThisModule checks the OSS main package against go.mod.
func TestMainPackageOfTheOpenSourceEditionIsThisModule(t *testing.T) {
	data, err := os.ReadFile("../../../../go.mod")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "module ") {
			modulePath := strings.TrimSpace(strings.TrimPrefix(line, "module "))
			if got, want := modulePath+"/cmd/agent", mainPackageOSS; got != want {
				t.Fatalf("main package = %q, want %q", got, want)
			}
			return
		}
	}
	t.Fatal("module line not found in go.mod")
}

func TestTheInstallerKeepsWhatInstalledAgentsRead(t *testing.T) {
	const reason = "installed agents read this file inside the next MSI to check its edition before they update; without it every one of them refuses every update"

	data, err := os.ReadFile("../../../../packaging/windows/senhub-agent.wxs")
	if err != nil {
		t.Fatalf("read senhub-agent.wxs: %v; %s", err, reason)
	}

	decoder := xml.NewDecoder(bytes.NewReader(data))
	var fileOK, mediaOK bool
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("parse senhub-agent.wxs: %v; %s", err, reason)
		}
		start, ok := token.(xml.StartElement)
		if !ok {
			continue
		}

		switch start.Name.Local {
		case "File":
			var id, name string
			for _, attr := range start.Attr {
				switch attr.Name.Local {
				case "Id":
					id = attr.Value
				case "Name":
					name = attr.Value
				}
			}
			if id == msiAgentFile && name == "senhub-agent.exe" {
				fileOK = true
			}
		case "MediaTemplate":
			for _, attr := range start.Attr {
				if attr.Name.Local == "EmbedCab" && attr.Value == "yes" {
					mediaOK = true
				}
			}
		}
	}

	if !fileOK {
		t.Fatalf("senhub-agent.wxs has no File element with Id %q and Name %q; %s", msiAgentFile, "senhub-agent.exe", reason)
	}
	if !mediaOK {
		t.Fatalf("senhub-agent.wxs has no MediaTemplate element with EmbedCab %q; %s", "yes", reason)
	}
}

func TestOnlyExtractedAgent(t *testing.T) {
	tests := []struct {
		name    string
		files   []string
		want    string
		wantErr bool
	}{
		{name: "named file among two", files: []string{"other.exe", msiAgentFile}, want: msiAgentFile},
		{name: "single file with another name", files: []string{"renamed-agent.exe"}, want: "renamed-agent.exe"},
		{name: "two files without the named one", files: []string{"one.exe", "two.exe"}, wantErr: true},
		{name: "empty directory", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			for _, name := range tt.files {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0o600); err != nil {
					t.Fatalf("write %s: %v", name, err)
				}
			}

			got, err := onlyExtractedAgent(dir)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("onlyExtractedAgent() = %q, want error", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("onlyExtractedAgent: %v", err)
			}
			if want := filepath.Join(dir, tt.want); got != want {
				t.Fatalf("onlyExtractedAgent() = %q, want %q", got, want)
			}
		})
	}
}

// TestMsiFileNameIsThePublishedName checks that the MSI file name is the published name.
func TestMsiFileNameIsThePublishedName(t *testing.T) {
	for _, base := range []string{archiveOSS, archiveFull} {
		u := &autoUpdate{archiveBase: base}
		got := u.msiFileName("0.7.5-beta.1")
		msiURL, err := u.GetMsiUrl("https://reg.example.io", "0.7.5-beta.1")
		if err != nil {
			t.Fatalf("GetMsiUrl() error = %v", err)
		}
		publishedName := path.Base(msiURL)
		if got != publishedName {
			t.Errorf("msiFileName() = %q, want published name %q", got, publishedName)
		}
		want := base + "-0.7.5-beta.1-" + runtime.GOARCH + ".msi"
		if got != want {
			t.Errorf("msiFileName() = %q, want %q", got, want)
		}
	}
}

// TestUnknownEditionInstallsNothing checks that unknown editions cannot install.
func TestUnknownEditionInstallsNothing(t *testing.T) {
	cleanUpdateState(t)
	withMsiManaged(t, true)
	withRunningVersion(t, "0.7.1")

	f := newRegistryFake(t)
	f.useOwnKey(t, list("0.7.2", "0.7.1"), nil)
	u := f.updater(t, "windows", true)
	u.archiveBase = ""

	installCalled := false
	u.installMSI = func(_, _ string) error {
		installCalled = true
		return nil
	}

	_, err := u.Update("latest", f.srv.URL)
	if !errors.Is(err, errEditionUnknown) {
		t.Fatalf("Update() error = %v, want errEditionUnknown", err)
	}
	if installCalled {
		t.Fatal("installMSI was called for an unknown edition")
	}
}
