// disks.go — endpoints de discos. GET desde caché del colector smart.
package httpapi

import (
	"context"
	"log"
	"net/http"

	"easyzfs/internal/model"
	"easyzfs/internal/recs"
)

// listDisks — GET /api/disks (caché; pool cruzado con vdevs conocidos y
// "en uso" cruzado con puntos de montaje activos).
func (s *Server) listDisks(w http.ResponseWriter, r *http.Request) {
	disks := s.disksEnriched(r.Context())
	writeJSON(w, http.StatusOK, disks)
}

// disksEnriched — caché de discos con el pool cruzado por vdevs y el flag
// "en uso". Lo comparten /api/disks y /api/recommendations (el motor de
// reglas necesita el pool para las guardas de seguridad).
func (s *Server) disksEnriched(ctx context.Context) []model.Disk {
	disks := s.disks.Disks()
	pools := s.pools.Pools()
	names := make([]string, 0, len(pools))
	vdevs := map[string][]string{}
	for _, p := range pools {
		names = append(names, p.Name)
		for _, v := range p.Vdevs {
			vdevs[p.Name] = append(vdevs[p.Name], v.Dev)
			if v.Path != "" {
				vdevs[p.Name] = append(vdevs[p.Name], v.Path)
			}
		}
	}
	// Un fallo aquí no puede pasar por "no hay nada montado": se registra y
	// los discos se quedan sin la marca, que es lo único que se puede decir.
	inUse, err := mountedDiskSet()
	if err != nil {
		log.Printf("discos: no se puede leer la tabla de montajes: %v", err)
		inUse = map[string]bool{}
	}
	for i := range disks {
		if disks[i].Pool == "" {
			disks[i].Pool = poolForDisk(names, vdevs, disks[i].Dev, disks[i].ByID)
		}
		disks[i].InUse = inUse[disks[i].Dev]
	}
	return disks
}

// powerOff — POST /api/disks/{dev}/poweroff {confirm?} → 202.
// Discos libres: doble clic en la UI (sin confirm escrito). Miembros de pool:
// requiere confirmación escrita con el nombre del dispositivo (hot swap); el
// pool quedará DEGRADED hasta reemplazar o volver a encender el disco.
// Montajes activos/swap: siempre vetado (apagar rompería el sistema).
func (s *Server) powerOff(w http.ResponseWriter, r *http.Request) {
	dev := r.PathValue("dev")
	var body struct {
		Confirm string `json:"confirm"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	pools := s.pools.Pools()
	names := make([]string, 0, len(pools))
	vdevs := map[string][]string{}
	for _, p := range pools {
		names = append(names, p.Name)
		for _, v := range p.Vdevs {
			vdevs[p.Name] = append(vdevs[p.Name], v.Dev)
			if v.Path != "" {
				vdevs[p.Name] = append(vdevs[p.Name], v.Path)
			}
		}
	}
	// Solo discos enteros que conoce el colector (#376). La guarda de montajes
	// de abajo trabaja con nombres de disco: con 'sda2' o 'dm-0' no encontraba
	// nada y dejaba pasar, y udisksctl/hdparm sobre una partición apagan el
	// disco entero.
	var aliases []string
	known := false
	for _, d := range s.disks.Disks() {
		if d.Dev == dev {
			known = true
			if d.ByID != "" {
				aliases = append(aliases, d.ByID)
			}
			break
		}
	}
	if !known {
		writeErr(w, http.StatusNotFound, "not_found", "disco no encontrado (se espera el nombre de un disco entero)")
		return
	}
	if p := poolForDisk(names, vdevs, dev, aliases...); p != "" {
		if !requireConfirm(w, body.Confirm, dev) {
			return
		}
	} else if mounted, err := mountedDiskSet(); err != nil {
		// Sin tabla de montajes no se puede afirmar que el disco esté libre, y
		// esta guarda existe justo para no apagar el disco del que arranca el
		// sistema. Se exige la misma confirmación escrita que para un miembro
		// de pool en vez de dejar pasar, que es lo que hacía antes (#284).
		log.Printf("poweroff %s: no se puede leer la tabla de montajes: %v", dev, err)
		if !requireConfirm(w, body.Confirm, dev) {
			return
		}
	} else if mounted[dev] {
		writeErr(w, http.StatusConflict, "dev_mounted", "el disco tiene particiones montadas o swap activo")
		return
	}
	if err := s.act.PowerOff(r.Context(), actor(r), dev); err != nil {
		actionErr(w, err)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// listRecommendations — GET /api/recommendations: motor de reglas sobre la
// caché de discos enriquecida (con pool) + contexto de pools (guardas
// resilver/degradado/stripe).
func (s *Server) listRecommendations(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, recs.Evaluate(s.disksEnriched(r.Context()), s.pools.Pools()))
}

// smartTest — POST /api/disks/{dev}/smart-test {type:short|long} → 202.
// Lanza el test; el resultado se observa en el colector smart.
func (s *Server) smartTest(w http.ResponseWriter, r *http.Request) {
	dev := r.PathValue("dev")
	var body struct {
		Type string `json:"type"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if err := s.act.SmartTest(r.Context(), actor(r), dev, body.Type); err != nil {
		actionErr(w, err)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// identifyDisk — POST /api/disks/{dev}/identify → 202.
// Hace parpadear el LED de actividad de la bahía (lectura I/O durante unos
// segundos) para localizar físicamente el disco. Inofensivo: lectura directa,
// sirve también para miembros de pool antes de un replace.
func (s *Server) identifyDisk(w http.ResponseWriter, r *http.Request) {
	dev := r.PathValue("dev")
	if err := s.act.IdentifyDisk(r.Context(), actor(r), dev); err != nil {
		actionErr(w, err)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// diskSmart — GET /api/disks/{dev}/smart (U1): detalle SMART completo del
// disco (atributos + info) desde la caché del colector. 404 si no existe;
// discos "unknown" (sin smartctl) → 200 con attributes vacíos.
func (s *Server) diskSmart(w http.ResponseWriter, r *http.Request) {
	dev := r.PathValue("dev")
	for _, d := range s.disks.Disks() {
		if d.Dev != dev {
			continue
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"dev": d.Dev, "model": d.Model, "serial": d.Serial,
			"smart": d.Smart, "smart_detail": d.SmartDetail, "hours": d.Hours,
			"attributes": smartAttrsOrEmpty(d.SmartFull),
		})
		return
	}
	writeErr(w, http.StatusNotFound, "not_found", "disco no encontrado")
}

// diskSmartLog — GET /api/disks/{dev}/smart-log (U1): historial de selftests
// y log de errores desde la caché del colector.
func (s *Server) diskSmartLog(w http.ResponseWriter, r *http.Request) {
	dev := r.PathValue("dev")
	for _, d := range s.disks.Disks() {
		if d.Dev != dev {
			continue
		}
		det := d.SmartFull
		selftests, errLog := []model.SmartSelftest{}, model.SmartErrorLog{}
		if det != nil {
			selftests, errLog = det.Selftests, det.ErrorLog
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"dev": dev, "selftests": selftests, "error_log": errLog,
		})
		return
	}
	writeErr(w, http.StatusNotFound, "not_found", "disco no encontrado")
}

// smartAttrsOrEmpty — atributos del detalle, o lista vacía si no hay detalle
// (disco sin SMART: eMMC, USB sin SAT).
func smartAttrsOrEmpty(det *model.DiskSmartDetail) []model.SmartAttr {
	if det == nil {
		return []model.SmartAttr{}
	}
	return det.Attributes
}
