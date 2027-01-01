// Package deploy comprueba el helper root easyzfs-hostns sin root: con un
// nsenter falso y binarios zfs/zpool de mentira en el PATH de búsqueda, verifica
// que solo acepta zfs|zpool, que localiza el binario correcto y que lo relanza
// con `nsenter --mount` en el orden esperado.
package deploy

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fakeNSenter registra sus argumentos uno por línea en $NSENTER_LOG y no
// ejecuta nada (el test valida la invocación, no la ejecución real de zfs).
const fakeNSenter = `#!/usr/bin/env bash
for a in "$@"; do printf 'ARG<%s>\n' "$a"; done >> "$NSENTER_LOG"
exit 0
`

// fakeZFSBinary es un marcador ejecutable para zfs/zpool.
const fakeZFSBinary = `#!/usr/bin/env bash
exit 0
`

// hostnsFixture prepara un directorio temporal con:
//   - bin/zfs y bin/zpool ejecutables (marcadores)
//   - nonexec/zfs sin bit de ejecución (prueba de salto en la búsqueda)
//   - nsenter falso que escribe en un log
//
// Devuelve las rutas de los tres.
func hostnsFixture(t *testing.T) (binDir, nonExecDir, nsenter, log string) {
	t.Helper()
	dir := t.TempDir()
	binDir = filepath.Join(dir, "bin")
	nonExecDir = filepath.Join(dir, "nonexec")
	for _, d := range []string{binDir, nonExecDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"zfs", "zpool"} {
		if err := os.WriteFile(filepath.Join(binDir, name), []byte(fakeZFSBinary), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// zfs sin bit de ejecución en nonExecDir: el helper debe saltarlo.
	if err := os.WriteFile(filepath.Join(nonExecDir, "zfs"), []byte(fakeZFSBinary), 0o644); err != nil {
		t.Fatal(err)
	}
	nsenter = filepath.Join(dir, "nsenter")
	if err := os.WriteFile(nsenter, []byte(fakeNSenter), 0o755); err != nil {
		t.Fatal(err)
	}
	log = filepath.Join(dir, "nsenter.log")
	return binDir, nonExecDir, nsenter, log
}

// runHostns ejecuta deploy/easyzfs-hostns con los argumentos y las variables de
// entorno indicadas, devolviendo stdout, stderr y el código de salida.
func runHostns(t *testing.T, env map[string]string, args ...string) (string, string, int) {
	t.Helper()
	full := append([]string{"easyzfs-hostns"}, args...)
	cmd := exec.Command("bash", full...)
	cmd.Env = os.Environ()
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	var out, errb strings.Builder
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err := cmd.Run()
	code := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else {
			t.Fatalf("easyzfs-hostns no terminó: %v", err)
		}
	}
	return out.String(), errb.String(), code
}

func readLog(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestHostnsHelper(t *testing.T) {
	binDir, nonExecDir, nsenter, log := hostnsFixture(t)

	cases := []struct {
		name    string
		env     map[string]string
		args    []string
		wantOK  bool
		wantArg []string // líneas ARG<…> que deben aparecer, en orden
		wantErr string   // subcadena esperada en stderr (si !wantOK)
	}{
		{
			name:   "zfs en el namespace del host",
			args:   []string{"zfs", "create", "tank/docs"},
			wantOK: true,
			wantArg: []string{
				"ARG<--mount=/proc/1/ns/mnt>",
				"ARG<" + filepath.Join(binDir, "zfs") + ">",
				"ARG<create>",
				"ARG<tank/docs>",
			},
		},
		{
			name:   "zpool en el namespace del host",
			args:   []string{"zpool", "status"},
			wantOK: true,
			wantArg: []string{
				"ARG<--mount=/proc/1/ns/mnt>",
				"ARG<" + filepath.Join(binDir, "zpool") + ">",
				"ARG<status>",
			},
		},
		{
			name:    "rechaza un comando que no es zfs ni zpool",
			args:    []string{"rm", "-rf", "/"},
			wantOK:  false,
			wantErr: "comando no permitido: rm",
		},
		{
			name:    "rechaza sin argumentos",
			wantOK:  false,
			wantErr: "uso: easyzfs-hostns",
		},
		{
			name:    "falla si no encuentra el binario",
			args:    []string{"zfs", "list"},
			env:     map[string]string{"EASYZFS_HOSTNS_BIN_DIRS": filepath.Join(nonExecDir, "empty")},
			wantOK:  false,
			wantErr: "no se encontro zfs",
		},
		{
			name:   "salta el binario no ejecutable y usa el siguiente",
			args:   []string{"zfs", "list"},
			env:    map[string]string{"EASYZFS_HOSTNS_BIN_DIRS": nonExecDir + " " + binDir},
			wantOK: true,
			wantArg: []string{
				"ARG<" + filepath.Join(binDir, "zfs") + ">",
				"ARG<list>",
			},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			env := map[string]string{
				"EASYZFS_HOSTNS_BIN_DIRS": binDir,
				"EASYZFS_HOSTNS_NSENTER":  nsenter,
				"NSENTER_LOG":             log,
			}
			for k, v := range c.env {
				env[k] = v
			}
			_, stderr, code := runHostns(t, env, c.args...)
			if c.wantOK {
				if code != 0 {
					t.Fatalf("exit = %d, quiero 0; stderr=%q", code, stderr)
				}
				got := readLog(t, log)
				pos := 0
				for _, want := range c.wantArg {
					i := strings.Index(got[pos:], want+"\n")
					if i == -1 {
						t.Fatalf("falta %q en el log de nsenter:\n%s", want, got)
					}
					pos += i + len(want) + 1
				}
			} else {
				if code == 0 {
					t.Fatalf("exit = 0, quería != 0")
				}
				if !strings.Contains(stderr, c.wantErr) {
					t.Fatalf("stderr = %q, quería que contuviera %q", stderr, c.wantErr)
				}
			}
		})
	}
}

// TestHostnsHelperRejectsWithoutInvokingNsenter: un comando rechazado no debe
// llegar a nsenter (el log debe quedar vacío).
func TestHostnsHelperRejectsWithoutInvokingNsenter(t *testing.T) {
	_, _, nsenter, log := hostnsFixture(t)
	_, _, code := runHostns(t, map[string]string{
		"EASYZFS_HOSTNS_BIN_DIRS": t.TempDir(),
		"EASYZFS_HOSTNS_NSENTER":  nsenter,
		"NSENTER_LOG":             log,
	}, "cat", "/etc/shadow")
	if code == 0 {
		t.Fatal("exit = 0, quería != 0")
	}
	if got := readLog(t, log); got != "" {
		t.Fatalf("nsenter se invocó pese al rechazo:\n%s", got)
	}
}
