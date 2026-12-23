//go:build windows

package auto_update

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"unsafe"

	"senhub-agent.go/internal/agent/services/agentstate"
)

// msiExec executes one MSI view statement and closes the view.
func msiExec(t *testing.T, db uintptr, query string, record uintptr) {
	t.Helper()

	queryPtr, err := syscall.UTF16PtrFromString(query)
	if err != nil {
		t.Fatalf("convert query to UTF-16: %v", err)
	}

	var view uintptr
	code, _, _ := procMsiDatabaseOpenViewW.Call(
		db,
		uintptr(unsafe.Pointer(queryPtr)),
		uintptr(unsafe.Pointer(&view)),
	)
	if code != 0 {
		t.Fatalf("MsiDatabaseOpenViewW(%q) failed with code %d", query, code)
	}
	defer procMsiCloseHandle.Call(view)
	defer procMsiViewClose.Call(view)

	code, _, _ = procMsiViewExecute.Call(view, record)
	if code != 0 {
		t.Fatalf("MsiViewExecute(%q) failed with code %d", query, code)
	}
}

// newTestMsi builds an MSI containing agent in cab1.cab.
// The published installers hold two files; alone builds one with the agent only, which expand.exe names differently.
func newTestMsi(t *testing.T, agent []byte, alone bool) string {
	t.Helper()

	dir := t.TempDir()
	agentPath := filepath.Join(dir, msiAgentFile)
	if err := os.WriteFile(agentPath, agent, 0o600); err != nil {
		t.Fatalf("write agent: %v", err)
	}

	consoleDirective := ""
	if !alone {
		consolePath := filepath.Join(dir, "SenHubConsoleExe")
		if err := os.WriteFile(consolePath, []byte("console"), 0o600); err != nil {
			t.Fatalf("write console: %v", err)
		}
		consoleDirective = "\"" + consolePath + "\" SenHubConsoleExe\r\n"
	}

	ddfPath := filepath.Join(dir, "cab.ddf")
	ddf := ".OPTION EXPLICIT\r\n" +
		".Set CabinetNameTemplate=cab1.cab\r\n" +
		".Set DiskDirectoryTemplate=\"" + dir + "\"\r\n" +
		".Set CompressionType=LZX\r\n" +
		".Set CompressionMemory=18\r\n" +
		".Set Cabinet=on\r\n" +
		".Set Compress=on\r\n" +
		".Set MaxDiskSize=0\r\n" +
		"\"" + agentPath + "\" " + msiAgentFile + "\r\n" +
		consoleDirective
	if err := os.WriteFile(ddfPath, []byte(ddf), 0o600); err != nil {
		t.Fatalf("write cabinet directive file: %v", err)
	}

	cabPath := filepath.Join(dir, "cab1.cab")
	cmd := exec.Command( // #nosec G204 -- fixed program from System32, files of the test
		filepath.Join(system32Path(), "makecab.exe"),
		"/F", ddfPath,
	)
	cmd.Dir = dir
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("makecab: %v\n%s", err, output)
	}

	msiPath := filepath.Join(dir, "edition.msi")
	msiPathPtr, err := syscall.UTF16PtrFromString(msiPath)
	if err != nil {
		t.Fatalf("convert MSI path to UTF-16: %v", err)
	}

	var db uintptr
	code, _, _ := procMsiOpenDatabaseW.Call(
		uintptr(unsafe.Pointer(msiPathPtr)),
		3,
		uintptr(unsafe.Pointer(&db)),
	)
	if code != 0 {
		t.Fatalf("MsiOpenDatabaseW failed with code %d", code)
	}
	defer procMsiCloseHandle.Call(db)

	msiExec(t, db, "CREATE TABLE `Media` (`DiskId` SHORT NOT NULL, `LastSequence` LONG NOT NULL, `Cabinet` CHAR(255) PRIMARY KEY `DiskId`)", 0)
	msiExec(t, db, "INSERT INTO `Media` (`DiskId`, `LastSequence`, `Cabinet`) VALUES (1, 1, '#cab1.cab')", 0)

	procMsiCreateRecord := modMsi.NewProc("MsiCreateRecord")
	procMsiRecordSetStreamW := modMsi.NewProc("MsiRecordSetStreamW")
	procMsiDatabaseCommit := modMsi.NewProc("MsiDatabaseCommit")

	record, _, _ := procMsiCreateRecord.Call(1)
	if record == 0 {
		t.Fatal("MsiCreateRecord failed")
	}
	defer procMsiCloseHandle.Call(record)

	cabPathPtr, err := syscall.UTF16PtrFromString(cabPath)
	if err != nil {
		t.Fatalf("convert cabinet path to UTF-16: %v", err)
	}
	code, _, _ = procMsiRecordSetStreamW.Call(
		record,
		1,
		uintptr(unsafe.Pointer(cabPathPtr)),
	)
	if code != 0 {
		t.Fatalf("MsiRecordSetStreamW failed with code %d", code)
	}

	msiExec(t, db, "INSERT INTO `_Streams` (`Name`, `Data`) VALUES ('cab1.cab', ?)", record)

	code, _, _ = procMsiDatabaseCommit.Call(db)
	if code != 0 {
		t.Fatalf("MsiDatabaseCommit failed with code %d", code)
	}

	return msiPath
}

