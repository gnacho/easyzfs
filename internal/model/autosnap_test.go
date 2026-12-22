package model

import (
	"testing"
	"time"
)

func TestIsAutoSnapName(t *testing.T) {
	// Lo que el scheduler genera de verdad, en varios instantes.
	for _, ts := range []int64{0, 1600000000, 1700000000, 4100000000} {
		name := AutoSnapPrefix + time.Unix(ts, 0).Format(AutoSnapLayout)
		if !IsAutoSnapName(name) {
			t.Errorf("%q lo crea el scheduler y no se reconoce", name)
		}
	}

	for _, name := range []string{
		"",
		"manual",
		"easyzfs-auto-",
		"easyzfs-auto-antes-de-migrar",
		"easyzfs-auto-2020010-0300",      // 7 dígitos de fecha
		"easyzfs-auto-20200101-030",      // 3 de hora
		"easyzfs-auto-20200101-03000",    // 5 de hora
		"easyzfs-auto-20201301-0300",     // mes 13
		"easyzfs-auto-20200132-0300",     // día 32
		"easyzfs-auto-20200101-2500",     // hora 25
		"easyzfs-auto-20200101-0360",     // minuto 60
		"easyzfs-auto-20200101-0300-bis", // sufijo
		"xeasyzfs-auto-20200101-0300",    // prefijo
		"easyzfs-auto-20200101_0300",     // separador
	} {
		if IsAutoSnapName(name) {
			t.Errorf("%q NO lo crea el scheduler y se reconoce como automático", name)
		}
	}
}
