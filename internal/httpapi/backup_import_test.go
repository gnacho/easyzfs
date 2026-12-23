// backup_import_test.go — qué pasa DESPUÉS de instalar la copia importada.
//
// Lo que no puede volver a pasar: el swap salía con código 0 y la unidad
// instalada es Restart=on-failure, así que systemd daba la salida por buena y
// el servicio se quedaba parado justo después de restaurar una copia de
// seguridad, sin nada que lo dijera (#312).
package httpapi

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// unidadInstalada — ruta del easyzfs.service que se instala en los hosts.
const unidadInstalada = "../../deploy/easyzfs.service"

// politicaDeReinicio — valor de Restart= de la unidad que se instala.
func politicaDeReinicio(t *testing.T) string {
	t.Helper()
	f, err := os.Open(unidadInstalada)
	if err != nil {
		t.Fatalf("no se puede leer la unidad que se instala (%s): %v", unidadInstalada, err)
	}
	defer f.Close()
	politica := ""
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		linea := strings.TrimSpace(sc.Text())
		if v, ok := strings.CutPrefix(linea, "Restart="); ok {
			politica = strings.TrimSpace(v) // la última gana, como en systemd
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("leyendo la unidad: %v", err)
	}
	return politica
}

// El código de salida y la política de reinicio son dos mitades de la misma
// decisión guardadas en ficheros distintos: el .go y el .service. Si alguien
// toca uno sin el otro, el servicio deja de volver tras importar.
func TestElCodigoDeSalidaDelImportCuadraConLaUnidad(t *testing.T) {
	politica := politicaDeReinicio(t)
	switch politica {
	case "always", "on-success":
		// Relanza pase lo que pase (o también con salida limpia).
	case "on-failure", "on-abnormal", "on-abort":
		if importExitCode == 0 {
			t.Errorf("la unidad es Restart=%s y el import sale con 0: systemd da la salida por buena y el servicio se queda parado tras restaurar una copia", politica)
		}
	case "", "no":
		t.Errorf("la unidad instalada no reinicia nunca (Restart=%q), así que importar una copia deja EasyZFS parado salga con el código que salga", politica)
	default:
		t.Errorf("política de reinicio desconocida %q: comprueba a mano si relanza tras el import", politica)
	}
}

// El swap completo: la importada pasa a ser la BD, la anterior se preserva, los
// restos WAL/SHM de la vieja se van y el proceso sale con un código que relanza.
func TestImportInstalaLaBDYSaleConUnCodigoQueRelanza(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "app.db")
	tmpPath := dbPath + ".import"
	escribir := func(p, c string) {
		if err := os.WriteFile(p, []byte(c), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	escribir(dbPath, "la de antes")
	escribir(dbPath+"-wal", "wal viejo")
	escribir(dbPath+"-shm", "shm viejo")
	escribir(tmpPath, "la importada")

	cerrada := false
	var codigo *int
	swapImportedDB(dbPath, tmpPath, func() error { cerrada = true; return nil },
		func(c int) { codigo = &c })

	if !cerrada {
		t.Error("no se cerró la BD antes de moverla")
	}
	if codigo == nil {
		t.Fatal("el swap no sale del proceso: systemd no relanza nada y la BD importada no se usa hasta el siguiente reinicio")
	}
	if *codigo == 0 {
		t.Errorf("sale con 0 y la unidad es Restart=%s: el servicio se queda parado", politicaDeReinicio(t))
	}
	if b, err := os.ReadFile(dbPath); err != nil || string(b) != "la importada" {
		t.Errorf("la BD en uso no es la importada: %q (%v)", b, err)
	}
	if b, err := os.ReadFile(dbPath + ".pre-import"); err != nil || string(b) != "la de antes" {
		t.Errorf("no se preservó la BD anterior: %q (%v)", b, err)
	}
	for _, resto := range []string{dbPath + "-wal", dbPath + "-shm"} {
		if _, err := os.Stat(resto); err == nil {
			t.Errorf("%s sigue ahí: pertenece a la BD anterior y la nueva lo tomaría por suyo", filepath.Base(resto))
		}
	}
}

// Si la importada no se puede instalar, se recupera la anterior y se sale
// IGUALMENTE con un código que relanza: quedarse parado con la BD buena en su
// sitio es la misma avería desde fuera.
func TestImportQueFallaRecuperaLaAnteriorYTambienRelanza(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "app.db")
	if err := os.WriteFile(dbPath, []byte("la de antes"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Sin fichero .import: el segundo rename falla.
	var codigo *int
	swapImportedDB(dbPath, dbPath+".import", nil, func(c int) { codigo = &c })

	if codigo == nil || *codigo == 0 {
		t.Errorf("tras un import fallido no sale con un código que relance (%v)", codigo)
	}
	if b, err := os.ReadFile(dbPath); err != nil || string(b) != "la de antes" {
		t.Errorf("la BD anterior no quedó en su sitio: %q (%v)", b, err)
	}
}

// El hook de salida tiene que seguir apuntando a la salida de verdad: las
// funciones no se comparan con == en Go, así que se mira el fuente. Una
// variable que se quedara apuntando a una función de test dejaría el swap sin
// salir, y la BD importada no se usaría hasta el siguiente reinicio.
func TestElHookDeSalidaSigueSiendoOsExit(t *testing.T) {
	if exitProcess == nil {
		t.Fatal("exitProcess sin asignar: el proceso no saldría tras el swap")
	}
	datos, err := os.ReadFile("backup_handlers.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(datos), "var exitProcess = os.Exit") {
		t.Error("exitProcess ya no apunta a os.Exit en backup_handlers.go")
	}
}
