// Package settings — ajustes de la app (fila única JSON en SQLite).
package settings

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

// Settings — contrato GET/PUT /api/settings.
type Settings struct {
	Lang       string `json:"lang"` // "auto" | "es" | "en"
	CapWarnPct int    `json:"cap_warn_pct"`
	CapCritPct int    `json:"cap_crit_pct"`
	// Umbrales de temperatura por tipo de disco (issue #166). Un NVMe a 60 °C
	// es normal y un HDD a 60 °C no: un único umbral genera avisos falsos en
	// NVMe o silencia HDD calientes.
	DiskTempHDDWarn   int    `json:"disk_temp_hdd_warn"`
	DiskTempHDDCrit   int    `json:"disk_temp_hdd_crit"`
	DiskTempSSDWarn   int    `json:"disk_temp_ssd_warn"`
	DiskTempSSDCrit   int    `json:"disk_temp_ssd_crit"`
	DiskTempNVMeWarn  int    `json:"disk_temp_nvme_warn"`
	DiskTempNVMeCrit  int    `json:"disk_temp_nvme_crit"`
	Webhook           string `json:"webhook"`
	NotifyScrubErrors bool   `json:"notify_scrub_errors"`
	NotifySmartChange bool   `json:"notify_smart_change"`
	// Modo demo (regla webapp-stack): permite o no entrar como demo desde el
	// login. El admin lo gestiona en Ajustes → Administración.
	DemoEnabled bool `json:"demo_enabled"`
	// Copia de seguridad automática de la BD (VACUUM INTO en <datadir>/backups)
	BackupEnabled       bool `json:"backup_enabled"`
	BackupFreqHours     int  `json:"backup_freq_hours"`     // 1/6/12/24/48/72
	BackupRetentionDays int  `json:"backup_retention_days"` // 1-30
}

// Límites de los ajustes numéricos. Viven aquí y no repartidos entre el store y
// el handler: estaban en los dos sitios y las dos listas se separaron, así que
// la API aceptaba con un 204 valores que Save cambiaba por otros en silencio
// (#318).
const (
	CapPctMin, CapPctMax               = 1, 100
	DiskTempMin, DiskTempMax           = 20, 90
	RetentionDaysMin, RetentionDaysMax = 1, 30
)

// freqHoras — cada cuánto puede correr la copia automática.
var freqHoras = []int{1, 6, 12, 24, 48, 72}

// FreqHoursAllowed — las frecuencias admitidas, para quien tenga que ofrecerlas
// o explicarlas.
func FreqHoursAllowed() []int {
	out := make([]int, len(freqHoras))
	copy(out, freqHoras)
	return out
}

// ValidFreqHours — si esa frecuencia es una de las admitidas.
func ValidFreqHours(h int) bool {
	for _, v := range freqHoras {
		if v == h {
			return true
		}
	}
	return false
}

// ValidLang — idiomas de la interfaz.
func ValidLang(l string) bool { return l == "auto" || l == "es" || l == "en" }

// Validate — comprueba lo que la API debe RECHAZAR con un 400. Devuelve un
// mensaje legible o "" si todo vale.
//
// Es la única validación: antes había dos listas, una aquí (que corregía en
// silencio) y otra en el handler (que devolvía 400), y los campos de la copia de
// seguridad solo estaban en la primera. Resultado: pedir 60 días de retención
// contestaba 204 y guardaba 3, y "guardado" y "no guardado" se veían igual desde
// fuera (#318).
func Validate(st Settings) string {
	if !ValidLang(st.Lang) {
		return "lang debe ser auto, es o en"
	}
	if st.CapWarnPct < CapPctMin || st.CapWarnPct > CapPctMax {
		return fmt.Sprintf("cap_warn_pct debe estar entre %d y %d", CapPctMin, CapPctMax)
	}
	if st.CapCritPct < CapPctMin || st.CapCritPct > CapPctMax {
		return fmt.Sprintf("cap_crit_pct debe estar entre %d y %d", CapPctMin, CapPctMax)
	}
	if st.CapWarnPct >= st.CapCritPct {
		return "cap_warn_pct debe ser menor que cap_crit_pct"
	}
	for _, tc := range []struct {
		kind       string
		warn, crit int
	}{
		{"hdd", st.DiskTempHDDWarn, st.DiskTempHDDCrit},
		{"ssd", st.DiskTempSSDWarn, st.DiskTempSSDCrit},
		{"nvme", st.DiskTempNVMeWarn, st.DiskTempNVMeCrit},
	} {
		if tc.warn < DiskTempMin || tc.warn > DiskTempMax {
			return fmt.Sprintf("disk_temp_%s_warn debe estar entre %d y %d", tc.kind, DiskTempMin, DiskTempMax)
		}
		if tc.crit < DiskTempMin || tc.crit > DiskTempMax {
			return fmt.Sprintf("disk_temp_%s_crit debe estar entre %d y %d", tc.kind, DiskTempMin, DiskTempMax)
		}
		if tc.warn >= tc.crit {
			return fmt.Sprintf("disk_temp_%s_warn debe ser menor que disk_temp_%s_crit", tc.kind, tc.kind)
		}
	}
	if !ValidFreqHours(st.BackupFreqHours) {
		return fmt.Sprintf("backup_freq_hours debe ser uno de %v", freqHoras)
	}
	if st.BackupRetentionDays < RetentionDaysMin || st.BackupRetentionDays > RetentionDaysMax {
		return fmt.Sprintf("backup_retention_days debe estar entre %d y %d", RetentionDaysMin, RetentionDaysMax)
	}
	return ""
}

