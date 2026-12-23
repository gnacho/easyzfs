package backup

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// #404: un segundo respaldo en el mismo segundo fallaba y su limpieza borraba
// el primero. Ahora falla sin tocar nada.
func TestDosRespaldosEnElMismoSegundoNoBorranElPrimero(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	f1, err := s.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	f2, err := s.Run(ctx)
	if f2 != nil && f2.Name != f1.Name {
		t.Skip("el segundo Run cayó en otro segundo: no reproduce el choque")
	}
	if err == nil {
		t.Error("el segundo Run en el mismo segundo no devolvió error")
	}
	p := filepath.Join(s.dir, f1.Name)
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("el primer respaldo ha desaparecido: %v", err)
	}
	if err := CheckSQLite(p); err != nil {
		t.Errorf("el primer respaldo ya no es una BD válida: %v", err)
	}
}
