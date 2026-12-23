// migrate_version_test.go — de dónde sale la versión del esquema y qué se hace
// cuando no se puede saber.
//
// Lo que no puede volver a pasar: una base a la que le falta la tabla de
// versiones se tomaba por recién creada, se reaplicaban las migraciones desde la
// primera y el arranque moría en la segunda con "duplicate column name: target",
// que manda a mirar el esquema en vez de la restauración o la corrupción que lo
// causó (#308).
package db

import (
	"context"
	"strings"
	"testing"
)

func TestSchemaVersionBaseNuevaEsCero(t *testing.T) {
	ctx := context.Background()
	d, err := Open(t.TempDir() + "/nueva.db")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer d.Close()

	v, err := schemaVersion(ctx, d)
	if err != nil {
		t.Fatalf("una base vacía tiene que poder migrarse: %v", err)
	}
	if v != 0 {
		t.Errorf("versión %d en una base vacía", v)
	}
	if err := Migrate(ctx, d); err != nil {
		t.Fatalf("migrate: %v", err)
	}
}

// Migrar dos veces no reaplica nada: es lo que pasa en cada arranque.
func TestMigrateDosVecesSeguidasNoReaplica(t *testing.T) {
	ctx := context.Background()
	d, err := Open(t.TempDir() + "/dos.db")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer d.Close()
	if err := Migrate(ctx, d); err != nil {
		t.Fatalf("migrate 1: %v", err)
	}
	if err := Migrate(ctx, d); err != nil {
		t.Fatalf("migrate 2 (un arranque normal): %v", err)
	}
	v, err := schemaVersion(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	if v != len(migrations) {
		t.Errorf("versión %d, esperaba %d", v, len(migrations))
	}
}

// El caso del bug: esquema completo y tabla de versiones perdida.
func TestMigrateSinTablaDeVersionesLoDiceEnVezDeCulparAUnaMigracion(t *testing.T) {
	ctx := context.Background()
	d, err := Open(t.TempDir() + "/huerfana.db")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer d.Close()
	if err := Migrate(ctx, d); err != nil {
		t.Fatalf("migrate inicial: %v", err)
	}
	if _, err := d.ExecContext(ctx, "DROP TABLE migrations"); err != nil {
		t.Fatalf("drop: %v", err)
	}

	err = Migrate(ctx, d)
	if err == nil {
		t.Fatal("sigue adelante sin saber por qué versión va")
	}
	msg := err.Error()
	// Lo que el administrador tiene que leer: qué falta y qué hacer.
	for _, quiero := range []string{"migrations", "copia de seguridad"} {
		if !strings.Contains(msg, quiero) {
			t.Errorf("el error no menciona %q: %s", quiero, msg)
		}
	}
	// Y lo que NO puede leer: la migración 2 no tiene la culpa de nada.
	for _, no := range []string{"duplicate column", "migración 2"} {
		if strings.Contains(msg, no) {
			t.Errorf("el error sigue culpando a una migración (%q): %s", no, msg)
		}
	}
	// Los datos siguen ahí: esto es un arranque abortado, no una pérdida.
	var n int
	if err := d.QueryRowContext(ctx, "SELECT COUNT(*) FROM users").Scan(&n); err != nil {
		t.Errorf("la tabla users ya no se puede leer: %v", err)
	}
}

// Tabla de versiones presente pero ilegible (otra forma, de una restauración
// rara o de una corrupción): el error es el que es, no "duplicate column name".
func TestMigrateConTablaDeVersionesIlegibleDevuelveElErrorDeVerdad(t *testing.T) {
	ctx := context.Background()
	d, err := Open(t.TempDir() + "/rara.db")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer d.Close()
	if err := Migrate(ctx, d); err != nil {
		t.Fatalf("migrate inicial: %v", err)
	}
	if _, err := d.ExecContext(ctx, "DROP TABLE migrations"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.ExecContext(ctx, "CREATE TABLE migrations (otra_cosa INTEGER)"); err != nil {
		t.Fatal(err)
	}

	err = Migrate(ctx, d)
	if err == nil {
		t.Fatal("da por buena una tabla de versiones que no se puede leer")
	}
	if strings.Contains(err.Error(), "duplicate column") {
		t.Errorf("reaplica las migraciones en vez de devolver el error de lectura: %v", err)
	}
	if !strings.Contains(err.Error(), "versión del esquema") {
		t.Errorf("el error no dice que el problema es leer la versión: %v", err)
	}
}

// Si falla la PRIMERA lectura (la de sqlite_master, que existe siempre), es un
// problema de la base y no "una base nueva": bloqueo más allá del busy_timeout,
// corrupción, un fichero que no es una base. Se provoca con un handle cerrado,
// que es la única forma determinista de que esa consulta falle sin romper un
// fichero a propósito; lo que se mide es de dónde sale el error, no el motivo.
func TestMigrateNoTomaUnFalloDeLecturaPorUnaBaseNueva(t *testing.T) {
	ctx := context.Background()
	d, err := Open(t.TempDir() + "/cerrada.db")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}

	err = Migrate(ctx, d)
	if err == nil {
		t.Fatal("dice que ha migrado una base que ni siquiera puede leer")
	}
	if !strings.Contains(err.Error(), "leer el esquema") {
		t.Errorf("el error no viene de la lectura del esquema, así que se dio la base por nueva y se intentó migrar: %v", err)
	}
}

// Una base con tablas ajenas y sin 'migrations' tampoco se toma por nueva: si se
// reaplicara el esquema sobre una base que no es la nuestra, lo que haya dentro
// deja de ser asunto conocido.
func TestMigrateNoSeAdueñaDeUnaBaseAjena(t *testing.T) {
	ctx := context.Background()
	d, err := Open(t.TempDir() + "/ajena.db")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer d.Close()
	if _, err := d.ExecContext(ctx, "CREATE TABLE cosas_de_otro (id INTEGER PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}

	if err := Migrate(ctx, d); err == nil {
		t.Error("migra sobre una base que no es suya sin decir nada")
	}
	var n int
	if err := d.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='cosas_de_otro'").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Error("la tabla ajena ha desaparecido")
	}
}