// Defaults — ajustes de fábrica.
func Defaults() Settings {
	return Settings{
		Lang:                "auto",
		CapWarnPct:          80,
		CapCritPct:          90,
		DiskTempHDDWarn:     60,
		DiskTempHDDCrit:     65,
		DiskTempSSDWarn:     70,
		DiskTempSSDCrit:     75,
		DiskTempNVMeWarn:    80,
		DiskTempNVMeCrit:    85,
		Webhook:             "",
		NotifyScrubErrors:   true,
		NotifySmartChange:   true,
		DemoEnabled:         false, // el botón demo del login, por API desde #514
		BackupEnabled:       true,
		BackupFreqHours:     24,
		BackupRetentionDays: 3,
	}
}

// TempThresholds — umbral de aviso y crítico para un tipo de disco
// ("hdd" | "ssd" | "nvme"; vacío o desconocido se trata como HDD, el caso
// conservador: avisar antes de que un disco giratorio se cocine).
func (st Settings) TempThresholds(kind string) (warn, crit int) {
	switch kind {
	case "nvme":
		return st.DiskTempNVMeWarn, st.DiskTempNVMeCrit
	case "ssd":
		return st.DiskTempSSDWarn, st.DiskTempSSDCrit
	default:
		return st.DiskTempHDDWarn, st.DiskTempHDDCrit
	}
}

// Store persiste los ajustes en la tabla settings (id=1, JSON).
type Store struct {
	db *sql.DB
}

// NewStore crea el store y asegura la fila de defaults si no existe.
func NewStore(d *sql.DB) (*Store, error) {
	s := &Store{db: d}
	_, err := s.Load(context.Background())
	return s, err
}

// Load lee los ajustes; si no hay fila, inserta y devuelve defaults.
func (s *Store) Load(ctx context.Context) (Settings, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, "SELECT json FROM settings WHERE id=1").Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		st := Defaults()
		if err := s.Save(ctx, st); err != nil {
			return st, err
		}
		return st, nil
	}
	if err != nil {
		return Settings{}, err
	}
	st := Defaults()
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		return Settings{}, err
	}
	return Normalize(st), nil
}

// Save normaliza y persiste. Normalizar NO es validar: la validación de la API
// es Validate, que devuelve 400 y un motivo. Quien llame desde un handler valida
// ANTES, porque corregir en silencio y contestar que todo ha ido bien es peor
// que decir que no (#318).
// Normalize devuelve los ajustes con todo valor fuera de rango sustituido por
// el de fábrica. Es la red para lo que no pasa por la API: una fila escrita por
// una versión con otros límites, o editada a mano en la base de datos.
//
// Se aplica tanto al leer como al escribir, y al leer importa: si Load
// devolviese una retención de 60 días heredada, la interfaz la cargaría, el
// usuario cambiaría cualquier otra cosa y Validate le daría un 400 por un campo
// que él no ha tocado, sin forma evidente de salir de ahí. Devolviendo lo que el
// sistema realmente va a usar, eso no ocurre.
func Normalize(st Settings) Settings {
	if !ValidLang(st.Lang) {
		st.Lang = "auto"
	}
	if st.CapWarnPct < CapPctMin || st.CapWarnPct > CapPctMax {
		st.CapWarnPct = 80
	}
	if st.CapCritPct < CapPctMin || st.CapCritPct > CapPctMax {
		st.CapCritPct = 90
	}
	if st.CapWarnPct > st.CapCritPct {
		st.CapWarnPct = st.CapCritPct
	}
	normTemp := func(warn, crit *int, dw, dc int) {
		if *warn < DiskTempMin || *warn > DiskTempMax {
			*warn = dw
		}
		if *crit < DiskTempMin || *crit > DiskTempMax {
			*crit = dc
		}
		if *warn >= *crit {
			*warn, *crit = dw, dc
		}
	}
	normTemp(&st.DiskTempHDDWarn, &st.DiskTempHDDCrit, 60, 65)
	normTemp(&st.DiskTempSSDWarn, &st.DiskTempSSDCrit, 70, 75)
	normTemp(&st.DiskTempNVMeWarn, &st.DiskTempNVMeCrit, 80, 85)
	if !ValidFreqHours(st.BackupFreqHours) {
		st.BackupFreqHours = 24
	}
	if st.BackupRetentionDays < RetentionDaysMin || st.BackupRetentionDays > RetentionDaysMax {
		st.BackupRetentionDays = 3
	}
	return st
}

func (s *Store) Save(ctx context.Context, st Settings) error {
	st = Normalize(st)
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx,
		"INSERT INTO settings(id, json) VALUES(1, ?) ON CONFLICT(id) DO UPDATE SET json=excluded.json",
		string(raw))
	return err
}
