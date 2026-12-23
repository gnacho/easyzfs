// settings_validation_test.go — lo que PUT /api/settings acepta es lo que queda
// guardado.
//
// Lo que no puede volver a pasar: los ajustes se comprobaban en dos sitios, el
// handler (que devolvía 400) y Store.Save (que corregía en silencio), y las dos
// listas se separaron. Los campos de la copia de seguridad solo estaban en la
// segunda, así que pedir 60 días de retención contestaba 204 y guardaba 3: desde
// fuera, "guardado" y "no guardado" se veían exactamente igual (#318).
package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"easyzfs/internal/actions"
	"easyzfs/internal/auth"
	"easyzfs/internal/config"
	"easyzfs/internal/db"
	"easyzfs/internal/settings"
	"easyzfs/internal/users"
)

func servidorAjustes(t *testing.T) (http.Handler, *http.Cookie, *sql.DB) {
	t.Helper()
	resetRateGuard()
	t.Cleanup(resetRateGuard)
	d, err := db.Open(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if err := db.Migrate(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	us := users.NewStore(d)
	if err := us.Bootstrap(context.Background(), "adminpass-largo"); err != nil {
		t.Fatal(err)
	}
	am := auth.NewManager(d, []byte("secreto-de-prueba-32-bytes-xxxxxxxx"), false)
	st, err := settings.NewStore(d)
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(Deps{
		Cfg: &config.Config{}, DB: d, Auth: am, Users: us,
		Settings: st, Actions: actions.NewService(d),
	})
	cookie, err := am.CreateSession(context.Background(), "admin")
	if err != nil {
		t.Fatal(err)
	}
	return srv.Handler(), cookie, d
}

// ajustesValidos — una configuración que el handler debe aceptar entera.
func ajustesValidos() settingsBody {
	return settingsBody{
		Lang: "es", CapWarnPct: 80, CapCritPct: 90,
		DiskTempHDDWarn: 60, DiskTempHDDCrit: 65,
		DiskTempSSDWarn: 70, DiskTempSSDCrit: 75,
		DiskTempNVMeWarn: 80, DiskTempNVMeCrit: 85,
		NotifyScrubErrors: true, NotifySmartChange: true, DemoEnabled: true,
		BackupEnabled: true, BackupFreqHours: 24, BackupRetentionDays: 3,
	}
}

// guardaAjustes — PUT y, si lo acepta, el GET de vuelta.
func guardaAjustes(t *testing.T, h http.Handler, c *http.Cookie, b settingsBody) (int, map[string]any, string) {
	t.Helper()
	raw, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	// El barrido hace muchas más mutaciones por minuto de las que un humano
	// haría, y el limitador de /api responde 429 a partir de cierto ritmo. Aquí
	// se mide la validación, no el limitador, así que se reinicia su contador.
	resetRateGuard()
	req := httptest.NewRequest("PUT", "/api/settings", strings.NewReader(string(raw)))
	req.AddCookie(c)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	g := httptest.NewRecorder()
	greq := httptest.NewRequest("GET", "/api/settings", nil)
	greq.AddCookie(c)
	h.ServeHTTP(g, greq)
	var leido map[string]any
	if err := json.Unmarshal(g.Body.Bytes(), &leido); err != nil {
		t.Fatalf("GET /api/settings no devolvió JSON: %s", g.Body.String())
	}
	return w.Code, leido, strings.TrimSpace(w.Body.String())
}

// El guardarraíl: para CADA campo numérico del cuerpo, con valores dentro y
// fuera de rango, si el handler contesta que sí, lo guardado es lo pedido. Va
// por reflexión a propósito: un campo nuevo que el handler no valide y Save
// corrija entra solo en este test, sin que nadie se acuerde de añadirlo.
func TestLoQueElHandlerAceptaSeGuardaTalCual(t *testing.T) {
	h, cookie, _ := servidorAjustes(t)
	base := ajustesValidos()
	tipo := reflect.TypeOf(base)

	for i := 0; i < tipo.NumField(); i++ {
		campo := tipo.Field(i)
		if campo.Type.Kind() != reflect.Int {
			continue
		}
		nombre := strings.Split(campo.Tag.Get("json"), ",")[0]
		if nombre == "" {
			continue
		}
		for _, valor := range []int{-1, 0, 1, 5, 24, 30, 31, 60, 101, 999} {
			caso := base
			reflect.ValueOf(&caso).Elem().Field(i).SetInt(int64(valor))

			code, leido, cuerpo := guardaAjustes(t, h, cookie, caso)
			switch code {
			case http.StatusNoContent, http.StatusOK:
				bruto, ok := leido[nombre]
				if !ok {
					t.Errorf("%s: aceptado pero GET /api/settings no devuelve el campo", nombre)
					continue
				}
				num, ok := bruto.(float64)
				if !ok {
					t.Errorf("%s: GET devuelve %T, esperaba un número", nombre, bruto)
					continue
				}
				if int(num) != valor {
					t.Errorf("%s=%d: el handler contestó %d y lo guardado es %d; "+
						"aceptar y cambiar el valor en silencio es el bug de #318",
						nombre, valor, code, int(num))
				}
			case http.StatusBadRequest:
				// Rechazar está bien, pero el motivo tiene que nombrar el campo:
				// un 400 que habla de otra cosa manda a mirar donde no es.
				if !strings.Contains(cuerpo, nombre) {
					t.Errorf("%s=%d: rechazado con un motivo que no lo menciona: %s", nombre, valor, cuerpo)
				}
			default:
				t.Errorf("%s=%d: código inesperado %d (%s)", nombre, valor, code, cuerpo)
			}
			// Y la configuración vuelve a un estado válido para el siguiente.
			if code == http.StatusNoContent || code == http.StatusOK {
				guardaAjustes(t, h, cookie, base)
			}
		}
	}
}

// Los casos exactos que se midieron en la issue, por su nombre, para que el
// motivo de este test se lea sin reconstruirlo.
func TestLosCamposDeLaCopiaDeSeguridadSeRechazanConMotivo(t *testing.T) {
	h, cookie, _ := servidorAjustes(t)
	casos := []struct {
		nombre string
		ajusta func(*settingsBody)
		espera string
	}{
		{"retención de 60 días", func(b *settingsBody) { b.BackupRetentionDays = 60 }, "backup_retention_days"},
		{"retención de 0 días", func(b *settingsBody) { b.BackupRetentionDays = 0 }, "backup_retention_days"},
		{"frecuencia de 5 horas", func(b *settingsBody) { b.BackupFreqHours = 5 }, "backup_freq_hours"},
		{"idioma inventado", func(b *settingsBody) { b.Lang = "klingon" }, "lang"},
	}
	for _, c := range casos {
		b := ajustesValidos()
		c.ajusta(&b)
		code, _, cuerpo := guardaAjustes(t, h, cookie, b)
		if code != http.StatusBadRequest {
			t.Errorf("%s: contestó %d, esperaba 400 (antes decía 204 y guardaba otra cosa)", c.nombre, code)
			continue
		}
		if !strings.Contains(cuerpo, c.espera) {
			t.Errorf("%s: el motivo no menciona %s: %s", c.nombre, c.espera, cuerpo)
		}
	}
}

// Y lo que sí vale se guarda: las frecuencias admitidas son las que dice el
// catálogo, no una lista repetida a mano en otro fichero.
func TestLasFrecuenciasAdmitidasSeGuardan(t *testing.T) {
	h, cookie, _ := servidorAjustes(t)
	for _, horas := range settings.FreqHoursAllowed() {
		b := ajustesValidos()
		b.BackupFreqHours = horas
		code, leido, cuerpo := guardaAjustes(t, h, cookie, b)
		if code != http.StatusNoContent && code != http.StatusOK {
			t.Errorf("%d h: rechazada siendo admitida (%d, %s)", horas, code, cuerpo)
			continue
		}
		if got := fmt.Sprintf("%v", leido["backup_freq_hours"]); got != fmt.Sprintf("%d", horas) {
			t.Errorf("%d h: guardado %s", horas, got)
		}
	}
}

// Una fila heredada con valores fuera de los límites de hoy (otra versión, o la
// base de datos editada a mano) no puede dejar los ajustes bloqueados: con
// Validate rechazando, si el GET devolviese esos valores, la interfaz los
// cargaría y cualquier guardado posterior saldría 400 por un campo que el
// usuario no ha tocado.
func TestUnaFilaHeredadaFueraDeRangoNoBloqueaElGuardado(t *testing.T) {
	h, cookie, d := servidorAjustes(t)
	_, err := d.Exec(`INSERT INTO settings(id, json) VALUES(1, ?)
		ON CONFLICT(id) DO UPDATE SET json=excluded.json`,
		`{"lang":"klingon","cap_warn_pct":80,"cap_crit_pct":90,
		  "disk_temp_hdd_warn":60,"disk_temp_hdd_crit":65,
		  "disk_temp_ssd_warn":70,"disk_temp_ssd_crit":75,
		  "disk_temp_nvme_warn":80,"disk_temp_nvme_crit":85,
		  "backup_enabled":true,"backup_freq_hours":5,"backup_retention_days":60}`)
	if err != nil {
		t.Fatal(err)
	}

	// Lo que se lee es lo que el sistema va a usar de verdad, no lo que hay
	// escrito en la fila.
	resetRateGuard()
	g := httptest.NewRecorder()
	greq := httptest.NewRequest("GET", "/api/settings", nil)
	greq.AddCookie(cookie)
	h.ServeHTTP(g, greq)
	var leido map[string]any
	if err := json.Unmarshal(g.Body.Bytes(), &leido); err != nil {
		t.Fatalf("GET: %s", g.Body.String())
	}
	for campo, quiero := range map[string]any{
		"lang": "auto", "backup_freq_hours": float64(24), "backup_retention_days": float64(3),
	} {
		if leido[campo] != quiero {
			t.Errorf("GET devuelve %s=%v, esperaba %v (el valor heredado no vale hoy)", campo, leido[campo], quiero)
		}
	}

	// Y guardar eso mismo, que es lo que hace la interfaz al tocar cualquier
	// otra cosa, se acepta.
	raw, err := json.Marshal(leido)
	if err != nil {
		t.Fatal(err)
	}
	resetRateGuard()
	req := httptest.NewRequest("PUT", "/api/settings", strings.NewReader(string(raw)))
	req.AddCookie(cookie)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusNoContent && w.Code != http.StatusOK {
		t.Errorf("guardar lo que acaba de devolver el GET da %d (%s): los ajustes quedarían bloqueados",
			w.Code, strings.TrimSpace(w.Body.String()))
	}
}
