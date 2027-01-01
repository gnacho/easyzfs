package httpapi

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"easyzfs/internal/apikeys"
	"easyzfs/internal/auth"
	"easyzfs/internal/config"
	"easyzfs/internal/db"
	"easyzfs/internal/hub"
	"easyzfs/internal/users"
)

// El stream de eventos abierto se corta cuando la credencial con la que se
// abrió deja de valer, y sigue vivo mientras vale.
func TestEventosSeCortanAlPerderElAcceso(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name   string
		apiKey bool
		revoke func(am *auth.Manager, us *users.Store, ks *apikeys.Store, cookie string) error
	}{
		{"cierre de sesión", false, func(am *auth.Manager, _ *users.Store, _ *apikeys.Store, cookie string) error {
			am.DestroySession(ctx, cookie)
			return nil
		}},
		{"usuario borrado", false, func(_ *auth.Manager, us *users.Store, _ *apikeys.Store, _ string) error {
			return us.Delete(ctx, "pepe")
		}},
		{"API key borrada", true, func(_ *auth.Manager, _ *users.Store, ks *apikeys.Store, _ string) error {
			return ks.Delete(ctx, 1)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			d, err := db.Open(t.TempDir() + "/test.db")
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			if err := db.Migrate(ctx, d); err != nil {
				t.Fatal(err)
			}
			us := users.NewStore(d)
			for user, role := range map[string]string{"admin": "admin", "pepe": "user"} {
				if err := us.Create(ctx, user, "password-larga-123", role); err != nil {
					t.Fatal(err)
				}
			}
			am := auth.NewManager(d, []byte("secreto-de-prueba-32-bytes-xxxxxxxx"), false)
			ks := apikeys.NewStore(d)
			key, err := ks.Create(ctx, "lectura")
			if err != nil {
				t.Fatal(err)
			}
			am.SetAPIKeys(ks)
			cookie, err := am.CreateSession(ctx, "pepe")
			if err != nil {
				t.Fatal(err)
			}
			h := hub.NewHub()
			h.Heartbeat = 20 * time.Millisecond
			srv := httptest.NewServer(NewServer(Deps{
				Cfg: &config.Config{}, DB: d, Auth: am, Users: us, Hub: h,
			}).Handler())
			defer srv.Close()

			reqCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			req, err := http.NewRequestWithContext(reqCtx, "GET", srv.URL+"/api/events", nil)
			if err != nil {
				t.Fatal(err)
			}
			if c.apiKey {
				req.Header.Set("Authorization", "Bearer "+key)
			} else {
				req.AddCookie(cookie)
			}
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			if res.StatusCode != http.StatusOK {
				t.Fatalf("status %d", res.StatusCode)
			}
			closed := make(chan struct{})
			go func() {
				_, _ = io.Copy(io.Discard, res.Body)
				close(closed)
			}()

			select {
			case <-closed:
				t.Fatal("el stream se ha cortado con la credencial en vigor")
			case <-time.After(200 * time.Millisecond):
			}
			if err := c.revoke(am, us, ks, cookie.Value); err != nil {
				t.Fatal(err)
			}
			select {
			case <-closed:
			case <-time.After(3 * time.Second):
				t.Error("el stream sigue abierto")
			}
		})
	}
}
