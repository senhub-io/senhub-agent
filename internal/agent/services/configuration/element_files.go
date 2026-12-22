package configuration

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v2"

	"senhub-agent.go/internal/agent/services/extension"
)

// elementFile identifies the file that defines a configuration element.
type elementFile struct {
	File  string
	Count int
}

func multiFileDir(configPath string) (string, bool) {
	// #nosec G304 - path is under the configuration directory
	raw, err := os.ReadFile(configPath)
	if err != nil {
		return "", false
	}

	legacy, err := isLegacyMonolithic(raw)
	if err != nil || legacy {
		return "", false
	}

	return filepath.Dir(configPath), true
}

func probeSourceFiles(configPath string) map[string]elementFile {
	root, ok := multiFileDir(configPath)
	if !ok {
		return nil
	}

	files, err := listYAMLFiles(filepath.Join(root, "probes.d"))
	if err != nil {
		return nil
	}

	out := make(map[string]elementFile)
	for _, file := range files {
		// #nosec G304 - path is under the configuration directory
		raw, err := os.ReadFile(file)
		if err != nil {
			continue
		}

		var batch []ProbeConfig
		if err := yaml.Unmarshal(raw, &batch); err != nil {
			continue
		}

		source := elementFile{
			File:  "probes.d/" + filepath.Base(file),
			Count: len(batch),
		}
		for _, probe := range batch {
			if probe.Name != "" {
				out[probe.Name] = source
			}
		}
	}

	return out
}

func outputSourceFiles(configPath string) map[string]elementFile {
	root, ok := multiFileDir(configPath)
	if !ok {
		return nil
	}

	files, err := listYAMLFiles(filepath.Join(root, "strategies.d"))
	if err != nil {
		return nil
	}

	out := make(map[string]elementFile)
	for _, file := range files {
		// #nosec G304 - path is under the configuration directory
		raw, err := os.ReadFile(file)
		if err != nil {
			continue
		}

		var outputs map[string]StorageConfigParams
		if err := yaml.Unmarshal(raw, &outputs); err != nil {
			continue
		}

		base := filepath.Base(file)
		for name := range outputs {
			out[name] = elementFile{File: "strategies.d/" + base, Count: len(outputs)}
		}
	}

	return out
}

// ListDetachedFiles lists the files of probes.d and strategies.d set aside as <file>.detached.
// It returns nil when the main configuration uses the monolithic layout.
func ListDetachedFiles(configPath string) []extension.DetachedFile {
	root, ok := multiFileDir(configPath)
	if !ok {
		return nil
	}

	var out []extension.DetachedFile
	groups := []struct {
		kind string
		dir  string
	}{
		{kind: "probe", dir: "probes.d"},
		{kind: "output", dir: "strategies.d"},
	}

	for _, group := range groups {
		entries, err := os.ReadDir(filepath.Join(root, group.dir))
		if err != nil {
			continue
		}

		var names []string
		for _, entry := range entries {
			name := entry.Name()
			lower := strings.ToLower(name)
			if entry.IsDir() || strings.HasPrefix(name, ".") ||
				(!strings.HasSuffix(lower, ".yaml.detached") && !strings.HasSuffix(lower, ".yml.detached")) {
				continue
			}
			names = append(names, name)
		}
		sort.Strings(names)

		for _, name := range names {
			rel := group.dir + "/" + name
			// #nosec G304 - path is under the configuration directory
			raw, err := os.ReadFile(filepath.Join(root, group.dir, name))
			if err != nil {
				out = append(out, extension.DetachedFile{
					Kind:       group.kind,
					File:       rel,
					Unreadable: true,
				})
				continue
			}

			if group.kind == "probe" {
				var probes []ProbeConfig
				valid := yaml.Unmarshal(raw, &probes) == nil && len(probes) > 0
				for _, probe := range probes {
					if probe.Name == "" || probe.Type == "" {
						valid = false
						break
					}
				}
				if !valid {
					out = append(out, extension.DetachedFile{
						Kind:       group.kind,
						File:       rel,
						Unreadable: true,
					})
					continue
				}

				for _, probe := range probes {
					out = append(out, extension.DetachedFile{
						Kind: group.kind,
						Name: probe.Name,
						Type: probe.Type,
						File: rel,
					})
				}
				continue
			}

			var outputs map[string]StorageConfigParams
			if err := yaml.Unmarshal(raw, &outputs); err != nil || len(outputs) != 1 {
				out = append(out, extension.DetachedFile{
					Kind:       group.kind,
					File:       rel,
					Unreadable: true,
				})
				continue
			}

			for name := range outputs {
				out = append(out, extension.DetachedFile{
					Kind: group.kind,
					Name: name,
					Type: name,
					File: rel,
				})
			}
		}
	}

	return out
}

