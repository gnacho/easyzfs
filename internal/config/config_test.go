package config

import (
	"os"
	"testing"
)

func TestNormalizeBasePath(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", ""},
		{"/", ""},
		{"   ", ""},
		{"/plugins/easyzfs", "/plugins/easyzfs"},
		{"/plugins/easyzfs/", "/plugins/easyzfs"},
		{"plugins/easyzfs", "/plugins/easyzfs"},
		{"/plugins/easyzfs///", "/plugins/easyzfs"},
	}
	for _, c := range cases {
		if got := normalizeBasePath(c.in); got != c.want {
			t.Errorf("normalizeBasePath(%q) = %q, esperado %q", c.in, got, c.want)
		}
	}
}

func TestDecodePluginSecret(t *testing.T) {
	if got := decodePluginSecret(""); got != nil {
		t.Errorf("vacío -> nil, got %v", got)
	}
	if got := decodePluginSecret("nohex!"); got != nil {
		t.Errorf("no hex -> nil, got %v", got)
	}
	// 64 caracteres hex = 32 bytes, válido.
	hex64 := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	got := decodePluginSecret(hex64)
	if got == nil || len(got) != 32 {
		t.Errorf("hex de 64 chars -> 32 bytes, got %v", got)
	}
	// 32 caracteres hex = 16 bytes, rechazado (se esperan 32).
	if got := decodePluginSecret("0123456789abcdef0123456789abcdef"); got != nil {
		t.Errorf("16 bytes -> nil, got %v", got)
	}
}

func TestIntegrated(t *testing.T) {
	if (&Config{}).Integrated() {
		t.Error("config vacía no es integrada")
	}
	if (&Config{BasePath: "/plugins/easyzfs"}).Integrated() {
		t.Error("solo ruta base no es integrada")
	}
	if (&Config{PluginSecret: []byte("x")}).Integrated() {
		t.Error("solo secret no es integrado")
	}
	c := &Config{BasePath: "/plugins/easyzfs", PluginSecret: []byte("0123456789abcdef0123456789abcdef")}
	if !c.Integrated() {
		t.Error("ruta base + secret sí es integrada")
	}
}

// envIntMax acota por arriba las variables que acaban en una multiplicación
// de Duration o en un desplazamiento de bits, donde pasarse no da un valor
// grande sino uno negativo (issue #225).
func TestEnvIntMaxClamps(t *testing.T) {
	const key = "EASYZFS_TEST_MAX"
	cases := []struct {
		set  string
		want int
	}{
		{"", 30},         // sin definir: valor por defecto
		{"7", 7},         // dentro de rango
		{"1825", 1825},   // justo el tope
		{"1826", 30},     // pasado el tope: por defecto, no el valor
		{"99999999", 30}, // absurdo
		{"0", 30},        // no positivo
		{"-5", 30},       // negativo
		{"abc", 30},      // no numérico
	}
	for _, tc := range cases {
		if tc.set == "" {
			os.Unsetenv(key)
		} else {
			t.Setenv(key, tc.set)
		}
		if got := envIntMax(key, 30, 1825); got != tc.want {
			t.Errorf("envIntMax con %s=%q = %d, se esperaba %d", key, tc.set, got, tc.want)
		}
	}
}
