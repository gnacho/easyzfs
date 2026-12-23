package collectors

import "testing"

// La lista de datasets trae mounted y origin para que la vista ofrezca solo
// las acciones que ZFS aceptaría (#490).
func TestParseDatasetsLeeMontajeYOrigen(t *testing.T) {
	out := "tank\tfilesystem\tlz4\t100\t200\t0\t/tank\toff\t-\tyes\t-\n" +
		"tank/clon\tfilesystem\tlz4\t10\t200\t0\t/tank/clon\toff\t-\tyes\ttank/docs@a\n" +
		"tank/parado\tfilesystem\tzstd\t10\t200\t50\t/tank/parado\toff\t-\tno\t-\n" +
		"tank/vol\tvolume\tlz4\t10\t200\t0\t-\toff\t-\t-\t-\n" +
		"tank/corta\tfilesystem\tlz4\t10\t200\t0\t/tank/corta\toff\t-\n"
	ds := parseDatasets(out)
	if len(ds) != 4 {
		t.Fatalf("esperaba 4 datasets (la línea corta se descarta), hay %d: %+v", len(ds), ds)
	}
	casos := []struct{ name, typ, mounted, origin string }{
		{"tank", "fs", "yes", ""},
		{"tank/clon", "fs", "yes", "tank/docs@a"},
		{"tank/parado", "fs", "no", ""},
		{"tank/vol", "volume", "-", ""},
	}
	for i, c := range casos {
		d := ds[i]
		if d.Name != c.name || d.Type != c.typ || d.Mounted != c.mounted || d.Origin != c.origin {
			t.Errorf("fila %d: %+v, esperaba %+v", i, d, c)
		}
	}
	if ds[2].QuotaBytes != 50 {
		t.Errorf("cuota de tank/parado = %d, esperaba 50", ds[2].QuotaBytes)
	}
}
