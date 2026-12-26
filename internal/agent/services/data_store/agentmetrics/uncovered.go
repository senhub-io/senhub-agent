package agentmetrics

import "sync/atomic"

// UncoveredServicesSource fournit le nombre de services en écoute sur l'hôte
// qu'une sonde pourrait superviser mais qu'aucune sonde ne couvre.
//
// On passe par une interface plutôt que par un import direct du paquet
// discover : agentmetrics est un paquet bas, et discover tire configuration
// et probes ; l'importer ici risquerait un cycle et alourdirait ce paquet.
// Un paquet de démarrage, qui connaît déjà la configuration appliquée,
// construit la source concrète et appelle SetUncoveredServicesSource.
//
// La valeur est lue de façon paresseuse, à chaque scrape, plutôt que poussée
// à chaque changement : la source est responsable de son cache et la lecture
// est non bloquante, pour que BuildAgentRecords ne ralentisse jamais
// l'émission des métriques.
type UncoveredServicesSource interface {
	// Value rend la dernière valeur connue ; ok=false si aucune valeur
	// fraîche n'est disponible (la jauge est alors omise).
	Value() (int, bool)
}

// uncoveredSource est le registre de paquet. atomic.Pointer garantit un accès
// sans course entre SetUncoveredServicesSource (au démarrage) et les lectures
// concurrentes lors des scrapes Prometheus/OTLP.
var uncoveredSource atomic.Pointer[UncoveredServicesSource]

// SetUncoveredServicesSource enregistre la source des services non couverts.
// Passer nil désenregistre la source (la jauge n'est plus émise).
func SetUncoveredServicesSource(s UncoveredServicesSource) {
	if s == nil {
		uncoveredSource.Store(nil)
		return
	}
	uncoveredSource.Store(&s)
}

// uncoveredServices lit le registre ; non bloquant. Renvoie (0, false)
// si aucune source n'est enregistrée.
func uncoveredServices() (int, bool) {
	p := uncoveredSource.Load()
	if p == nil {
		return 0, false
	}
	return (*p).Value()
}
