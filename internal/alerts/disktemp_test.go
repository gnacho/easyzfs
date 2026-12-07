package alerts

import (
	"context"
	"testing"

	"easyzfs/internal/model"
)

// TestEvaluateDisksUmbralesPorTipo fija los umbrales por clase de disco
// (issue #166): un NVMe a 62 °C no debe avisar (su umbral es 80) mientras que
// un HDD a 62 °C sí (umbral 60), y cada clase tiene su nivel crítico.
func TestEvaluateDisksUmbralesPorTipo(t *testing.T) {
	a, closeDB := newTestAlerter(t)
	defer closeDB()
	ctx := context.Background()

	t62 := 62.0
	t66 := 66.0
	t86 := 86.0
	a.EvaluateDisks(ctx, []model.Disk{
		{Dev: "sda", Kind: "hdd", TempC: &t62, Smart: "ok"},
		{Dev: "sdb", Kind: "hdd", TempC: &t66, Smart: "ok"},
		{Dev: "nvme0n1", Kind: "nvme", TempC: &t62, Smart: "ok"},
		{Dev: "nvme1n1", Kind: "nvme", TempC: &t86, Smart: "ok"},
	})

	rows, err := a.db.Query("SELECT source, level FROM alerts ORDER BY source")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got := map[string]string{}
	for rows.Next() {
		var src, level string
		if err := rows.Scan(&src, &level); err != nil {
			t.Fatal(err)
		}
		got[src] = level
	}

	want := map[string]string{
		"disk.sda":     "warn", // HDD a 62: umbral aviso 60
		"disk.sdb":     "crit", // HDD a 66: umbral crítico 65
		"disk.nvme1n1": "crit", // NVMe a 86: umbral crítico 85
	}
	for src, level := range want {
		if got[src] != level {
			t.Errorf("%s = %q, esperaba %q", src, got[src], level)
		}
	}
	if _, ok := got["disk.nvme0n1"]; ok {
		t.Errorf("nvme a 62 °C generó alerta: los umbrales por tipo no se aplicaron")
	}
	for src := range got {
		if _, ok := want[src]; !ok {
			t.Errorf("alerta inesperada de %s", src)
		}
	}
}
