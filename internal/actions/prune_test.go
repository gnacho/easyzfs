// prune_test.go — #237. SnapshotPrune es la única función que ejecuta
// `zfs destroy` en bucle y no tenía un solo test. Estos fijan qué se borra y,
// sobre todo, qué NO.
package actions

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"easyzfs/internal/db"
)

const (
	epochOld    = "1600000000" // 2020
	epochFuture = "4100000000" // 2099
)

var pruneCutoff = time.Unix(1700000000, 0) // nov-2023

// pruneJob — job que poda en el arnés (#395).
const pruneJob = 7

// pruneHarness monta un zfs falso que sirve `table` ante `zfs list` y anota
// cada `zfs destroy`. Devuelve lo destruido, en orden.
func pruneHarness(t *testing.T, table, dataset string) ([]string, int, error) {
	t.Helper()
	return pruneHarnessDesde(t, table, dataset, time.Unix(1500000000, 0))
}

// pruneHarnessDesde — lo mismo, con la fecha de alta del job.
func pruneHarnessDesde(t *testing.T, table, dataset string, jobCreated time.Time) ([]string, int, error) {
	t.Helper()
	dir := t.TempDir()
	logf := filepath.Join(dir, "destroy.log")
	tablef := filepath.Join(dir, "table.tsv")
	if err := os.WriteFile(tablef, []byte(table), 0o644); err != nil {
		t.Fatal(err)
	}
	bins := map[string]string{
		"zfs": "#!/bin/sh\n" +
			"if [ \"$1\" = list ]; then cat " + tablef + "; exit 0; fi\n" +
			"if [ \"$1\" = destroy ]; then echo \"$2\" >> " + logf + "; exit 0; fi\n" +
			"exit 9\n",
		// executil antepone `sudo -n` cuando no somos root: lo descarta.
		"sudo": "#!/bin/sh\nwhile [ $# -gt 0 ]; do case \"$1\" in -*) shift;; *) break;; esac; done\nexec \"$@\"\n",
	}
	for name, body := range bins {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	d, err := db.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if err := db.Migrate(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	n, err := NewService(d).SnapshotPrune(context.Background(), "test", dataset, pruneJob, jobCreated, pruneCutoff)

	b, _ := os.ReadFile(logf)
	var got []string
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if l != "" {
			got = append(got, l)
		}
	}
	return got, n, err
}

func row(name, epoch string) string { return name + "\t" + epoch }

// El contrato que no tenía red: el dataset y su árbol, solo lo automático,
// solo lo anterior al corte.
func TestSnapshotPruneScope(t *testing.T) {
	table := strings.Join([]string{
		row("tank/datos@easyzfs-auto-20200101-0300", epochOld),      // sí
		row("tank/datos/hijo@easyzfs-auto-20200101-0300", epochOld), // sí (el scheduler crea con -r)
		row("tank/datos@easyzfs-auto-20990101-0300", epochFuture),   // no: posterior al corte
		row("tank/datos@manual-mio", epochOld),                      // no: no es automático
		row("tank/otro@easyzfs-auto-20200101-0300", epochOld),       // no: fuera del árbol
		row("tank/datos2@easyzfs-auto-20200101-0300", epochOld),     // no: colisión de prefijo
	}, "\n") + "\n"

	got, n, err := pruneHarness(t, table, "tank/datos")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"tank/datos@easyzfs-auto-20200101-0300",
		"tank/datos/hijo@easyzfs-auto-20200101-0300",
	}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("destruidos = %v\nesperados   = %v", got, want)
	}
	if n != 2 {
		t.Errorf("n = %d, esperado 2", n)
	}
}

// Un snapshot que alguien creó a mano con el prefijo NO es nuestro. Antes se
// borraba: el filtro era HasPrefix a secas.
func TestSnapshotPruneLeavesHandMadeNames(t *testing.T) {
	for _, name := range []string{
		"easyzfs-auto-antes-de-migrar",
		"easyzfs-auto-backup",
		"easyzfs-auto-",
		"easyzfs-auto-2020010-0300",      // un dígito de menos
		"easyzfs-auto-20200101-03000",    // uno de más
		"easyzfs-auto-20201301-0300",     // mes 13
		"easyzfs-auto-20200101-0300-bis", // sufijo extra
	} {
		got, n, err := pruneHarness(t, row("tank/datos@"+name, epochOld)+"\n", "tank/datos")
		if err != nil {
			t.Fatal(err)
		}
		if n != 0 || len(got) > 0 {
			t.Errorf("%q: destruidos %v (n=%d); solo se poda lo que crea el scheduler", name, got, n)
		}
	}
}

