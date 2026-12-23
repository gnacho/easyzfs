// schema_declarado_test.go — lo que las migraciones DICEN que crean tiene que
// estar en la base después de migrar.
//
// El agujero que cubre: una migración puede llevar varias sentencias en la misma
// cadena (la 14 trae dos ALTER y un CREATE TABLE), y el registro de la versión
// se inserta pase lo que pase con la segunda y la tercera. Si el driver
// ejecutara solo la primera, el esquema quedaría a medias y marcado como
// aplicado, que es la peor combinación: no hay error, no hay reintento, y la
// tabla que falta se descubre el día que alguien activa esa función.
package db

import (
	"context"
	"regexp"
	"sort"
	"strings"
	"testing"
)

var (
	reCreateTabla = regexp.MustCompile(`(?i)CREATE\s+TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?([a-z_]+)`)
	reAddColumna  = regexp.MustCompile(`(?i)ALTER\s+TABLE\s+([a-z_]+)\s+ADD\s+COLUMN\s+([a-z_]+)`)
	reCreateIndex = regexp.MustCompile(`(?i)CREATE\s+(?:UNIQUE\s+)?INDEX\s+(?:IF\s+NOT\s+EXISTS\s+)?([a-z_]+)`)
)

// declarado — tablas, columnas añadidas e índices que las migraciones prometen.
func declarado() (tablas []string, columnas map[string][]string, indices []string) {
	columnas = map[string][]string{}
	todo := strings.Join(migrations, "\n") + "\n" + schemaV1
	for _, m := range reCreateTabla.FindAllStringSubmatch(todo, -1) {
		tablas = append(tablas, strings.ToLower(m[1]))
	}
	for _, m := range reAddColumna.FindAllStringSubmatch(todo, -1) {
		t := strings.ToLower(m[1])
		columnas[t] = append(columnas[t], strings.ToLower(m[2]))
	}
	for _, m := range reCreateIndex.FindAllStringSubmatch(todo, -1) {
		indices = append(indices, strings.ToLower(m[1]))
	}
	return
}

func TestElEsquemaAplicadoTieneTodoLoDeclarado(t *testing.T) {
	ctx := context.Background()
	d, err := Open(t.TempDir() + "/decl.db")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer d.Close()
	if err := Migrate(ctx, d); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	tablas, columnas, indices := declarado()
	if len(tablas) < 10 || len(columnas) == 0 || len(indices) == 0 {
		t.Fatalf("el escaneo de las migraciones no encontró casi nada (%d tablas, %d tablas con columnas añadidas, %d índices): el arnés no está midiendo",
			len(tablas), len(columnas), len(indices))
	}

	existe := func(tipo, nombre string) bool {
		var n int
		if err := d.QueryRowContext(ctx,
			"SELECT COUNT(*) FROM sqlite_master WHERE type=? AND lower(name)=?", tipo, nombre).Scan(&n); err != nil {
			t.Fatalf("sqlite_master: %v", err)
		}
		return n > 0
	}

	for _, tabla := range tablas {
		if !existe("table", tabla) {
			t.Errorf("la tabla %q la declara una migración y no está en la base", tabla)
		}
	}
	for _, idx := range indices {
		if !existe("index", idx) {
			t.Errorf("el índice %q lo declara una migración y no está en la base", idx)
		}
	}
	for tabla, cols := range columnas {
		filas, err := d.QueryContext(ctx, "SELECT lower(name) FROM pragma_table_info(?)", tabla)
		if err != nil {
			t.Fatalf("pragma_table_info(%s): %v", tabla, err)
		}
		presentes := map[string]bool{}
		for filas.Next() {
			var c string
			if err := filas.Scan(&c); err != nil {
				t.Fatal(err)
			}
			presentes[c] = true
		}
		filas.Close()
		sort.Strings(cols)
		for _, c := range cols {
			if !presentes[c] {
				t.Errorf("la columna %s.%s la añade una migración y no está en la base", tabla, c)
			}
		}
	}
}

// Y lo mismo tras migrar en dos tandas, que es lo que le pasa a un host que
// actualiza: la mitad del esquema ya estaba.
func TestMigrarEnDosTandasDejaElMismoEsquema(t *testing.T) {
	ctx := context.Background()
	ruta := t.TempDir() + "/dos.db"
	d, err := Open(ruta)
	if err != nil {
		t.Fatalf("open: %v", err)
	}

	// Primera tanda: solo hasta la mitad, como un host de una versión anterior.
	completas := migrations
	mitad := len(completas) / 2
	migrations = completas[:mitad]
	if err := Migrate(ctx, d); err != nil {
		migrations = completas
		d.Close()
		t.Fatalf("migrate (mitad): %v", err)
	}
	migrations = completas

	if err := Migrate(ctx, d); err != nil {
		d.Close()
		t.Fatalf("migrate (resto): %v", err)
	}
	var version int
	if err := d.QueryRowContext(ctx, "SELECT COALESCE(MAX(version),0) FROM migrations").Scan(&version); err != nil {
		d.Close()
		t.Fatalf("version: %v", err)
	}
	d.Close()
	if version != len(completas) {
		t.Errorf("versión %d tras las dos tandas, esperaba %d", version, len(completas))
	}

	tablas, columnas, _ := declarado()
	d2, err := Open(ruta)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer d2.Close()
	for _, tabla := range tablas {
		var n int
		if err := d2.QueryRowContext(ctx,
			"SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND lower(name)=?", tabla).Scan(&n); err != nil {
			t.Fatalf("sqlite_master: %v", err)
		}
		if n == 0 {
			t.Errorf("tras actualizar por tandas falta la tabla %q", tabla)
		}
	}
	for tabla, cols := range columnas {
		filas, err := d2.QueryContext(ctx, "SELECT lower(name) FROM pragma_table_info(?)", tabla)
		if err != nil {
			t.Fatalf("pragma_table_info(%s): %v", tabla, err)
		}
		presentes := map[string]bool{}
		for filas.Next() {
			var c string
			if err := filas.Scan(&c); err != nil {
				t.Fatal(err)
			}
			presentes[c] = true
		}
		filas.Close()
		for _, c := range cols {
			if !presentes[c] {
				t.Errorf("tras actualizar por tandas falta la columna %s.%s", tabla, c)
			}
		}
	}
}
