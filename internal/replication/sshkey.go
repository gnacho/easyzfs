// sshkey.go — clave SSH ed25519 del daemon para la replicación remota.
// Vive en <datadir>/ssh/ (0600 la privada): NUNCA el ~/.ssh del sistema y la
// privada jamás sale del servidor ni se registra en logs.
package replication

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"easyzfs/internal/executil"
)

// sshDir — <datadir>/ssh (id_ed25519 + known_hosts).
func (r *Runner) sshDir() string { return filepath.Join(r.dataDir, "ssh") }

func (r *Runner) keyPath() string { return filepath.Join(r.sshDir(), "id_ed25519") }
func (r *Runner) knownHosts() string {
	return filepath.Join(r.sshDir(), "known_hosts")
}

// sshArgs — opciones comunes y seguras para los ssh de replicación:
// BatchMode (jamás interactivo), accept-new contra known_hosts propio,
// timeout de conexión acotado. El puerto se añade tras validar (1-65535).
func (r *Runner) sshArgs(j *Job) []string {
	return []string{
		"-i", r.keyPath(),
		"-o", "BatchMode=yes",
		"-o", "ConnectTimeout=10",
		"-o", "StrictHostKeyChecking=accept-new",
		"-o", "UserKnownHostsFile=" + r.knownHosts(),
		"-p", fmt.Sprintf("%d", j.Port),
	}
}

// pubLineFor — la línea authorized_keys de una clave pública ed25519.
func pubLineFor(pub ed25519.PublicKey) (string, error) {
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub))) + " easyzfs-replication\n", nil
}

// derivePub reconstruye el .pub a partir de la privada que ya hay en disco.
//
// Existe porque el .pub puede faltar con la privada presente: `rename` no
// necesita espacio libre y `WriteFile` sí, así que un datadir lleno deja
// exactamente ese estado. Sin esto, el estado era PERMANENTE (ver #244).
//
// Deriva, NO regenera: en ed25519 la pública está contenida en la privada, así
// que el .pub reconstruido es el mismo de siempre. Generar un par nuevo
// invalidaría todos los authorized_keys ya instalados en los destinos y
// rompería las replicaciones que ahora mismo funcionan.
func derivePub(privPath string) (ed25519.PublicKey, error) {
	raw, err := os.ReadFile(privPath)
	if err != nil {
		return nil, err
	}
	key, err := ssh.ParseRawPrivateKey(raw)
	if err != nil {
		return nil, fmt.Errorf("leer clave privada: %w", err)
	}
	priv, ok := key.(*ed25519.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("clave privada inesperada: %T (se esperaba ed25519)", key)
	}
	pub, ok := priv.Public().(ed25519.PublicKey)
	if !ok {
		return nil, fmt.Errorf("clave pública inesperada: %T", priv.Public())
	}
	return pub, nil
}

// EnsureSSHKey — genera el par ed25519 al primer uso y devuelve la clave
// pública en formato authorized_keys.
//
// Idempotente y AUTO-REPARABLE: reconstruye el .pub si falta, en vez de
// quedarse colgado para siempre pidiendo un fichero que nadie va a volver a
// escribir.
func (r *Runner) EnsureSSHKey() (string, error) {
	r.keyMu.Lock()
	defer r.keyMu.Unlock()
	dir := r.sshDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	privPath := r.keyPath()
	pubPath := privPath + ".pub"

	// 1) Sin privada: par nuevo. Cualquier error de Stat que no sea
	//    "no existe" (permisos, E/S) se devuelve en vez de tratarse como
	//    "ya está": generar encima de una privada ilegible la dejaría huérfana.
	_, statErr := os.Stat(privPath)
	switch {
	case statErr == nil: // la privada está
	case errors.Is(statErr, os.ErrNotExist):
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return "", fmt.Errorf("generar clave ed25519: %w", err)
		}
		blk, err := ssh.MarshalPrivateKey(priv, "easyzfs-replication")
		if err != nil {
			return "", err
		}
		// Escritura atómica + permisos estrictos ANTES de que exista el fichero.
		tmp := privPath + ".tmp"
		if err := os.WriteFile(tmp, pem.EncodeToMemory(blk), 0o600); err != nil {
			return "", err
		}
		if err := os.Rename(tmp, privPath); err != nil {
			os.Remove(tmp) // no dejar el temporal con material de clave dentro
			return "", err
		}
		line, err := pubLineFor(pub)
		if err != nil {
			return "", err
		}
		if err := os.WriteFile(pubPath, []byte(line), 0o644); err != nil {
			// La privada ya está escrita; el .pub se reconstruye en la
			// siguiente llamada, así que esto no deja nada bloqueado.
			return "", err
		}
		return strings.TrimSpace(line), nil
	default:
		return "", fmt.Errorf("leer clave privada: %w", statErr)
	}

	// 2) Privada presente: el .pub normalmente también.
	if b, err := os.ReadFile(pubPath); err == nil {
		return strings.TrimSpace(string(b)), nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("leer clave pública: %w", err)
	}

	// 3) Falta solo el .pub: reconstruirlo desde la privada.
	pub, err := derivePub(privPath)
	if err != nil {
		return "", err
	}
	line, err := pubLineFor(pub)
	if err != nil {
		return "", err
	}
	// Si el disco sigue lleno esto falla otra vez, y da igual: la clave que
	// devolvemos es correcta y el siguiente intento vuelve a probar.
	if err := os.WriteFile(pubPath, []byte(line), 0o644); err != nil {
		log.Printf("replication: no se pudo reescribir %s: %v", pubPath, err)
	}
	return strings.TrimSpace(line), nil
}

