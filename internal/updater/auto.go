// auto.go - actualización automática semanal desde el punto de vista de la
// app (#434).
//
// El trabajo lo hacen dos scripts root: easyzfs-update-weekly.sh (timer
// semanal: descarga, verifica y delega) y easyzfs-apply.sh (instala, reinicia,
// comprueba que la versión nueva arranca y, si no, vuelve a la anterior). La
// app no puede tocar systemd porque corre como el usuario del servicio, así que
// todo se habla por ficheros del directorio de actualización, que es suyo:
//
//	.auto-update-off    lo escribe la app: el script semanal no hace nada
//	auto-update.status  lo escribe el script semanal: resultado de la última pasada
//	.update-failed      lo escribe apply.sh tras volver atrás: versión que no arrancó
//	.alive              lo escribe la app al escuchar: prueba de vida para apply.sh
package updater

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
)

// weeklyTimerUnit — unit que instala install.sh cuando el auto-update semanal
// está activo en el host. Sin ella, el interruptor de la UI no tiene efecto.
const weeklyTimerUnit = "/etc/systemd/system/easyzfs-update-weekly.timer"

// AutoUpdate — estado del auto-update semanal.
type AutoUpdate struct {
	// Enabled - no lo ha desactivado nadie desde la interfaz. Es lo que se
	// muestra en el interruptor, aunque el timer no esté instalado.
	Enabled bool `json:"enabled"`
	// Installed - el timer semanal existe en el host. Si no, el interruptor no
	// hace nada: lo instala el instalador (sin --no-auto-update).
	Installed bool `json:"installed"`
	// Last - última pasada del timer; nil si no ha corrido nunca con un
	// script que lo apunte.
	Last *AutoRun `json:"last,omitempty"`
}

// AutoRun - resultado de una pasada del script semanal.
type AutoRun struct {
	At      string `json:"at"`
	Result  string `json:"result"` // uptodate | updated | failed | disabled | skipped | error
	Version string `json:"version,omitempty"`
	Detail  string `json:"detail,omitempty"`
}

// UpdateFailure - versión que se instaló, no arrancó y fue retirada por
// apply.sh (failback). El script semanal no la vuelve a intentar hasta que se
// publique otra.
type UpdateFailure struct {
	Version string `json:"version"`
	From    string `json:"from,omitempty"`
	At      string `json:"at,omitempty"`
}

func (u *Updater) autoOffFile() string    { return filepath.Join(u.updateDir(), ".auto-update-off") }
func (u *Updater) autoStatusFile() string { return filepath.Join(u.updateDir(), "auto-update.status") }
func (u *Updater) failedFile() string     { return filepath.Join(u.updateDir(), ".update-failed") }

// AliveFile - donde la app deja su versión cuando ya escucha.
func (u *Updater) AliveFile() string { return filepath.Join(u.updateDir(), ".alive") }

// readKV lee un fichero clave=valor de los que escriben los scripts. Las
// líneas sin '=' se ignoran. nil si no existe o está vacío.
func readKV(path string) map[string]string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	out := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), "=")
		if ok && strings.TrimSpace(k) != "" {
			out[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// AutoUpdateState - estado del auto-update para la UI. Solo mira ficheros.
func (u *Updater) AutoUpdateState() *AutoUpdate {
	if u.dataDir == "" {
		return nil
	}
	a := &AutoUpdate{}
	_, err := os.Stat(u.autoOffFile())
	a.Enabled = os.IsNotExist(err)
	if _, err := os.Stat(u.weeklyTimer); err == nil {
		a.Installed = true
	}
	if kv := readKV(u.autoStatusFile()); kv != nil && kv["result"] != "" {
		a.Last = &AutoRun{At: kv["at"], Result: kv["result"], Version: kv["version"], Detail: kv["detail"]}
	}
	return a
}

// LastFailure - última versión retirada por el failback; nil si no hay, o si
// la que corre ahora es justo esa (se instaló a mano después y arrancó).
func (u *Updater) LastFailure() *UpdateFailure {
	if u.dataDir == "" {
		return nil
	}
	kv := readKV(u.failedFile())
	if kv == nil || kv["version"] == "" || stripV(kv["version"]) == u.current {
		return nil
	}
	return &UpdateFailure{Version: stripV(kv["version"]), From: stripV(kv["from"]), At: kv["at"]}
}

// SetAutoUpdate activa o desactiva el auto-update semanal desde la UI.
func (u *Updater) SetAutoUpdate(enabled bool) error {
	if enabled {
		if err := os.Remove(u.autoOffFile()); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(u.updateDir(), 0o750); err != nil {
		return err
	}
	return os.WriteFile(u.autoOffFile(), []byte("disabled from the web UI\n"), 0o640)
}

// MarkAlive deja la versión en marcha en .alive. Se llama cuando el servidor
// ya escucha: apply.sh lo borra antes de reiniciar y espera a ver aquí la
// versión que acaba de instalar antes de dar la actualización por buena. Sin
// esto la da por buena en cuanto systemd lanza el proceso, aunque muera al
// arrancar. Los errores se ignoran: sin directorio de actualización no hay
// updater que esperar.
func (u *Updater) MarkAlive() {
	if u.dataDir == "" {
		return
	}
	if err := os.MkdirAll(u.updateDir(), 0o750); err != nil {
		return
	}
	tmp := u.AliveFile() + ".tmp"
	if err := os.WriteFile(tmp, []byte(u.current+"\n"), 0o640); err != nil {
		return
	}
	_ = os.Rename(tmp, u.AliveFile())
}
