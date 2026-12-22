// dates_test.go — las dos fechas de una clave salen del mismo reloj y llegan
// al panel en RFC 3339 (#255).
//
// Los tests fijan la zona local a propósito: con el bug, un host en UTC se
// comporta bien por casualidad, y el CI corre justo en UTC.
package apikeys

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func withTZ(t *testing.T, name string) {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Skipf("sin tzdata para %s: %v", name, err)
	}
	prev := time.Local
	time.Local = loc
	t.Cleanup(func() { time.Local = prev })
}

// created_at lo pone SQLite con datetime('now'), que es UTC, y List lee ambas
// columnas sin zona, o sea como UTC. last_used tiene que escribirse con el
// mismo reloj: guardada en hora de pared local, una clave usada ahora mismo
// aparecía con el desplazamiento del host de adelanto.
func TestLastUsedIsStoredInUTC(t *testing.T) {
	withTZ(t, "Europe/Madrid") // +01:00 en invierno
	s := newStore(t)
	ctx := context.Background()
	key, err := s.Create(ctx, "monitoring")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Validate(ctx, key); !ok {
		t.Fatal("la clave recién creada no valida")
	}
	keys, err := s.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 1 || keys[0].LastUsed == nil {
		t.Fatalf("esperaba una clave con last_used, hay %d", len(keys))
	}
	// Margen amplio: lo que se mide es el desplazamiento de una zona entera,
	// no la latencia del test.
	if d := time.Since(*keys[0].LastUsed); d < -time.Minute || d > time.Minute {
		t.Errorf("last_used = %s, son %s respecto de ahora (%s): parece hora local y no UTC",
			keys[0].LastUsed.Format(time.RFC3339), d, time.Now().UTC().Format(time.RFC3339))
	}
}

// En una zona con desplazamiento negativo el error cambia de signo y produce
// algo imposible: la clave consta usada ANTES de haber sido creada.
func TestLastUsedIsNotBeforeCreatedAt(t *testing.T) {
	withTZ(t, "America/New_York") // -05:00 en invierno
	s := newStore(t)
	ctx := context.Background()
	key, err := s.Create(ctx, "monitoring")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Validate(ctx, key); !ok {
		t.Fatal("la clave recién creada no valida")
	}
	keys, err := s.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 1 || keys[0].CreatedAt == nil || keys[0].LastUsed == nil {
		t.Fatalf("esperaba una clave con las dos fechas, hay %d", len(keys))
	}
	if keys[0].LastUsed.Before(*keys[0].CreatedAt) {
		t.Errorf("last_used (%s) es anterior a created_at (%s): la clave se habría usado antes de existir",
			keys[0].LastUsed.Format(time.RFC3339), keys[0].CreatedAt.Format(time.RFC3339))
	}
}

// El contrato que consume el panel: RFC 3339, ya con la zona puesta. Está aquí
// porque el frontend le añadía una 'Z' extra y las dos fechas salían como
// "Invalid Date"; si alguna vez se cambia el tipo de estos campos, este test
// avisa de que hay que mirar APIKeysPanel.tsx.
func TestListMarshalsRFC3339(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	key, err := s.Create(ctx, "monitoring")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Validate(ctx, key); !ok {
		t.Fatal("la clave recién creada no valida")
	}
	keys, err := s.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(keys)
	if err != nil {
		t.Fatal(err)
	}
	var got []map[string]any
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"created_at", "last_used"} {
		v, _ := got[0][field].(string)
		if _, err := time.Parse(time.RFC3339, v); err != nil {
			t.Errorf("%s = %q, no es RFC 3339: %v", field, v, err)
		}
		if !strings.HasSuffix(v, "Z") {
			t.Errorf("%s = %q, esperaba el sufijo Z de UTC", field, v)
		}
	}
}
