package extension

import (
	iextension "senhub-agent.go/internal/agent/services/extension"
)

type ManagedFields = iextension.ManagedFields

func SetManagedFieldsSource(fn func() map[string]ManagedFields) (restore func()) {
	return iextension.SetManagedFieldsSource(fn)
}
