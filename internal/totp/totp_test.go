package totp

import (
	"testing"
	"time"

	"github.com/pquerna/otp/totp"
)

func TestSecretFormat(t *testing.T) {
	for i := 0; i < 10; i++ {
		s, err := Secret()
		if err != nil {
			t.Fatal(err)
		}
		if len(s) != 32 { // 20 bytes → base32 sin padding = 32 chars
			t.Fatalf("secret len %d, want 32", len(s))
		}
	}
}

func TestValidateCode(t *testing.T) {
	secret, err := Secret()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	code, err := totp.GenerateCode(secret, now)
	if err != nil {
		t.Fatal(err)
	}
	if !Validate(code, secret, now) {
		t.Fatal("código válido rechazado")
	}
	if Validate("000000", secret, now) {
		t.Fatal("código inválido aceptado")
	}
}

func TestValidateSkew(t *testing.T) {
	secret, err := Secret()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	// Código del slot anterior (±1) debe valer.
	prev := now.Add(-time.Second * 30)
	code, err := totp.GenerateCode(secret, prev)
	if err != nil {
		t.Fatal(err)
	}
	if !Validate(code, secret, now) {
		t.Fatal("código del slot anterior rechazado (skew ±1)")
	}
	// Slot muy antiguo (5 min) NO debe valer.
	old := now.Add(-time.Minute * 5)
	codeOld, err := totp.GenerateCode(secret, old)
	if err != nil {
		t.Fatal(err)
	}
	if Validate(codeOld, secret, now) {
		t.Fatal("código de hace 5 min aceptado")
	}
}

// TestValidateReplaySafeAceptaPrimerUso comprueba que un código nunca antes
// consumido (lastStep=0) se valida igual que Validate, y devuelve el step
// correcto para que el llamante lo persista.
func TestValidateReplaySafeAceptaPrimerUso(t *testing.T) {
	secret, err := Secret()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	code, err := totp.GenerateCode(secret, now)
	if err != nil {
		t.Fatal(err)
	}
	ok, step := ValidateReplaySafe(code, secret, now, 0)
	if !ok {
		t.Fatal("código válido rechazado con lastStep=0")
	}
	if step != now.Unix()/period {
		t.Fatalf("step=%d, want %d", step, now.Unix()/period)
	}
}

// TestValidateReplaySafeRechazaRepeticion — RFC 6238 §5.2: un código ya
// consumido (su step <= lastStep) no vuelve a aceptarse, aunque sea correcto.
func TestValidateReplaySafeRechazaRepeticion(t *testing.T) {
	secret, err := Secret()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	code, err := totp.GenerateCode(secret, now)
	if err != nil {
		t.Fatal(err)
	}
	step := now.Unix() / period
	// El propio step ya consumido: rechazado.
	if ok, _ := ValidateReplaySafe(code, secret, now, step); ok {
		t.Fatal("replay del mismo step aceptado")
	}
	// Un step posterior ya consumido (reloj adelantado/carrera ganada por otra
	// petición): también rechazado, aunque el código siga siendo "correcto"
	// matemáticamente para el step anterior.
	if ok, _ := ValidateReplaySafe(code, secret, now, step+1); ok {
		t.Fatal("código de un step anterior a lastStep aceptado")
	}
}

// TestValidateReplaySafePermiteSiguienteStep comprueba que, tras consumir un
// step, un código de un step posterior (dentro de la ventana) sí se acepta:
// el anti-replay no bloquea usos legítimos futuros, solo la repetición.
func TestValidateReplaySafePermiteSiguienteStep(t *testing.T) {
	secret, err := Secret()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	step := now.Unix() / period
	next := time.Unix((step+1)*period, 0)
	code, err := totp.GenerateCode(secret, next)
	if err != nil {
		t.Fatal(err)
	}
	ok, gotStep := ValidateReplaySafe(code, secret, next, step)
	if !ok {
		t.Fatal("código del siguiente step rechazado tras consumir el anterior")
	}
	if gotStep != step+1 {
		t.Fatalf("step=%d, want %d", gotStep, step+1)
	}
}

// TestValidateReplaySafeCodigoVacio — cadena vacía nunca valida (evita que un
// lastStep muy alto combinado con algún hueco de generación produzca falsos
// positivos; además documenta el guard explícito de la función).
func TestValidateReplaySafeCodigoVacio(t *testing.T) {
	secret, err := Secret()
	if err != nil {
		t.Fatal(err)
	}
	if ok, _ := ValidateReplaySafe("", secret, time.Now(), 0); ok {
		t.Fatal("código vacío aceptado")
	}
}

func TestURI(t *testing.T) {
	secret, err := Secret()
	if err != nil {
		t.Fatal(err)
	}
	uri, err := URI(secret, "admin")
	if err != nil {
		t.Fatal(err)
	}
	want := "otpauth://totp/EasyZFS:admin"
	if len(uri) < len(want) || uri[:len(want)] != want {
		t.Fatalf("uri %q no empieza por %q", uri, want)
	}
}

func TestRecoveryCodes(t *testing.T) {
	code, err := RecoveryCode()
	if err != nil {
		t.Fatal(err)
	}
	// Formato aaa-bbb-ccc-ddd.
	if len(code) != 15 || code[3] != '-' || code[7] != '-' || code[11] != '-' {
		t.Fatalf("recovery code %q con formato inesperado", code)
	}
	// Hash estable y distinto para códigos distintos.
	h1 := RecoveryHash(code)
	if RecoveryHash(code) != h1 {
		t.Fatal("hash no determinista")
	}
	c2, _ := RecoveryCode()
	if RecoveryHash(c2) == h1 {
		t.Fatal("dos códigos con el mismo hash")
	}
}

func TestRecoveryCodeAlphabet(t *testing.T) {
	const alphabet = "abcdefghjkmnpqrstuvwxyz23456789"
	for i := 0; i < 50; i++ {
		code, _ := RecoveryCode()
		for _, ch := range code {
			if ch == '-' {
				continue
			}
			if !containsRune(alphabet, ch) {
				t.Fatalf("carácter %q fuera del alfabeto legible", ch)
			}
		}
	}
}

func containsRune(s string, r rune) bool {
	for _, c := range s {
		if c == r {
			return true
		}
	}
	return false
}

// #413: el código de recuperación casa aunque llegue en mayúsculas, sin
// guiones o con espacios (teclado de móvil, copia a mano).
func TestNormalizeRecovery(t *testing.T) {
	code, err := RecoveryCode()
	if err != nil {
		t.Fatal(err)
	}
	if NormalizeRecovery(code) != code {
		t.Fatalf("un código recién generado no queda igual: %q -> %q", code, NormalizeRecovery(code))
	}
	for in, want := range map[string]string{
		"abc-def-ghj-kmn":     "abc-def-ghj-kmn",
		"Abc-def-ghj-kmn":     "abc-def-ghj-kmn",
		"ABCDEFGHJKMN":        "abc-def-ghj-kmn",
		" abc def ghj kmn \t": "abc-def-ghj-kmn",
		"abc-def":             "abcdef",
	} {
		if got := NormalizeRecovery(in); got != want {
			t.Errorf("NormalizeRecovery(%q) = %q, want %q", in, got, want)
		}
	}
}
