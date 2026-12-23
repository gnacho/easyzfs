// inspect_test.go — el inventario de helpers en disco, que es lo que permite
// avisar al administrador. La sincronización automática no arranca sola en un
// host que ya existe: la hace el easyzfs-apply.sh INSTALADO, y el de antes de
// #290 no sincroniza nada, ni siquiera a sí mismo. Sin este aviso, un host
// instalado hace meses se queda con sus helpers viejos para siempre y nadie se
// entera.
package deploy

import (
	"os"
	"path/filepath"
	"testing"
)

// raizFalsa — un host de mentira: el catálogo se busca bajo un temporal.
// contenido decide qué hay en cada ruta; lo que no aparezca, no existe.
func raizFalsa(t *testing.T, contenido map[string][]byte) string {
	t.Helper()
	raiz := t.TempDir()
	anterior := rootPrefix
	rootPrefix = raiz
	t.Cleanup(func() { rootPrefix = anterior })
	for _, h := range Helpers() {
		data, ok := contenido[h.Name]
		if !ok {
			continue
		}
		ruta := filepath.Join(raiz, h.Path)
		if err := os.MkdirAll(filepath.Dir(ruta), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(ruta, data, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return raiz
}

// todosAlDia — el contenido que hace que cada helper sea el de esta versión.
func todosAlDia() map[string][]byte {
	m := map[string][]byte{}
	for _, h := range Helpers() {
		m[h.Name] = h.Data
	}
	return m
}

func estadoDe(t *testing.T, nombre string) State {
	t.Helper()
	for _, s := range Inspect() {
		if s.Name == nombre {
			return s
		}
	}
	t.Fatalf("Inspect() no devuelve nada para %s", nombre)
	return State{}
}

// Un host con los helpers de esta versión no tiene nada que decir: avisar aquí
// sería un aviso permanente, y un aviso permanente no lo lee nadie.
func TestInspectNoAvisaConTodoAlDia(t *testing.T) {
	raizFalsa(t, todosAlDia())

	if got := StaleHelpers(); len(got) != 0 {
		t.Errorf("avisa con todo al día: %+v", got)
	}
	for _, s := range Inspect() {
		if s.Status != StateOK {
			t.Errorf("%s: estado %q, esperaba %q", s.Name, s.Status, StateOK)
		}
		if s.Stale() {
			t.Errorf("%s: cuenta como desfasado estando al día", s.Name)
		}
	}
}

// Lo que no puede volver a pasar: un binario al día con el easyzfs-sysd del día
// de la instalación, y la interfaz callada.
func TestInspectDetectaHelperDeOtraVersion(t *testing.T) {
	c := todosAlDia()
	c["easyzfs-sysd"] = []byte("#!/usr/bin/env bash\n# el de hace seis meses\n")
	raizFalsa(t, c)

	s := estadoDe(t, "easyzfs-sysd")
	if s.Status != StateStale {
		t.Errorf("estado %q, esperaba %q", s.Status, StateStale)
	}
	if !s.Stale() {
		t.Error("no cuenta como desfasado")
	}
	stale := StaleHelpers()
	if len(stale) != 1 || stale[0].Name != "easyzfs-sysd" {
		t.Errorf("StaleHelpers() devuelve %+v, esperaba solo easyzfs-sysd", stale)
	}
}

// Un helper que no está es peor que uno viejo: la operación que lo necesita
// falla entera. Cuenta igual, y el aviso dice cuál falta.
func TestInspectDetectaHelperAusente(t *testing.T) {
	c := todosAlDia()
	delete(c, "easyzfs-hostns")
	raizFalsa(t, c)

	s := estadoDe(t, "easyzfs-hostns")
	if s.Status != StateMissing {
		t.Errorf("estado %q, esperaba %q", s.Status, StateMissing)
	}
	if !s.Stale() {
		t.Error("un helper ausente no cuenta como pendiente de instalar")
	}
	if s.Path == "" {
		t.Error("el aviso no dice qué ruta mirar")
	}
}

// Un helper que no se puede leer NO es un aviso: no se sabe si es el bueno, y
// gastar la atención del administrador en lo que no se sabe hace que acabe
// ignorando también lo que sí.
func TestInspectNoAvisaDeLoQueNoPuedeLeer(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("como root todo es legible; el caso no se puede montar")
	}
	raiz := raizFalsa(t, todosAlDia())
	h, ok := ByName("easyzfs-sysd")
	if !ok {
		t.Fatal("no está easyzfs-sysd en el catálogo")
	}
	ruta := filepath.Join(raiz, h.Path)
	if err := os.Chmod(ruta, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(ruta, 0o755) })

	s := estadoDe(t, "easyzfs-sysd")
	if s.Status != StateUnreadable {
		t.Errorf("estado %q, esperaba %q", s.Status, StateUnreadable)
	}
	if s.Stale() {
		t.Error("un helper ilegible cuenta como desfasado: eso es un aviso que nadie puede resolver")
	}
	if s.Detail == "" {
		t.Error("no dice por qué no se pudo leer")
	}
}

// El inventario cubre TODO el catálogo. Si alguien añade un helper empotrado y
// se olvida de esto, el aviso se calla justo para el nuevo.
func TestInspectCubreTodoElCatalogo(t *testing.T) {
	raizFalsa(t, todosAlDia())

	vistos := map[string]bool{}
	for _, s := range Inspect() {
		vistos[s.Name] = true
	}
	for _, h := range Helpers() {
		if !vistos[h.Name] {
			t.Errorf("%s está en el catálogo y no en el inventario", h.Name)
		}
	}
	if len(Inspect()) != len(Helpers()) {
		t.Errorf("inventario de %d entradas para %d helpers", len(Inspect()), len(Helpers()))
	}
}

// En producción las rutas son las absolutas del catálogo, sin prefijo. El
// prefijo es cosa de los tests y no puede filtrarse a la respuesta.
func TestInstalledPathSinPrefijoEsLaDelCatalogo(t *testing.T) {
	for _, h := range Helpers() {
		if got := h.InstalledPath(); got != h.Path {
			t.Errorf("%s: InstalledPath() = %s, el catálogo dice %s", h.Name, got, h.Path)
		}
	}
}
