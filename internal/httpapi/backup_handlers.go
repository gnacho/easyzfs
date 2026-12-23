// backup_handlers.go — copia de seguridad de la BD (solo admin):
// estado, forzar ahora, exportar (descarga) e importar (swap + reinicio).
package httpapi

import (
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"easyzfs/internal/backup"
	"easyzfs/internal/db"
)

// backupStatus — GET /api/backup/status → Status (admin).
func (s *Server) backupStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.backup.Status(r.Context()))
}

// backupRun — POST /api/backup/run → 201 + File (admin). "Forzar ahora".
func (s *Server) backupRun(w http.ResponseWriter, r *http.Request) {
	f, err := s.backup.Run(r.Context())
	if err != nil {
		writeErr(w, http.StatusConflict, "backup_error", err.Error())
		return
	}
	s.act.AuditOnly(r.Context(), actor(r), "backup.run", f.Name, map[string]any{"bytes": f.Bytes})
	writeJSON(w, http.StatusCreated, f)
}

// backupDownload — GET /api/backup/download → fichero .db (admin).
// Hace la copia en un temporal único y lo sirve; se borra al terminar.
func (s *Server) backupDownload(w http.ResponseWriter, r *http.Request) {
	tmp, err := os.CreateTemp("", "easyzfs-export-*.db")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "backup_error", err.Error())
		return
	}
	tmpPath := tmp.Name()
	tmp.Close()
	defer os.Remove(tmpPath)

	if _, err := s.db.ExecContext(r.Context(), `VACUUM INTO ?`, tmpPath); err != nil {
		writeErr(w, http.StatusInternalServerError, "backup_error", fmt.Sprintf("vacuum into: %v", err))
		return
	}
	fi, err := os.Stat(tmpPath)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "backup_error", err.Error())
		return
	}
	name := "easyzfs-backup-" + time.Now().Format("20060102-150405") + ".db"
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, name))
	w.Header().Set("Content-Type", "application/octet-stream")
	// El fichero se cierra al terminar (#428). Antes no se cerraba nunca y, como
	// el defer de arriba lo desenlaza, cada exportación dejaba un descriptor
	// abierto y una copia entera de la BD ocupando el /tmp privado de la
	// unidad (tmpfs, es decir RAM) hasta reiniciar el servicio.
	f, err := os.Open(tmpPath)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "backup_error", err.Error())
		return
	}
	defer f.Close()
	http.ServeContent(w, r, name, fi.ModTime(), f)
}

// importExitCode — con qué código sale el proceso tras instalar la BD
// importada. NO es 0 a propósito.
//
// La unidad instalada es `Restart=on-failure` (deploy/easyzfs.service, y así
// está también en producción), y con esa política una salida limpia es una
// salida correcta: systemd no relanza nada. Salir con 0 dejaba el servicio
// PARADO justo después de restaurar una copia de seguridad, que es el momento
// en que menos se distingue "la importación ha roto algo" de "la importación ha
// ido bien y el servicio no está arrancado" (#312). Medido: exit 0 con
// on-failure deja la unidad en `inactive / success / NRestarts=0`; exit 1 la
// relanza.
//
// El arreglo va aquí y no en la unidad porque un host ya instalado conserva la
// suya: EasyZFS no reescribe easyzfs.service al actualizarse (#290). Lo que sí
// se actualiza solo es el binario.
const importExitCode = 1

// exitProcess — salida del proceso, sustituible en tests.
var exitProcess = os.Exit

