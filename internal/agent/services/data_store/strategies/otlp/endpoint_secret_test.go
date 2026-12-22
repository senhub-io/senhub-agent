package otlp

import (
	"strings"
	"testing"
)

func TestSplitEndpointSchemeErrorsDoNotQuoteTheValue(t *testing.T) {
	raws := []string{
		"user:s3cr3tvalue@host:4317",
		"s3cr3tvalue@host:4317",
		"host:s3cr3tvalue",
		"https://user:s3cr3tvalue@host:4318",
		"s3cr3tvalue/x:4317",
	}

	for i, raw := range raws {
		_, _, err := splitEndpointScheme(raw)
		if err == nil {
			t.Errorf("case %d: expected an error", i)
			continue
		}
		if strings.Contains(err.Error(), "s3cr3tvalue") {
			t.Errorf("case %d: error quotes the endpoint value", i)
		}
		if i == 0 && !strings.Contains(err.Error(), "use headers") {
			t.Errorf("case %d: error does not mention use headers", i)
		}
	}
}
