// Package settings — ajustes de la app (fila única JSON en SQLite).
package settings

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

// Settings — contrato GET/PUT /api/settings.
type Settings struct {
	Lang       string `json:"lang"` // "auto" | "es" | "en"
	CapWarnPct int    `json:"cap_warn_pct"`
	CapCritPct int    `json:"cap_crit_pct"`
	// Umbrales de temperatura por tipo de disco (issue #166). Un NVMe a 60 °C
	// es normal y un HDD a 60 °C no: un único umbral genera avisos falsos en
	// NVMe o silencia HDD calientes.
	DiskTempHDDWarn  int `json:"disk_temp_hdd_warn"`
	DiskTempHDDCrit  int `json:"disk_temp_hdd_crit"`
	DiskTempSSDWarn  int `json:"disk_temp_ssd_warn"`
	DiskTempSSDCrit  int `json:"disk_temp_ssd_crit"`
	DiskTempNVMeWarn int `json:"disk_temp_nvme_warn"`
	DiskTempNVMeCrit int `json:"disk_temp_nvme_crit"`
	Webhook          string `json:"webhook"`
	NotifyScrubErrors bool  `json:"notify_scrub_errors"`
	NotifySmartChange bool  `json:"notify_smart_change"`
	// Modo demo (regla webapp-stack): permite o no entrar como demo desde el
	// login. El admin lo gestiona en Ajustes → Administración.
	DemoEnabled bool `json:"demo_enabled"`
	// Copia de seguridad automática de la BD (VACUUM INTO en <datadir>/backups)
	BackupEnabled       bool `json:"backup_enabled"`
	BackupFreqHours     int  `json:"backup_freq_hours"`     // 1/6/12/24/48/72
	BackupRetentionDays int  `json:"backup_retention_days"` // 1-30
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
		DemoEnabled:         true,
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
	return st, nil
}

// Save valida y persiste los ajustes.
func (s *Store) Save(ctx context.Context, st Settings) error {
	if st.Lang != "auto" && st.Lang != "es" && st.Lang != "en" {
		st.Lang = "auto"
	}
	if st.CapWarnPct < 1 || st.CapWarnPct > 100 {
		st.CapWarnPct = 80
	}
	if st.CapCritPct < 1 || st.CapCritPct > 100 {
		st.CapCritPct = 90
	}
	if st.CapWarnPct > st.CapCritPct {
		st.CapWarnPct = st.CapCritPct
	}
	normTemp := func(warn, crit *int, dw, dc int) {
		if *warn < 20 || *warn > 90 {
			*warn = dw
		}
		if *crit < 20 || *crit > 90 {
			*crit = dc
		}
		if *warn >= *crit {
			*warn, *crit = dw, dc
		}
	}
	normTemp(&st.DiskTempHDDWarn, &st.DiskTempHDDCrit, 60, 65)
	normTemp(&st.DiskTempSSDWarn, &st.DiskTempSSDCrit, 70, 75)
	normTemp(&st.DiskTempNVMeWarn, &st.DiskTempNVMeCrit, 80, 85)
	switch st.BackupFreqHours {
	case 1, 6, 12, 24, 48, 72:
	default:
		st.BackupFreqHours = 24
	}
	if st.BackupRetentionDays < 1 || st.BackupRetentionDays > 30 {
		st.BackupRetentionDays = 3
	}
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx,
		"INSERT INTO settings(id, json) VALUES(1, ?) ON CONFLICT(id) DO UPDATE SET json=excluded.json",
		string(raw))
	return err
}
