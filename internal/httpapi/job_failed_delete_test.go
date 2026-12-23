// job_failed_delete_test.go — borrar un job despeja su aviso job_failed, para
// que un job nuevo que herede el id avise de su primer fallo (#472).
package httpapi

import (
	"context"
	"database/sql"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"easyzfs/internal/alerts"
	"easyzfs/internal/hub"
	"easyzfs/internal/scheduler"
)

func TestBorrarJobDespejaSuAvisoDeFallo(t *testing.T) {
	s := setupLoteD(t, false)
	s.alerter = alerts.New(s.db, hub.NewHub(), nil)
	s.jstore = scheduler.NewStore(s.db)
	ctx := context.Background()
	id, err := s.jstore.Create(ctx, &scheduler.Job{Tipo: "trim", Target: "tank", Schedule: "daily@03:00", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	src := fmt.Sprintf("job:%d", id)
	scheduler.ReportJob(ctx, s.alerter, src, "trim tank", false, "boom")

	req := httptest.NewRequest("DELETE", fmt.Sprintf("/api/jobs/%d", id), strings.NewReader(`{"confirm":"tank"}`))
	req.SetPathValue("id", fmt.Sprint(id))
	rec := httptest.NewRecorder()
	s.deleteJob(rec, req)
	if rec.Code != 204 {
		t.Fatalf("delete: code=%d body=%s, esperaba 204", rec.Code, rec.Body)
	}
	var cleared sql.NullString
	if err := s.db.QueryRow("SELECT cleared_at FROM alerts WHERE source=? AND kind=?", src, scheduler.JobFailedKind).
		Scan(&cleared); err != nil {
		t.Fatalf("alerta job_failed: %v", err)
	}
	if !cleared.Valid {
		t.Errorf("tras borrar el job su alerta job_failed sigue activa sin despejar")
	}
}
