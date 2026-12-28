package zabbix

import (
	"testing"
	"time"

	"senhub-agent.go/internal/agent/services/data_store/otelmapper"
	"senhub-agent.go/internal/agent/tags"
	"senhub-agent.go/internal/agent/types/datapoint"
)

func sentinelPoint(description string) datapoint.DataPoint {
	return datapoint.DataPoint{
		Name:      "senhub.snmp.sentinel",
		Timestamp: time.Now(),
		Value:     42,
		Tags: []tags.Tag{
			{Key: "probe_name", Value: "snmp_poll"},
			{Key: "probe_type", Value: "snmp_poll"},
			{Key: "otel_type", Value: "gauge"},
		},
		Description: description,
	}
}

func currentMetric(t *testing.T, description string) otelmapper.CacheMetric {
	t.Helper()
	s := newStore()
	s.upsert(sentinelPoint(description))
	current, _ := s.snapshot(time.Now(), time.Hour)
	if len(current) != 1 {
		t.Fatalf("expected 1 current metric, got %d", len(current))
	}
	return current[0]
}

func TestDescriptionSentinel_Zabbix(t *testing.T) {
	cmWith := currentMetric(t, "SNMP sentinel\n  description")
	cmNo := currentMetric(t, "")

	if cmWith.Description != "SNMP sentinel\n  description" {
		t.Errorf("store did not transport the description: got %q, want %q", cmWith.Description, "SNMP sentinel\n  description")
	}
	if cmNo.Description != "" {
		t.Errorf("expected empty description, got %q", cmNo.Description)
	}

	itemsWith := itemsFor("senhub", nil, cmWith)
	itemsNo := itemsFor("senhub", nil, cmNo)

	if len(itemsWith) != len(itemsNo) {
		t.Fatalf("item count differs with description: with=%d without=%d", len(itemsWith), len(itemsNo))
	}
	if len(itemsWith) < 1 {
		t.Fatal("expected at least 1 item")
	}

	for i := range itemsWith {
		if itemsWith[i].Key != itemsNo[i].Key {
			t.Errorf("Zabbix item key leaked the description: with=%q without=%q", itemsWith[i].Key, itemsNo[i].Key)
		}
		if itemsWith[i].Value != itemsNo[i].Value {
			t.Errorf("Zabbix item value leaked the description: with=%q without=%q", itemsWith[i].Value, itemsNo[i].Value)
		}
		if itemsWith[i].Unit != itemsNo[i].Unit {
			t.Errorf("Zabbix item unit leaked the description: with=%q without=%q", itemsWith[i].Unit, itemsNo[i].Unit)
		}
	}
}
