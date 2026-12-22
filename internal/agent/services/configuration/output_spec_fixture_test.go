package configuration

import (
	"sync"

	"senhub-agent.go/internal/agent/probes/spec"
	"senhub-agent.go/internal/agent/services/data_store/outputspec"
)

var registerOutputSpecsOnce sync.Once

// registerTestOutputSpecs declares, once per test binary, two output types
// shaped like the otlp and http outputs for the adoption guard.
func registerTestOutputSpecs() {
	registerOutputSpecsOnce.Do(func() {
		outputspec.Register(outputspec.Output{
			Type:        "pushfix",
			DisplayName: "PUSHFIX",
			Mode:        outputspec.ModePush,
			Params: []spec.ParamSpec{
				{
					Key:         "endpoint",
					Kind:        spec.KindString,
					Destination: true,
				},
				{
					Key:         "protocol",
					Kind:        spec.KindString,
					Destination: true,
				},
				{
					Key:              "compression",
					Kind:             spec.KindString,
					AdoptOverridable: true,
				},
				{
					Key:              "timeout",
					Kind:             spec.KindDuration,
					AdoptOverridable: true,
				},
				{
					Key:    "token",
					Kind:   spec.KindString,
					Secret: true,
				},
				{
					Key:         "headers",
					Kind:        spec.KindMap,
					Secret:      true,
					Destination: true,
				},
				{
					Key:         "tls",
					Kind:        spec.KindBlock,
					Destination: true,
					Fields: []spec.ParamSpec{
						{
							Key:         "enabled",
							Kind:        spec.KindBool,
							Destination: true,
						},
						{
							Key:         "insecure_skip_verify",
							Kind:        spec.KindBool,
							Destination: true,
						},
						{
							Key:         "ca_file",
							Kind:        spec.KindString,
							Destination: true,
						},
					},
				},
				{
					Key:              "signals",
					Kind:             spec.KindBlock,
					AdoptOverridable: true,
					Fields: []spec.ParamSpec{
						{
							Key:              "metrics",
							Kind:             spec.KindBlock,
							AdoptOverridable: true,
							Fields: []spec.ParamSpec{
								{
									Key:              "enabled",
									Kind:             spec.KindBool,
									AdoptOverridable: true,
								},
								{
									Key:              "interval",
									Kind:             spec.KindDuration,
									AdoptOverridable: true,
								},
								{
									Key:    "bearer",
									Kind:   spec.KindString,
									Secret: true,
								},
								{
									Key:         "endpoint",
									Kind:        spec.KindString,
									Destination: true,
								},
							},
						},
					},
				},
				{
					Key:              "persistence",
					Kind:             spec.KindBlock,
					AdoptOverridable: true,
					Fields: []spec.ParamSpec{
						{
							Key:              "enabled",
							Kind:             spec.KindBool,
							AdoptOverridable: true,
						},
						{
							Key:         "path",
							Kind:        spec.KindString,
							Destination: true,
						},
					},
				},
			},
		})

		outputspec.Register(outputspec.Output{
			Type:        "pullfix",
			DisplayName: "PULLFIX",
			Mode:        outputspec.ModePull,
			Singleton:   true,
			Params: []spec.ParamSpec{
				{
					Key:     "port",
					Kind:    spec.KindInt,
					Inbound: true,
				},
				{
					Key:     "bind_address",
					Kind:    spec.KindString,
					Inbound: true,
				},
				{
					Key:     "admin_key",
					Kind:    spec.KindString,
					Secret:  true,
					Inbound: true,
				},
				{
					Key:      "console",
					Kind:     spec.KindBlock,
					FileOnly: true,
					Inbound:  true,
					Fields: []spec.ParamSpec{
						{
							Key:      "read_only",
							Kind:     spec.KindBool,
							FileOnly: true,
							Inbound:  true,
						},
					},
				},
				{
					Key:              "max_cache_size",
					Kind:             spec.KindInt,
					AdoptOverridable: true,
				},
			},
		})
	})
}
