// Package conformance checks OTLP output against the agent's telemetry
// contract. The cases under testdata/cases state, for a given probe input,
// what the output must carry; the negative cases inject a faulty output the
// checker must reject. The checker is written apart from the code it judges:
// it reimplements each rule rather than calling the agent's own helpers.
package conformance

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"

	"gopkg.in/yaml.v3"
)

// Rules the cases may name, from the suite's README.
var Rules = map[string]bool{
	"identity": true, "service-name": true, "tracked-target": true,
	"contact-point": true, "remote-syslog": true, "forbidden": true,
	"log-severity": true, "entities": true, "cardinality": true, "naming": true,
	"probe": true,
}

// Case is one conformance case. Input and Expected stay generic: each
// producer that wires the suite reads the parts it knows.
type Case struct {
	ID             string         `yaml:"id"`
	Rule           string         `yaml:"rule"`
	Title          string         `yaml:"title"`
	Status         string         `yaml:"status"`
	PendingReason  string         `yaml:"pending_reason"`
	Input          map[string]any `yaml:"input"`
	InputLog       string         `yaml:"input_log"`
	InjectedOutput *Output        `yaml:"injected_output"`
	Expected       map[string]any `yaml:"expected"`
	Verdict        string         `yaml:"verdict"`
	Violates       string         `yaml:"violates"`
	File           string         `yaml:"-"`
}

// Output is an OTLP output reduced to what the rules read.
type Output struct {
	Resource map[string]any `yaml:"resource"`
	Scope    *Scope         `yaml:"scope"`
	Points   []Point        `yaml:"points"`
	Log      map[string]any `yaml:"log"`
}

// Scope is the instrumentation scope.
type Scope struct {
	Name    string `yaml:"name"`
	Version string `yaml:"version"`
}

// Point is one metric point.
type Point struct {
	Metric     string         `yaml:"metric"`
	Attributes map[string]any `yaml:"attributes"`
}

// LoadCases reads every case of every YAML file in dir, in file order.
func LoadCases(dir string) ([]Case, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.yaml"))
	if err != nil {
		return nil, fmt.Errorf("listing %s: %w", dir, err)
	}
	sort.Strings(files)
	var out []Case
	for _, f := range files {
		fh, err := os.Open(f) // #nosec G304 - a case file of the suite's own testdata
		if err != nil {
			return nil, fmt.Errorf("opening %s: %w", f, err)
		}
		dec := yaml.NewDecoder(fh)
		for {
			var c Case
			err := dec.Decode(&c)
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				_ = fh.Close()
				return nil, fmt.Errorf("decoding %s: %w", f, err)
			}
			c.File = filepath.Base(f)
			out = append(out, c)
		}
		if err := fh.Close(); err != nil {
			return nil, fmt.Errorf("closing %s: %w", f, err)
		}
	}
	return out, nil
}
