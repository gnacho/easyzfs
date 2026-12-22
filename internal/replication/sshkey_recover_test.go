// sshkey_recover_test.go — EnsureSSHKey tiene que sobrevivir a que falte el
// .pub con la privada presente, que es lo que deja un datadir lleno (#244):
// `rename` no necesita espacio libre y `WriteFile` sí.
package replication

import (
	"os"
	"path/filepath"
	"testing"
)

func pubFile(dir string) string  { return filepath.Join(dir, "ssh", "id_ed25519.pub") }
func privFile(dir string) string { return filepath.Join(dir, "ssh", "id_ed25519") }

// Lo que NO puede pasar: que al reconstruir el .pub salga una clave distinta.
// Sería peor que el fallo original, porque invalidaría los authorized_keys ya
// instalados en todos los destinos y rompería las replicaciones que funcionan.
func TestEnsureSSHKeyRebuildsTheSameKey(t *testing.T) {
	dir := t.TempDir()
	r := NewRunner(nil, nil, nil, nil, dir, false)

	want, err := r.EnsureSSHKey()
	if err != nil {
		t.Fatalf("primera llamada: %v", err)
	}
	privBefore, err := os.ReadFile(privFile(dir))
	if err != nil {
		t.Fatal(err)
	}

	if err := os.Remove(pubFile(dir)); err != nil {
		t.Fatal(err)
	}

	got, err := r.EnsureSSHKey()
	if err != nil {
		t.Fatalf("sin .pub: %v", err)
	}
	if got != want {
		t.Fatalf("la clave reconstruida NO es la misma:\n  antes: %s\n  ahora: %s", want, got)
	}

	// Y la privada no se ha tocado: regenerar el par sería la "solución"
	// equivocada.
	privAfter, err := os.ReadFile(privFile(dir))
	if err != nil {
		t.Fatal(err)
	}
	if string(privAfter) != string(privBefore) {
		t.Error("la clave PRIVADA cambió: se regeneró el par en vez de derivar el .pub")
	}

	// El .pub vuelve a estar en disco, para no derivarlo en cada petición.
	b, err := os.ReadFile(pubFile(dir))
	if err != nil {
		t.Fatalf("el .pub no se reescribió: %v", err)
	}
	if string(b) != want+"\n" {
		t.Errorf(".pub en disco = %q, esperaba %q", b, want+"\n")
	}
}

// El camino realista: la escritura del .pub falla (ENOSPC) después de que la
// privada ya esté puesta. Al resolverse la causa, tiene que recuperarse solo.
func TestEnsureSSHKeyRecoversAfterFailedPubWrite(t *testing.T) {
	dir := t.TempDir()
	r := NewRunner(nil, nil, nil, nil, dir, false)

	// Un directorio ocupando el nombre del .pub da el mismo fallo de
	// escritura que un sistema de ficheros lleno, sin necesitar uno.
	if err := os.MkdirAll(pubFile(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := r.EnsureSSHKey(); err == nil {
		t.Fatal("esperaba error al no poder escribir el .pub")
	}
	if _, err := os.Stat(privFile(dir)); err != nil {
		t.Fatalf("la privada tendría que haber quedado escrita: %v", err)
	}

	// El admin libera espacio / retira el estorbo.
	if err := os.Remove(pubFile(dir)); err != nil {
		t.Fatal(err)
	}
	pub, err := r.EnsureSSHKey()
	if err != nil {
		t.Fatalf("tras resolver la causa sigue roto: %v", err)
	}
	if pub == "" {
		t.Fatal("clave pública vacía")
	}
}

// Idempotencia normal: dos llamadas seguidas devuelven lo mismo y no rehacen
// nada.
func TestEnsureSSHKeyIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	r := NewRunner(nil, nil, nil, nil, dir, false)

	first, err := r.EnsureSSHKey()
	if err != nil {
		t.Fatal(err)
	}
	st1, err := os.Stat(privFile(dir))
	if err != nil {
		t.Fatal(err)
	}
	second, err := r.EnsureSSHKey()
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Errorf("no idempotente:\n  1: %s\n  2: %s", first, second)
	}
	st2, err := os.Stat(privFile(dir))
	if err != nil {
		t.Fatal(err)
	}
	if !st1.ModTime().Equal(st2.ModTime()) {
		t.Error("la privada se reescribió en la segunda llamada")
	}
	if st1.Mode().Perm() != 0o600 {
		t.Errorf("permisos de la privada = %o, esperaba 600", st1.Mode().Perm())
	}
}

// Una privada ilegible (permisos, E/S) no puede confundirse con "no hay
// privada": generar encima dejaría huérfana la que ya estaba.
func TestEnsureSSHKeyDoesNotOverwriteUnreadablePrivateKey(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("como root todo es legible")
	}
	dir := t.TempDir()
	r := NewRunner(nil, nil, nil, nil, dir, false)
	if _, err := r.EnsureSSHKey(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(privFile(dir))
	if err != nil {
		t.Fatal(err)
	}

	// Directorio sin permiso de búsqueda: el Stat de la privada falla con
	// EACCES, que no es ErrNotExist.
	sshDir := filepath.Join(dir, "ssh")
	if err := os.Chmod(sshDir, 0o000); err != nil {
		t.Skipf("no se pudo restringir el directorio: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(sshDir, 0o700) })

	if _, err := r.EnsureSSHKey(); err == nil {
		t.Error("esperaba error con el directorio ilegible, no una clave nueva")
	}

	if err := os.Chmod(sshDir, 0o700); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(privFile(dir))
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Error("la privada se sobrescribió tras un Stat que falló por permisos")
	}
}
