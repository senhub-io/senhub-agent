package filetail

import (
	"os"
	"testing"
	"time"
)

func TestHiddenByProtectHome(t *testing.T) {
	cases := []struct {
		path string
		dir  string
		want bool
	}{
		{"/home/app/logs/app.log", "/home", true},
		{"/home/*/logs/*.log", "/home", true},
		{"/home", "/home", true},
		{"/root/.pm2/logs/out.log", "/root", true},
		{"/run/user/1000/app.log", "/run/user", true},
		{"/home/../var/log/syslog", "", false},
		{"/homework/app.log", "", false},
		{"/var/log/app/*.log", "", false},
		{"/run/app.log", "", false},
		{"relative/home/app.log", "", false},
	}
	for _, c := range cases {
		dir, got := HiddenByProtectHome(c.path)
		if got != c.want || dir != c.dir {
			t.Errorf("HiddenByProtectHome(%q) = %q, %v; want %q, %v", c.path, dir, got, c.dir, c.want)
		}
	}
}

func TestHiddenFromAgent(t *testing.T) {
	okStat := func(string) (os.FileInfo, error) { return fakeInfo{}, nil }
	failStat := func(string) (os.FileInfo, error) { return nil, os.ErrNotExist }
	permStat := func(string) (os.FileInfo, error) { return nil, os.ErrPermission }
	noGlob := func(string) ([]string, error) { return nil, nil }
	hitGlob := func(string) ([]string, error) { return []string{"/home/app/logs/a.log"}, nil }
	boundStat := func(p string) (os.FileInfo, error) {
		if p == "/home/app/logs" {
			return fakeInfo{}, nil
		}
		return nil, os.ErrNotExist
	}
	homeStat := func(p string) (os.FileInfo, error) {
		if p == "/home" {
			return fakeInfo{}, nil
		}
		return nil, os.ErrNotExist
	}

	cases := []struct {
		name string
		path string
		dir  string
		want bool
		stat func(string) (os.FileInfo, error)
		glob func(string) ([]string, error)
	}{
		{"literal exposed by BindReadOnlyPaths", "/home/app/logs/app.log", "", false, okStat, nil},
		{"literal tmpfs", "/home/app/logs/app.log", "/home", true, failStat, nil},
		{"literal permission", "/root/app/out.log", "/root", true, permStat, nil},
		{"literal in a dir exposed by BindReadOnlyPaths, no file yet", "/home/app/logs/app.log", "", false, boundStat, nil},
		{"literal directly under the hidden root", "/home/app.log", "/home", true, homeStat, nil},
		{"glob match", "/home/app/logs/*.log", "", false, failStat, hitGlob},
		{"glob dir exposed by BindReadOnlyPaths, no file yet", "/home/app/logs/*.log", "", false, boundStat, noGlob},
		{"glob stat fail", "/home/app/logs/*.log", "/home", true, failStat, noGlob},
		{"glob home root", "/home/*/logs/*.log", "/home", true, homeStat, noGlob},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			glob := c.glob
			if glob == nil {
				glob = func(string) ([]string, error) {
					t.Fatalf("glob must not be called for %q", c.path)
					return nil, nil
				}
			}
			dir, got := hiddenFromAgent(c.path, c.stat, glob)
			if got != c.want || dir != c.dir {
				t.Errorf("hiddenFromAgent(%q) = %q, %v; want %q, %v", c.path, dir, got, c.dir, c.want)
			}
		})
	}

	t.Run("outside prefixes no stat", func(t *testing.T) {
		dir, got := hiddenFromAgent("/var/log/app.log",
			func(p string) (os.FileInfo, error) {
				t.Fatalf("stat must not be called for %q", p)
				return nil, nil
			}, noGlob)
		if got || dir != "" {
			t.Errorf("hiddenFromAgent = %q, %v; want \"\", false", dir, got)
		}
	})
}

type fakeInfo struct{}

func (fakeInfo) Name() string       { return "" }
func (fakeInfo) Size() int64        { return 0 }
func (fakeInfo) Mode() os.FileMode  { return 0 }
func (fakeInfo) ModTime() time.Time { return time.Time{} }
func (fakeInfo) IsDir() bool        { return false }
func (fakeInfo) Sys() interface{}   { return nil }