// requireEmptyDir checks that a staging directory has no entries.
func requireEmptyDir(t *testing.T, dir string) {
	t.Helper()

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read staging directory: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("staging directory contains %d entries", len(entries))
	}
}

// TestExtractMsiAgentReadsTheEditionInsideTheMsi verifies both agent editions.
func TestExtractMsiAgentReadsTheEditionInsideTheMsi(t *testing.T) {
	tests := []struct {
		name        string
		mainPackage string
		archive     string
		alone       bool
	}{
		{name: "oss", mainPackage: mainPackageOSS, archive: archiveOSS},
		{name: "full", mainPackage: mainPackageFull, archive: archiveFull},
		{name: "agent alone", mainPackage: mainPackageFull, archive: archiveFull, alone: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			msiPath := newTestMsi(t, buildAgent(t, tt.mainPackage), tt.alone)
			agentPath, err := extractMsiAgent(msiPath, t.TempDir())
			if err != nil {
				t.Fatalf("extractMsiAgent: %v", err)
			}

			archive, err := archiveBaseOfBinary(agentPath)
			if err != nil {
				t.Fatalf("archiveBaseOfBinary: %v", err)
			}
			if archive != tt.archive {
				t.Fatalf("archive base = %q, want %q", archive, tt.archive)
			}
		})
	}
}

// TestCheckMsiEditionRefusesTheOtherEdition verifies rejection reasons and cleanup.
func TestCheckMsiEditionRefusesTheOtherEdition(t *testing.T) {
	srv := httptest.NewTLSServer(http.NewServeMux())
	defer srv.Close()

	withArchiveBaseReader(t, archiveBaseOfBinary)
	updater := newSigningTestUpdater(t, srv)
	updater.extractMsi = nil
	updater.archiveBase = archiveOSS

	fullMSI := newTestMsi(t, buildAgent(t, mainPackageFull), false)
	ossMSI := newTestMsi(t, buildAgent(t, mainPackageOSS), false)

	agentstate.ResetUpdateRejectedForTest()
	stageDir := t.TempDir()
	err := updater.checkMsiEdition(fullMSI, stageDir)
	if err == nil || !strings.Contains(err.Error(), "REJECTED") {
		t.Fatalf("full edition error = %v, want REJECTED error", err)
	}
	if reasons := agentstate.GetUpdateRejectedByReason(); reasons["edition_mismatch"] != 1 {
		t.Fatalf("rejection reasons = %v, want edition_mismatch counter 1", reasons)
	}
	requireEmptyDir(t, stageDir)

	agentstate.ResetUpdateRejectedForTest()
	stageDir = t.TempDir()
	if err := updater.checkMsiEdition(ossMSI, stageDir); err != nil {
		t.Fatalf("open source edition refused: %v", err)
	}
	requireEmptyDir(t, stageDir)

	notMSI := filepath.Join(t.TempDir(), "not-an.msi")
	if err := os.WriteFile(notMSI, []byte("not an MSI database"), 0o600); err != nil {
		t.Fatalf("write invalid MSI: %v", err)
	}

	agentstate.ResetUpdateRejectedForTest()
	stageDir = t.TempDir()
	if err := updater.checkMsiEdition(notMSI, stageDir); err == nil {
		t.Fatal("invalid MSI passed checkMsiEdition")
	}
	if reasons := agentstate.GetUpdateRejectedByReason(); reasons["edition_unreadable"] != 1 {
		t.Fatalf("rejection reasons = %v, want edition_unreadable counter 1", reasons)
	}
	requireEmptyDir(t, stageDir)
}