func splitElementFile(file string) (dir, base string, err error) {
	switch {
	case strings.HasPrefix(file, "probes.d/"):
		dir = "probes.d"
		base = strings.TrimPrefix(file, "probes.d/")
	case strings.HasPrefix(file, "strategies.d/"):
		dir = "strategies.d"
		base = strings.TrimPrefix(file, "strategies.d/")
	default:
		return "", "", fmt.Errorf("%q is not a file directly under probes.d or strategies.d", file)
	}

	lower := strings.ToLower(base)
	if base == "" || strings.Contains(base, "/") || strings.Contains(base, `\`) ||
		strings.HasPrefix(base, ".") || strings.HasSuffix(base, detachedSuffix) ||
		(!strings.HasSuffix(lower, ".yaml") && !strings.HasSuffix(lower, ".yml")) {
		return "", "", fmt.Errorf("%q is not a file directly under probes.d or strategies.d", file)
	}

	return dir, base, nil
}

// RenameElementFile sets file aside as <file>.detached, or puts it back; it never overwrites.
func RenameElementFile(configPath, file string, detach bool) error {
	root, ok := multiFileDir(configPath)
	if !ok {
		return errors.New("the configuration is monolithic: there is no probes.d or strategies.d")
	}

	dir, base, err := splitElementFile(file)
	if err != nil {
		return err
	}

	plain := filepath.Join(root, dir, base)
	from, to := plain, plain+detachedSuffix
	relFrom, relTo := dir+"/"+base, dir+"/"+base+detachedSuffix
	if !detach {
		from, to = to, from
		relFrom, relTo = relTo, relFrom
	}

	info, err := os.Lstat(from)
	if err != nil {
		return fmt.Errorf("%s: %w", relFrom, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", relFrom)
	}

	if _, err := os.Lstat(to); err == nil {
		return fmt.Errorf("%s already exists", relTo)
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("%s: %w", relTo, err)
	}

	if err := os.Rename(from, to); err != nil {
		return fmt.Errorf("%s: %w", relFrom, err)
	}

	return nil
}

// ElementDirWritable proves the agent can create and rename a file in dir before it promises a rename.
func ElementDirWritable(configPath, dir string) error {
	if dir != "probes.d" && dir != "strategies.d" {
		return fmt.Errorf("%q is not probes.d or strategies.d", dir)
	}

	root, ok := multiFileDir(configPath)
	if !ok {
		return errors.New("the configuration is monolithic: there is no probes.d or strategies.d")
	}

	path := filepath.Join(root, dir)
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("%s is not writable: %w", dir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a directory", dir)
	}

	f, err := os.CreateTemp(path, ".senhub-detach-check-*")
	if err != nil {
		return fmt.Errorf("%s is not writable: %w", dir, err)
	}

	temporary := f.Name()
	renamed := temporary + ".renamed"
	// Cleanup also covers close, rename, and removal failures.
	defer os.Remove(temporary)
	defer os.Remove(renamed)

	if err := f.Close(); err != nil {
		return fmt.Errorf("%s is not writable: %w", dir, err)
	}
	if err := os.Rename(temporary, renamed); err != nil {
		return fmt.Errorf("%s is not writable: %w", dir, err)
	}
	if err := os.Remove(renamed); err != nil {
		return fmt.Errorf("%s is not writable: %w", dir, err)
	}

	return nil
}