// TestConnection — POST /api/replication/test: 'ssh … zfs version' contra el
// destino. Devuelve la versión remota o un error legible clasificado
// (autenticación / red / zfs ausente).
func (r *Runner) TestConnection(ctx context.Context, host, user string, port int) (string, error) {
	if err := ValidateSSHHost(host); err != nil {
		return "", err
	}
	if err := ValidateSSHUser(user); err != nil {
		return "", err
	}
	if err := ValidateSSHPort(port); err != nil {
		return "", err
	}
	if r.mock {
		return "", fmt.Errorf("autenticación fallida: Permission denied (publickey) — instala la clave pública del servidor en el destino")
	}
	if _, err := r.EnsureSSHKey(); err != nil {
		return "", err
	}
	j := &Job{Host: host, User: user, Port: port}
	args := append(r.sshArgs(j), user+"@"+host, "zfs", "version")
	// Sin sudo: la clave privada y el known_hosts viven en <datadir>/ssh, que
	// pertenece al usuario del servicio, y el comando remoto corre como el
	// usuario del destino. Elevar ssh no aportaría nada y sería un agujero:
	// `ssh -o ProxyCommand=…` ejecuta un comando local arbitrario, así que
	// autorizarlo en el sudoers equivale a conceder root.
	out, err := executil.RunDirect(ctx, 20*time.Second, "ssh", args...)
	if err != nil {
		return "", classifySSHError(err)
	}
	// 'zfs version' imprime 2 líneas (zfs-x.y.z / zfs-kmod-…); nos quedamos
	// con la primera como versión remota legible.
	line := strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
	if line == "" {
		line = "zfs (versión desconocida)"
	}
	return line, nil
}

// classifySSHError — traduce fallos de ssh a mensajes accionables.
func classifySSHError(err error) error {
	s := err.Error()
	switch {
	case strings.Contains(s, "Permission denied"):
		return fmt.Errorf("autenticación fallida (Permission denied): instala la clave pública del servidor en el authorized_keys del usuario destino (GET /api/replication/sshkey)")
	case strings.Contains(s, "command not found"), strings.Contains(s, "no such file"):
		return fmt.Errorf("el destino no tiene ZFS instalado o no está en el PATH del usuario remoto: %s", s)
	case strings.Contains(s, "Connection refused"):
		return fmt.Errorf("conexión rechazada: ¿sshd escuchando en ese puerto? (%s)", s)
	case strings.Contains(s, "Could not resolve"), strings.Contains(s, "Name or service not known"):
		return fmt.Errorf("no se puede resolver el host: %s", s)
	case strings.Contains(s, "timed out"), strings.Contains(s, "timeout"):
		return fmt.Errorf("timeout de conexión (host inalcanzable o cortafuegos): %s", s)
	case strings.Contains(s, "Host key verification failed"):
		return fmt.Errorf("la clave del host cambió o no es de confianza; revisa %s: %s", "known_hosts", s)
	}
	return fmt.Errorf("ssh: %s", s)
}