// Y sigue podando lo que el scheduler crea de verdad, en formato real.
func TestSnapshotPruneAcceptsSchedulerNames(t *testing.T) {
	name := "easyzfs-auto-" + time.Unix(1600000000, 0).Format("20060102-1504")
	got, n, err := pruneHarness(t, row("tank/datos@"+name, epochOld)+"\n", "tank/datos")
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 || len(got) != 1 {
		t.Errorf("%q no se podó (destruidos=%v n=%d), y lo crea el propio scheduler", name, got, n)
	}
}

// Fecha ilegible = no se toca. Con el error de ParseInt ignorado, epoch se
// quedaba en 0 (1970) y estos cuatro se destruían, el último por desbordar.
func TestSnapshotPruneSkipsUnreadableDates(t *testing.T) {
	table := strings.Join([]string{
		row("tank/datos@easyzfs-auto-20200101-0301", "-"),
		row("tank/datos@easyzfs-auto-20200101-0302", "noesunnumero"),
		row("tank/datos@easyzfs-auto-20200101-0303", ""),
		row("tank/datos@easyzfs-auto-20200101-0304", "99999999999999999999"),
	}, "\n") + "\n"

	got, n, err := pruneHarness(t, table, "tank/datos")
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 || len(got) > 0 {
		t.Errorf("destruidos %v (n=%d) con fechas ilegibles: en una ruta destroy, lo que no se puede leer no se borra", got, n)
	}
}

// Un dataset vacío no puede podar nada: ninguna fila está en su árbol.
func TestSnapshotPruneEmptyDatasetDestroysNothing(t *testing.T) {
	got, n, err := pruneHarness(t, row("tank/datos@easyzfs-auto-20200101-0300", epochOld)+"\n", "")
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 || len(got) > 0 {
		t.Errorf("destruidos %v (n=%d) con dataset vacío", got, n)
	}
}

// #395: retención por job. El job 7 (horario, retención corta) no puede podar
// los snapshots del job 8 (diario, retención larga) del mismo árbol. Los
// nombres de antes de #395 no dicen de quién son: los sigue podando cualquiera.
func TestSnapshotPruneSoloLoDelJob(t *testing.T) {
	table := strings.Join([]string{
		row("tank/datos@easyzfs-auto-20200101-0300-j7", epochOld),      // sí: del job 7
		row("tank/datos/hijo@easyzfs-auto-20200101-0300-j7", epochOld), // sí: del job 7, en el árbol
		row("tank/datos@easyzfs-auto-20200101-0000-j8", epochOld),      // no: del job 8
		row("tank/datos/hijo@easyzfs-auto-20200101-0000-j8", epochOld), // no: del job 8
		row("tank/datos@easyzfs-auto-20200101-0000-j70", epochOld),     // no: 70 no es 7
		row("tank/datos@easyzfs-auto-20200101-0100", epochOld),         // sí: anterior a #395
		row("tank/datos@easyzfs-auto-20200101-0300-j7x", epochOld),     // no: no es nuestro
		row("tank/datos@easyzfs-auto-20990101-0300-j7", epochFuture),   // no: posterior al corte
	}, "\n") + "\n"

	got, n, err := pruneHarness(t, table, "tank/datos")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"tank/datos@easyzfs-auto-20200101-0300-j7",
		"tank/datos/hijo@easyzfs-auto-20200101-0300-j7",
		"tank/datos@easyzfs-auto-20200101-0100",
	}
	if strings.Join(got, " ") != strings.Join(want, " ") || n != 3 {
		t.Errorf("destruidos = %v (n=%d)\nesperados   = %v", got, n, want)
	}
}

// Un snapshot con el id del job pero anterior a su alta lo dejó otro job que
// tuvo antes ese id: el nuevo no le aplica su retención.
func TestSnapshotPruneRespetaLoAnteriorAlJob(t *testing.T) {
	table := strings.Join([]string{
		row("tank/datos@easyzfs-auto-20200913-1226-j7", epochOld),     // no: anterior al job
		row("tank/datos@easyzfs-auto-20210101-0000-j7", "1610000000"), // sí: suyo
		row("tank/datos@easyzfs-auto-20200913-1226", epochOld),        // sí: nombre antiguo, sin dueño
	}, "\n") + "\n"
	got, _, err := pruneHarnessDesde(t, table, "tank/datos", time.Unix(1605000000, 0))
	if err != nil {
		t.Fatal(err)
	}
	want := "tank/datos@easyzfs-auto-20210101-0000-j7 tank/datos@easyzfs-auto-20200913-1226"
	if strings.Join(got, " ") != want {
		t.Errorf("destruidos = %v\nesperados   = %s", got, want)
	}
}
