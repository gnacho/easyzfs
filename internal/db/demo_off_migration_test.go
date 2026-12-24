package db

import (
	"context"
	"encoding/json"
	"testing"
)

// Una base de antes de #514 tiene demo_enabled=true escrito (Save guarda la
// estructura entera). La migración lo apaga una vez y no toca el resto.
func TestMigracionApagaElDemoDelLoginUnaVez(t *testing.T) {
	ctx := context.Background()
	d, err := Open(t.TempDir() + "/v26.db")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	for i, m := range migrations[:26] {
		if _, err := d.ExecContext(ctx, m); err != nil {
			t.Fatalf("migración %d: %v", i+1, err)
		}
		if _, err := d.ExecContext(ctx, "INSERT INTO migrations(version) VALUES (?)", i+1); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.ExecContext(ctx, `INSERT INTO settings(id, json) VALUES (1, '{"lang":"es","cap_warn_pct":70,"demo_enabled":true}')`); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	var raw string
	if err := d.QueryRowContext(ctx, "SELECT json FROM settings WHERE id=1").Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var st map[string]any
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		t.Fatalf("json roto tras migrar: %v (%s)", err, raw)
	}
	if st["demo_enabled"] != false || st["lang"] != "es" || st["cap_warn_pct"] != float64(70) {
		t.Fatalf("ajustes tras migrar: %s", raw)
	}

	// Si el admin lo vuelve a encender por API, otra pasada de Migrate no lo
	// apaga: la migración ya está registrada.
	if _, err := d.ExecContext(ctx, `UPDATE settings SET json = json_set(json, '$.demo_enabled', json('true'))`); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	if err := d.QueryRowContext(ctx, "SELECT json_extract(json, '$.demo_enabled') FROM settings").Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if raw != "1" {
		t.Fatalf("la segunda pasada lo volvió a tocar: %s", raw)
	}
}
