package extensionhost

import (
	"testing"
	"time"

	"senhub-agent.go/internal/agent/services/agentstate"
	"senhub-agent.go/internal/agent/services/configuration"
)

func TestCollectHealthReportsManagedAndDisabledOutputs(t *testing.T) {
	t.Cleanup(agentstate.ResetOutputQueuesForTest)

	t0 := time.Now().Add(-time.Hour)
	owner := new(int)
	agentstate.SetOutputQueueReader("otlp", owner, func() (int, time.Time) {
		return 3, t0
	})
	agentstate.RegisterQueueScanner("zabbix", func(params map[string]any) (int, time.Time, bool) {
		return 7, t0, true
	})

	cfg := configuration.ConfigurationData{
		StorageConfig: []configuration.StorageConfig{
			{Name: "otlp", Label: "central"},
			{Name: "http"},
		},
		DisabledStorage: []configuration.StorageConfig{
			{Name: "zabbix", Params: configuration.StorageConfigParams{"server": "z.example"}},
			{Name: "prtg"},
		},
	}

	h := CollectHealth(cfg, time.Now())

	outputsByName := make(map[string]int, len(h.Outputs))
	for i := range h.Outputs {
		outputsByName[h.Outputs[i].Name] = i
	}

	if len(h.Outputs) != 4 {
		t.Errorf("len(h.Outputs) = %d, want 4", len(h.Outputs))
	}
	if _, ok := outputsByName["otlp"]; ok {
		t.Errorf("unexpected output named %q", "otlp")
	}

	if i, ok := outputsByName["central"]; !ok {
		t.Errorf("missing output %q", "central")
	} else {
		output := h.Outputs[i]
		if output.Type != "otlp" {
			t.Errorf("central Type = %q, want %q", output.Type, "otlp")
		}
		if output.Disabled {
			t.Errorf("central Disabled = true, want false")
		}
		if output.Queue == nil {
			t.Errorf("central Queue = nil, want non-nil")
		} else {
			if output.Queue.Items != 3 {
				t.Errorf("central Queue.Items = %d, want 3", output.Queue.Items)
			}
			if !output.Queue.Oldest.Equal(t0) {
				t.Errorf("central Queue.Oldest = %v, want %v", output.Queue.Oldest, t0)
			}
		}
	}

	if i, ok := outputsByName["http"]; !ok {
		t.Errorf("missing output %q", "http")
	} else {
		output := h.Outputs[i]
		if output.Type != "http" {
			t.Errorf("http Type = %q, want %q", output.Type, "http")
		}
		if output.Disabled {
			t.Errorf("http Disabled = true, want false")
		}
		if output.Queue != nil {
			t.Errorf("http Queue = %+v, want nil", output.Queue)
		}
	}

	if i, ok := outputsByName["zabbix"]; !ok {
		t.Errorf("missing output %q", "zabbix")
	} else {
		output := h.Outputs[i]
		if !output.Disabled {
			t.Errorf("zabbix Disabled = false, want true")
		}
		if output.Queue == nil {
			t.Errorf("zabbix Queue = nil, want non-nil")
		} else if output.Queue.Items != 7 {
			t.Errorf("zabbix Queue.Items = %d, want 7", output.Queue.Items)
		}
	}

	if i, ok := outputsByName["prtg"]; !ok {
		t.Errorf("missing output %q", "prtg")
	} else {
		output := h.Outputs[i]
		if !output.Disabled {
			t.Errorf("prtg Disabled = false, want true")
		}
		if output.Queue != nil {
			t.Errorf("prtg Queue = %+v, want nil", output.Queue)
		}
	}
}