// swapImportedDB — cierra la BD, instala la importada y sale para que systemd
// relance el proceso. La anterior queda en <db>.pre-import.
//
// Va aparte del handler para poder comprobar en un test con qué código sale:
// de ese código depende que el servicio vuelva.
func swapImportedDB(dbPath, tmpPath string, closeDB func() error, exit func(int)) {
	log.Println("backup: importando — cierre de BD y swap")
	if closeDB != nil {
		_ = closeDB()
	}
	preImport := dbPath + ".pre-import"
	_ = os.Remove(preImport)
	if err := os.Rename(dbPath, preImport); err != nil {
		log.Printf("backup: import: no se pudo preservar la BD actual: %v", err)
		exit(importExitCode)
		return
	}
	// Limpiar restos WAL/SHM de la BD anterior (pertenecen al fichero viejo)
	_ = os.Remove(dbPath + "-wal")
	_ = os.Remove(dbPath + "-shm")
	if err := os.Rename(tmpPath, dbPath); err != nil {
		// Intentar restaurar la original antes de salir
		_ = os.Rename(preImport, dbPath)
		log.Printf("backup: import: no se pudo instalar la BD importada (restaurada la anterior): %v", err)
		exit(importExitCode)
		return
	}
	log.Println("backup: BD importada instalada; saliendo para que systemd relance el servicio")
	exit(importExitCode)
}

// backupImport — POST /api/backup/import con el .db en el body (admin).
// Verifica que es SQLite válido (magic + quick_check), lo deja preparado y
// responde 202; una goroutine cierra la BD, hace el swap atómico y sale del
// proceso para que systemd lo relance con la BD importada. La BD actual queda
// en app.db.pre-import.
func (s *Server) backupImport(w http.ResponseWriter, r *http.Request) {
	const maxBytes = 4 << 30 // 4 GiB
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)

	// Una importación ya aceptada va a cerrar la BD y reiniciar el proceso:
	// no tiene sentido recibir otra (hasta 4 GiB) para tirarla.
	if s.importing.Load() {
		writeErr(w, http.StatusConflict, "import_in_progress", "ya hay una importación en curso; el servicio se va a reiniciar")
		return
	}

	dbPath := s.cfg.DBPath
	// Temporal PROPIO de cada petición, en el directorio de la BD para que el
	// rename del swap siga siendo atómico. Con una ruta fija, una segunda
	// subida truncaba el fichero que la primera ya había verificado y se
	// instalaba a medio escribir: BD malformada y reinicios en bucle (#338).
	out, err := os.CreateTemp(filepath.Dir(dbPath), filepath.Base(dbPath)+".import-*")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "import_error", err.Error())
		return
	}
	tmpPath := out.Name()
	_, copyErr := io.Copy(out, r.Body)
	out.Close()
	if copyErr != nil {
		os.Remove(tmpPath)
		writeErr(w, http.StatusRequestEntityTooLarge, "import_error", copyErr.Error())
		return
	}

	// Verificación: magic SQLite + quick_check con una apertura read-only.
	if err := backup.CheckSQLite(tmpPath); err != nil {
		os.Remove(tmpPath)
		writeErr(w, http.StatusBadRequest, "invalid_backup", err.Error())
		return
	}
	// Y que sea una base con la que EasyZFS arranque (#384): si no, el
	// servicio se quedaba caído tras el swap y solo se arreglaba por SSH.
	if err := db.CheckImportable(r.Context(), tmpPath); err != nil {
		os.Remove(tmpPath)
		writeErr(w, http.StatusBadRequest, "invalid_backup", err.Error())
		return
	}

	// Solo una importación verificada se queda con el swap.
	if !s.importing.CompareAndSwap(false, true) {
		os.Remove(tmpPath)
		writeErr(w, http.StatusConflict, "import_in_progress", "ya hay una importación en curso; el servicio se va a reiniciar")
		return
	}

	s.act.AuditOnly(r.Context(), actor(r), "backup.import", filepath.Base(dbPath), nil)
	w.WriteHeader(http.StatusAccepted)

	// Swap diferido: dar tiempo a que la respuesta salga, cerrar la BD,
	// renombrar y salir con un código que systemd tome por fallo, que es la
	// única forma de que Restart=on-failure relance el proceso (#312).
	go func() {
		time.Sleep(500 * time.Millisecond)
		swapImportedDB(dbPath, tmpPath, s.db.Close, exitProcess)
	}()
}
