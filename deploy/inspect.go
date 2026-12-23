package deploy

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
)

// Estados posibles de un helper en disco frente al que lleva el binario.
const (
	StateOK         = "ok"         // es el de esta versión
	StateStale      = "stale"      // está, pero es otro
	StateMissing    = "missing"    // no está donde dice el catálogo
	StateUnreadable = "unreadable" // está y no se puede leer para compararlo
)

// rootPrefix — prefijo de las rutas del catálogo. Vacío en producción; los
// tests lo apuntan a un directorio temporal, que es la única forma de medir
// esto sin escribir en /usr/local/libexec. No es una variable de entorno a
// propósito: nada de fuera puede mover dónde se buscan los helpers root.
var rootPrefix = ""

// InstalledPath — dónde se busca este helper.
func (h Helper) InstalledPath() string { return rootPrefix + h.Path }

// State — qué hay en disco en la ruta de un helper.
type State struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
}

// Stale — el helper no es el de esta versión, sea porque es otro o porque no
// está. Un helper ilegible NO cuenta: no se sabe, y avisar de lo que no se sabe
// gasta la atención del administrador en falsos positivos.
func (s State) Stale() bool { return s.Status == StateStale || s.Status == StateMissing }

// Inspect — compara cada helper del catálogo con lo que hay en su ruta.
//
// Hace falta porque la sincronización automática no puede arrancar sola en un
// host que ya existe: quien ejecuta la actualización es el easyzfs-apply.sh
// INSTALADO, y en un host de antes de #290 ese script no sincroniza nada, ni
// siquiera a sí mismo. El binario se actualiza, los helpers se quedan, y el
// bucle no se cierra nunca. La única salida es volver a pasar el instalador, y
// para eso hay que saber que hace falta: de ahí este inventario.
func Inspect() []State {
	out := make([]State, 0, len(helpers))
	for _, h := range Helpers() {
		out = append(out, h.State())
	}
	return out
}

// State — el estado de ESTE helper en su ruta.
func (h Helper) State() State {
	st := State{Name: h.Name, Path: h.InstalledPath(), Status: StateOK}
	data, err := os.ReadFile(h.InstalledPath())
	switch {
	case errors.Is(err, fs.ErrNotExist):
		st.Status = StateMissing
		st.Detail = "no está instalado"
		return st
	case err != nil:
		st.Status = StateUnreadable
		st.Detail = err.Error()
		return st
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != h.SHA256() {
		st.Status = StateStale
		st.Detail = "es de otra versión"
	}
	return st
}

// StaleHelpers — los que no son los de esta versión. Vacío = todo en orden.
func StaleHelpers() []State {
	var out []State
	for _, s := range Inspect() {
		if s.Stale() {
			out = append(out, s)
		}
	}
	return out
}
