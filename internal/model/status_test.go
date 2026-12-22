package model

import "testing"

// zfsStates — todos los estados que pueden salir de zpool_get_state_str() y
// zpool_state_to_name() en lib/libzfs/libzfs_pool.c.
var zfsStates = []string{
	"ONLINE", "DEGRADED", "FAULTED", "OFFLINE",
	"REMOVED", "UNAVAIL", "SPLIT", "SUSPENDED", "UNKNOWN",
}

func TestStatusLevel(t *testing.T) {
	want := map[string]string{
		"ONLINE":    "",
		"":          "", // todavía sin leer
		"DEGRADED":  "crit",
		"FAULTED":   "crit",
		"UNAVAIL":   "crit",
		"SUSPENDED": "crit",
		"REMOVED":   "crit",
		"OFFLINE":   "warn",
		"SPLIT":     "warn",
		"UNKNOWN":   "warn",
	}
	for st, w := range want {
		if got := StatusLevel(st); got != w {
			t.Errorf("StatusLevel(%q) = %q, se esperaba %q", st, got, w)
		}
	}
}

// Un estado que esta versión no conoce debe AVISAR, no pasar por sano. El
// silencio es el peor resultado posible en una app de vigilancia.
func TestStatusLevelUnknownStateWarns(t *testing.T) {
	for _, st := range []string{"SOMETHING_NEW", "faulted", "Online", "0"} {
		if got := StatusLevel(st); got != "warn" {
			t.Errorf("StatusLevel(%q) = %q, se esperaba warn", st, got)
		}
	}
}

// Invariante que necesita el resumen del MCP: StatusLevel parte los estados en
// exactamente dos grupos, sano y no sano, sin un tercero que se quede sin
// contar. El 'switch case "ONLINE" / case "DEGRADED","FAULTED"' que había
// antes dejaba a SUSPENDED y UNAVAIL fuera de los dos contadores, y el resumen
// salía con pools_total=1, online=0, degraded=0.
func TestStatusLevelPartitionsEveryState(t *testing.T) {
	var healthy, unhealthy int
	for _, st := range zfsStates {
		if StatusLevel(st) == "" {
			healthy++
		} else {
			unhealthy++
		}
	}
	if healthy+unhealthy != len(zfsStates) {
		t.Fatalf("%d sanos + %d no sanos != %d estados", healthy, unhealthy, len(zfsStates))
	}
	if healthy != 1 {
		t.Errorf("estados considerados sanos = %d, solo ONLINE debería serlo", healthy)
	}
}
