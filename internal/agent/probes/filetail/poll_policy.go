package filetail

// pollsByDefault reports whether file tailing must use polling on goos.
// Windows does not deliver change notifications for a file its writer holds
// open. AIX has no fsnotify backend, and nxadm/tail exits the process when
// the watcher cannot be created.
func pollsByDefault(goos string) bool {
	return goos == "windows" || goos == "aix"
}
