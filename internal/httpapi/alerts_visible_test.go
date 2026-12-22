// alerts_visible_test.go — el endpoint que alimenta el panel y la campana
// tiene que devolver la alerta activa aunque haya muchas posteriores (#246).
// El frontend hace `alerts.filter(a => !a.acked)` y `a.some(x => !x.acked)`
// sobre ESTA respuesta, así que lo que no venga aquí no existe para el usuario.
package httpapi

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"easyzfs/internal/alerts"
	"easyzfs/internal/config"
	"easyzfs/internal/db"
	"easyzfs/internal/hub"
	"easyzfs/internal/model"
	"easyzfs/internal/settings"
)

func TestListAlertsReturnsBuriedActiveAlert(t *testing.T) {
	d, err := db.Open(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	ctx := context.Background()
	if err := db.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	st, err := settings.NewStore(d)
	if err != nil {
		t.Fatal(err)
	}
	al := alerts.New(d, hub.NewHub(), st)

	// Pool degradado, sin reconocer.
	al.RaiseKind(ctx, "crit", "pool:tank", "tank", "pool DEGRADED", "pool_state", nil)

	// 120 avisos posteriores que el usuario fue reconociendo.
	for i := 0; i < 120; i++ {
		if _, err := d.ExecContext(ctx,
			"INSERT INTO alerts(ts, level, source, target, message, acked_at) VALUES (?,?,?,?,?,?)",
			time.Now().UTC().Format(time.RFC3339), "warn", "scrub", "tank", "scrub terminado",
			time.Now().UTC().Format("2006-01-02 15:04:05"),
		); err != nil {
			t.Fatal(err)
		}
	}

	s := &Server{cfg: &config.Config{Mock: true}, alerter: al}
	rec := httptest.NewRecorder()
	s.listAlerts(rec, httptest.NewRequest("GET", "/api/alerts", nil))
	if rec.Code != 200 {
		t.Fatalf("código %d: %s", rec.Code, rec.Body.String())
	}

	var got []model.Alert
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}

	// Lo mismo que calcula el frontend para encender la campana.
	hasPending := false
	for _, a := range got {
		if !a.Acked {
			hasPending = true
		}
	}
	if !hasPending {
		t.Errorf("la respuesta no trae ninguna alerta sin reconocer: la campana se queda apagada con un pool DEGRADED (%d alertas devueltas)", len(got))
	}
}
