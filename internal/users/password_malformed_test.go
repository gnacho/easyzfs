package users

import (
	"strings"
	"testing"
)

// Un hash almacenado malformado (copia dañada, SQLite editado a mano) debe
// dar false, no tumbar el proceso con un pánico de argon2 (#234).
func TestVerifyPasswordConHashMalformadoDevuelveFalse(t *testing.T) {
	bueno, err := hashPassword("secreto")
	if err != nil {
		t.Fatal(err)
	}
	if !verifyPassword("secreto", bueno) {
		t.Fatal("el hash bueno no verifica")
	}
	p := strings.Split(bueno, "$")
	con := func(i int, v string) string {
		q := append([]string(nil), p...)
		q[i] = v
		return strings.Join(q, "$")
	}
	for nombre, phc := range map[string]string{
		"hash vacío":         con(5, ""),
		"salt y hash vacíos": strings.Join(append(append([]string(nil), p[:4]...), "", ""), "$"),
		"t=0":                con(3, "m=65536,t=0,p=2"),
		"p=0":                con(3, "m=65536,t=3,p=0"),
		"p>255":              con(3, "m=65536,t=3,p=256"),
		"m enorme":           con(3, "m=4294967295,t=3,p=2"),
		"t enorme":           con(3, "m=65536,t=4294967295,p=2"),
	} {
		t.Run(nombre, func(t *testing.T) {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("pánico: %v", r)
				}
			}()
			if verifyPassword("secreto", phc) {
				t.Fatal("verificó un hash malformado")
			}
		})
	}
}
