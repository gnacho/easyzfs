package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

// #384: la importación solo debe aceptar bases con las que EasyZFS arranque.
func TestCheckImportable(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	buena := filepath.Join(dir, "buena.db")
	d, err := Open(buena)
	if err != nil {
		t.Fatal(err)
	}
	if err := Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	d.Close()
	if err := CheckImportable(ctx, buena); err != nil {
		t.Fatalf("una base de EasyZFS se rechazó: %v", err)
	}

	casos := map[string]struct{ sql, motivo string }{
		"de otra aplicacion": {"CREATE TABLE notes(id INTEGER PRIMARY KEY, body TEXT);", "migrations"},
		"vacia":              {"PRAGMA user_version=0;", "vacía"},
		"de una version mas nueva": {"CREATE TABLE migrations(version INTEGER PRIMARY KEY); " +
			"CREATE TABLE users(name TEXT); INSERT INTO migrations VALUES(999);", "más nueva"},
		"sin usuarios": {"CREATE TABLE migrations(version INTEGER PRIMARY KEY); " +
			"INSERT INTO migrations VALUES(1);", "usuarios"},
	}
	for nombre, c := range casos {
		t.Run(nombre, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "x.db")
			d, err := sql.Open("sqlite", "file:"+p)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := d.Exec(c.sql); err != nil {
				t.Fatal(err)
			}
			d.Close()
			err = CheckImportable(ctx, p)
			if err == nil || !strings.Contains(err.Error(), c.motivo) {
				t.Fatalf("err = %v, esperaba un rechazo que mencione %q", err, c.motivo)
			}
		})
	}
}
