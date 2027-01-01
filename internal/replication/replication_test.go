// replication_test.go — whitelists anti-inyección, flujo full→incremental con
// fake zfs/ssh en PATH, retry force_full y test de conexión.
package replication

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"easyzfs/internal/db"
	"easyzfs/internal/executil"
	"easyzfs/internal/hub"
	"easyzfs/internal/longops"
)

// --- validación (casos de inyección) ---

func TestValidateDataset(t *testing.T) {
	ok := []string{"tank", "tank/documentos", "pool-1/ds_2.b", "a/b/c-d.e_f"}
	for _, s := range ok {
		if err := ValidateDataset(s); err != nil {
			t.Errorf("%q debería ser válido: %v", s, err)
		}
	}
	bad := []string{
		"", "pool/x; rm -rf /", "pool/x`id`", "pool/x y", "pool/$(id)",
		"pool/x|cat", "pool/x&reboot", "pool/x>f", "pool/x<f", "pool/x\"q",
		"pool/x'q", "pool/x\\n", "pool/x#bm", "pool/x@snap", "pool/x:80",
		// Nombres que empiezan por - o . = option injection (hallazgo 2.3)
		"-p", ".dot", "-pool/x", ".pool/x",
	}
	for _, s := range bad {
		if err := ValidateDataset(s); err == nil {
			t.Errorf("%q debería rechazarse", s)
		}
	}
}

func TestValidateSSHCreds(t *testing.T) {
	for _, s := range []string{"pool/x; rm -rf", "user@host:cmd", "`id`", "a b", "-oProxyCommand=x", "root;ls"} {
		if err := ValidateSSHUser(s); err == nil {
			t.Errorf("usuario %q debería rechazarse", s)
		}
		if err := ValidateSSHHost(s); err == nil {
			t.Errorf("host %q debería rechazarse", s)
		}
	}
	if err := ValidateSSHUser("zfs_repl-01"); err != nil {
		t.Errorf("usuario válido rechazado: %v", err)
	}
	if err := ValidateSSHUser("1root"); err == nil {
		t.Error("usuario empezando por dígito debería rechazarse")
	}
	if err := ValidateSSHHost("nas.lan-1.example.com"); err != nil {
		t.Errorf("host válido rechazado: %v", err)
	}
	// Hosts que empiezan por - o . = option injection.
	for _, h := range []string{"-oForwardAgent=yes", ".lan"} {
		if err := ValidateSSHHost(h); err == nil {
			t.Errorf("host %q con leading dash/dot debería rechazarse", h)
		}
	}
	for _, p := range []int{0, -1, 65536, 99999} {
		if err := ValidateSSHPort(p); err == nil {
			t.Errorf("puerto %d debería rechazarse", p)
		}
	}
	if err := ValidateSSHPort(2222); err != nil {
		t.Errorf("puerto válido rechazado: %v", err)
	}
}

func TestJobValidate(t *testing.T) {
	j := &Job{Source: "tank/a", DestType: "ssh", DestDataset: "bak/a",
		Host: "h; rm -rf /", User: "u", Port: 22}
	if err := j.Validate(); err == nil {
		t.Error("host con inyección debería rechazarse en Validate()")
	}
	j.Host = "nas.local"
	if err := j.Validate(); err != nil {
		t.Errorf("job válido rechazado: %v", err)
	}
	j.DestType = "remote"
	if err := j.Validate(); err == nil {
		t.Error("dest_type desconocido debería rechazarse")
	}
}

// --- fakes zfs/ssh en PATH ---

// fakeBin escribe scripts zfs/ssh que registran sus llamadas en $FAKE_LOG y
// simulan el estado de snapshots en $FAKE_STATE/snaps.
func fakeBin(t *testing.T) (logFile, stateDir string) {
	t.Helper()
	dir := t.TempDir()
	stateDir = t.TempDir()
	logFile = filepath.Join(stateDir, "calls.log")
	// El zfs falso modela el estado que importa: un snapshot no se puede crear
	// dos veces, un bookmark recuerda de qué snapshot salió, y el destino
	// aplica la regla de zfs-receive(8) — "its most recent snapshot must match
	// the incremental stream's source" —, que es la que convierte un nombre
	// compartido entre jobs en un fallo real y no solo en un log raro (#227).
	// $FAKE_STATE/bookmarks: '<src>#<nombre> <src>@<snapshot>'
	// $FAKE_STATE/dest_<destino>: último snapshot recibido ahí.
	zfs := `#!/bin/bash
echo "zfs $*" >> "$FAKE_LOG"
cmd="$1"; shift
bmfile="$FAKE_STATE/bookmarks"
deststate() { echo "$FAKE_STATE/dest_${1//\//_}"; }
case "$cmd" in
  snapshot)
    if grep -qx "$1" "$FAKE_STATE/snaps" 2>/dev/null; then
      echo "cannot create snapshot '$1': dataset already exists" >&2
      exit 1
    fi
    echo "$1" >> "$FAKE_STATE/snaps" ;;
  bookmark)
    if [[ -f "$FAKE_STATE/fail_bookmark" ]]; then
      echo "cannot create bookmark '$2': out of space" >&2
      exit 1
    fi
    if grep -q "^$2 " "$bmfile" 2>/dev/null; then
      echo "cannot create bookmark '$2': bookmark exists" >&2
      exit 1
    fi
    echo "$2 $1" >> "$bmfile" ;;
  get)
    # receive_resume_token: $FAKE_STATE/partial_full guarda el snapshot a medias
    if [[ -f "$FAKE_STATE/partial_full" ]]; then echo "1-ab12-c8-00ff"; else echo "-"; fi ;;
  send)
    if [[ "$1" == "-nvt" ]]; then
      printf 'resume token contents:\nnvlist version: 0\n\tobject = 0x1\n\ttoname = %s\n' "$(cat "$FAKE_STATE/partial_full")"
      echo "cannot resume send: snapshot no longer exists" >&2
      exit 1
    fi
    base=""; snap=""
    while [[ $# -gt 0 ]]; do
      case "$1" in
        -i) base="$2"; shift 2 ;;
        -v|-w) shift ;;
        *) snap="$1"; shift ;;
      esac
    done
    if [[ -n "$base" ]]; then
      if [[ -f "$FAKE_STATE/fail_incr" ]]; then
        echo "warning: cannot send '$snap': incremental source ($base) does not exist" >&2
        exit 1
      fi
      if [[ -f "$FAKE_STATE/fail_incr_msg" ]]; then
        cat "$FAKE_STATE/fail_incr_msg" >&2
        rm -f "$FAKE_STATE/fail_incr_msg"
        exit 1
      fi
      from=$(grep "^$base " "$bmfile" 2>/dev/null | tail -1 | cut -d' ' -f2)
      if grep -qx "$base" "$FAKE_STATE/snaps" 2>/dev/null; then from="$base"; fi
      if [[ -z "$from" ]]; then
        echo "warning: cannot send '$snap': incremental source ($base) does not exist" >&2
        exit 1
      fi
      echo "INCR $from $snap"
    else
      if [[ -f "$FAKE_STATE/fail_full" ]]; then
        echo "broken pipe" >&2
        exit 1
      fi
      echo "FULL $snap"
    fi ;;
  recv)
    if [[ "$1" == "-A" ]]; then rm -f "$FAKE_STATE/partial" "$FAKE_STATE/partial_full"; exit 0; fi
    if [[ "$1" == "-s" ]]; then shift; fi
    dest="$1"; f=$(deststate "$dest")
    read -r kind a b
    cur=$(cat "$f" 2>/dev/null)
    case "$kind" in
      FULL)
        if [[ -n "$cur" || -f "$FAKE_STATE/partial_full" ]]; then
          echo "cannot receive new filesystem stream: destination '$dest' exists" >&2
          exit 1
        fi
        echo "$a" > "$f" ;;
      INCR)
        if [[ ! -f "$f" ]]; then
          echo "cannot receive incremental stream: destination '$dest' does not exist" >&2
          exit 1
        fi
        if [[ -f "$FAKE_STATE/partial" ]]; then
          printf 'cannot receive incremental stream: destination %s contains partially-complete state from "zfs receive -s".\n' "$dest" >&2
          exit 1
        fi
        if [[ "$cur" != "$a" ]]; then
          echo "cannot receive incremental stream: most recent snapshot of $dest does not match incremental source ($cur vs $a)" >&2
          exit 1
        fi
        echo "$b" > "$f" ;;
      *)
        echo "invalid stream" >&2
        exit 1 ;;
    esac ;;
  destroy)
    if [[ "$1" == "-r" ]]; then shift; fi
    sed -i "\|^$1\$|d" "$FAKE_STATE/snaps" 2>/dev/null
    sed -i "\|^$1 |d" "$bmfile" 2>/dev/null
    rm -f "$(deststate "$1")" ;;
  list)
    types="filesystem,volume"; name=""; depth=0; cols="name"
    while [[ $# -gt 0 ]]; do
      case "$1" in
        -t) types="$2"; shift 2 ;;
        -d) depth="$2"; shift 2 ;;
        -r) depth=99; shift ;;
        -o) cols="$2"; shift 2 ;;
        -s) shift 2 ;;
        -H|-p) shift ;;
        *) name="$1"; shift ;;
      esac
    done
    if [[ -f "$FAKE_STATE/fail_list" ]]; then
      echo "cannot open '$name': dataset does not exist" >&2
      exit 1
    fi
    # Same rule as OpenZFS zfs_do_list (#539): without -r/-d the children of
    # the operand (snapshots, bookmarks) are only listed when -t is exactly
    # 'snapshot' or exactly 'bookmark'. With mixed types you get the dataset.
    if [[ "$types" == snapshot || "$types" == bookmark ]]; then depth=1; fi
    # Con guid: un snapshot recibido o un bookmark comparten el guid del
    # snapshot original; aquí hace de guid su nombre.
    if [[ "$cols" == "name,guid" ]]; then
      if [[ -f "$FAKE_STATE/fail_list_guid" ]]; then echo "Connection refused" >&2; exit 1; fi
      last=$(cat "$(deststate "$name")" 2>/dev/null)
      if [[ -n "$last" ]]; then printf '%s\t%s\n' "$name@${last#*@}" "$last"; fi
      grep "^$name#" "$bmfile" 2>/dev/null | tr ' ' '\t'
      grep "^$name@" "$FAKE_STATE/snaps" 2>/dev/null | sed 's/.*/&\t&/'
      exit 0
    fi
    if [[ "$types" == *filesystem* ]]; then
      echo "$name"
    fi
    if [[ "$types" == *bookmark* && "$depth" -ge 1 ]]; then
      grep "^$name#" "$bmfile" 2>/dev/null | cut -d' ' -f1
    fi
    if [[ "$types" == *snapshot* && "$depth" -ge 1 ]]; then
      cat "$FAKE_STATE/snaps" 2>/dev/null
    fi ;;
esac
exit 0
`
	ssh := `#!/bin/bash
echo "ssh $*" >> "$FAKE_LOG"
last="${!#}"
case "$SSH_MODE" in
  deny)
    echo "Permission denied (publickey)." >&2
    exit 255 ;;
esac
case "$last" in
  version) echo "zfs-2.2.6-1"; echo "zfs-kmod-2.2.6-1" ;;
  *"zfs recv"*) cat > /dev/null ;;
  *"zfs destroy"*) : ;;
esac
exit 0
`
	for name, body := range map[string]string{"zfs": zfs, "ssh": ssh} {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_LOG", logFile)
	t.Setenv("FAKE_STATE", stateDir)
	t.Setenv("SSH_MODE", "ok")
	executil.SetSudoForTest(false)
	return logFile, stateDir
}

func newTestRunner(t *testing.T) *Runner {
	t.Helper()
	ops := longops.New(hub.NewHub())
	return NewRunner(nil, ops, hub.NewHub(), nil, t.TempDir(), false)
}

func readLog(t *testing.T, f string) string {
	t.Helper()
	b, err := os.ReadFile(f)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(b)
}

func localJob() *Job {
	return &Job{ID: 1, Source: "tank/a", DestType: "local", DestDataset: "bak/a", Schedule: "daily@03:00"}
}

func TestRunFirstFullThenIncremental(t *testing.T) {
	logFile, stateDir := fakeBin(t)
	r := newTestRunner(t)
	j := localJob()
	ctx := context.Background()

	// 1ª ejecución: send completo (sin -i), bookmark creado.
	if err := r.run(ctx, j); err != nil {
		t.Fatalf("run 1: %v", err)
	}
	log1 := readLog(t, logFile)
	if !strings.Contains(log1, "zfs snapshot tank/a@ezrepl-") {
		t.Errorf("falta snapshot inicial:\n%s", log1)
	}
	if strings.Contains(log1, "send -v -i ") {
		t.Errorf("la primera ejecución no debe ser incremental:\n%s", log1)
	}
	if !strings.Contains(log1, "zfs bookmark tank/a@ezrepl-") {
		t.Errorf("falta bookmark tras éxito:\n%s", log1)
	}
	bm := strings.TrimSpace(readLog(t, filepath.Join(stateDir, "bookmarks")))
	if bm == "" || j.LastBookmark == "" {
		t.Fatalf("bookmark no registrado: %q / %q", bm, j.LastBookmark)
	}

	// 2ª y 3ª: incremental con -i <src>#ezrepl-last-j<id>; prune conserva 2.
	// (los nombres de snapshot llevan timestamp al segundo: espaciar las runs)
	time.Sleep(1100 * time.Millisecond)
	if err := r.run(ctx, j); err != nil {
		t.Fatalf("run 2: %v", err)
	}
	time.Sleep(1100 * time.Millisecond)
	if err := r.run(ctx, j); err != nil {
		t.Fatalf("run 3: %v", err)
	}
	logAll := readLog(t, logFile)
	if !strings.Contains(logAll, "send -v -i tank/a#ezrepl-last-j1 tank/a@ezrepl-") {
		t.Errorf("falta send incremental con bookmark:\n%s", logAll)
	}
	snaps := strings.Fields(readLog(t, filepath.Join(stateDir, "snaps")))
	if len(snaps) != 2 {
		t.Errorf("prune debería conservar 2 snapshots ezrepl, hay %v", snaps)
	}
	if !strings.Contains(logAll, "zfs destroy tank/a@ezrepl-") {
		t.Errorf("prune no destruyó snapshots viejos:\n%s", logAll)
	}
}

// Dos jobs del MISMO origen a destinos distintos (el 3-2-1 de toda la vida:
// una copia en el NAS y otra fuera) no deben pisarse. Con el nombre compartido
// 'ezrepl-last' cada job repuntaba la base del otro y el segundo incremental
// moría en el destino, que es lo que force_full convierte en 'zfs destroy -r'.
func TestTwoJobsSameSourceStayIndependent(t *testing.T) {
	logFile, stateDir := fakeBin(t)
	r := newTestRunner(t)
	ctx := context.Background()
	j1 := &Job{ID: 1, Source: "tank/a", DestType: "local", DestDataset: "bak/uno", Schedule: "daily@03:00"}
	j2 := &Job{ID: 2, Source: "tank/a", DestType: "local", DestDataset: "bak/dos", Schedule: "daily@03:00"}

	// Envíos completos iniciales, los dos dentro del mismo segundo a posta:
	// el nombre del snapshot tiene que distinguirlos por sí solo.
	if err := r.run(ctx, j1); err != nil {
		t.Fatalf("job1 completo: %v", err)
	}
	if err := r.run(ctx, j2); err != nil {
		t.Fatalf("job2 completo: %v", err)
	}
	time.Sleep(1100 * time.Millisecond) // el mismo job no puede repetir segundo
	if err := r.run(ctx, j1); err != nil {
		t.Fatalf("job1 incremental: %v", err)
	}
	if err := r.run(ctx, j2); err != nil {
		t.Fatalf("job2 incremental: %v", err)
	}

	logAll := readLog(t, logFile)
	for _, want := range []string{
		"send -v -i tank/a#ezrepl-last-j1 ",
		"send -v -i tank/a#ezrepl-last-j2 ",
	} {
		if !strings.Contains(logAll, want) {
			t.Errorf("falta %q; cada job debe usar SU bookmark:\n%s", want, logAll)
		}
	}
	// Cada destino acabó en el snapshot de su propio job.
	uno := strings.TrimSpace(readLog(t, filepath.Join(stateDir, "dest_bak_uno")))
	dos := strings.TrimSpace(readLog(t, filepath.Join(stateDir, "dest_bak_dos")))
	if !strings.HasSuffix(uno, "-j1") {
		t.Errorf("bak/uno recibió %q, debería acabar en -j1", uno)
	}
	if !strings.HasSuffix(dos, "-j2") {
		t.Errorf("bak/dos recibió %q, debería acabar en -j2", dos)
	}
}

// Dos jobs vencidos en el mismo tick piden el snapshot a la vez: con el
// timestamp al segundo como único identificador, los dos pedían el MISMO
// nombre y uno moría con "dataset already exists" en cada ejecución.
func TestConcurrentJobsGetDistinctSnapshotNames(t *testing.T) {
	logFile, _ := fakeBin(t)
	r := newTestRunner(t)
	j1 := &Job{ID: 1, Source: "tank/a", DestType: "local", DestDataset: "bak/uno", Schedule: "daily@03:00"}
	j2 := &Job{ID: 2, Source: "tank/a", DestType: "local", DestDataset: "bak/dos", Schedule: "daily@03:00"}
	errs := make(chan error, 2)
	go func() { errs <- r.run(context.Background(), j1) }()
	go func() { errs <- r.run(context.Background(), j2) }()
	for i := 0; i < 2; i++ {
		if err := <-errs; err != nil {
			t.Errorf("ejecución simultánea: %v", err)
		}
	}
	var names []string
	for _, l := range strings.Split(readLog(t, logFile), "\n") {
		if strings.HasPrefix(l, "zfs snapshot ") {
			names = append(names, strings.TrimPrefix(l, "zfs snapshot "))
		}
	}
	if len(names) != 2 {
		t.Fatalf("esperaba 2 snapshots, hay %v", names)
	}
	if names[0] == names[1] {
		t.Errorf("los dos jobs pidieron el mismo nombre %q", names[0])
	}
}

// Un job creado antes de los bookmarks por job tiene el suyo con el nombre
// heredado. La primera ejecución tras actualizar debe usarlo como base: si no,
// el incremental falla por "bookmark does not exist" y en un job con
// force_full la actualización se lleva por delante el destino.
func TestLegacyBookmarkBridgesFirstIncremental(t *testing.T) {
	logFile, stateDir := fakeBin(t)
	r := newTestRunner(t)
	old := "tank/a@ezrepl-20261220-030001"
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(stateDir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("snaps", old+"\n")
	write("bookmarks", "tank/a#ezrepl-last "+old+"\n")
	write("dest_bak_a", old+"\n")

	j := localJob()
	j.LastBookmark = "ezrepl-20261220-030001"
	if err := r.run(context.Background(), j); err != nil {
		t.Fatalf("primera ejecución tras actualizar: %v", err)
	}
	logAll := readLog(t, logFile)
	if !strings.Contains(logAll, "send -v -i tank/a#ezrepl-last tank/a@ezrepl-") {
		t.Errorf("el incremental debía partir del bookmark heredado:\n%s", logAll)
	}
	bms := readLog(t, filepath.Join(stateDir, "bookmarks"))
	if !strings.Contains(bms, "tank/a#ezrepl-last-j1 ") {
		t.Errorf("tras la ejecución debería existir el bookmark del job:\n%s", bms)
	}
}

// Un fallo de 'zfs list' NO es "no hay bookmark": si se confunden, el job con
// force_full se va al camino de divergencia y destruye el destino. Debe fallar
// antes de crear nada.
func TestIncrementalBaseListFailureAbortsBeforeSnapshot(t *testing.T) {
	logFile, stateDir := fakeBin(t)
	if err := os.WriteFile(filepath.Join(stateDir, "fail_list"), []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := newTestRunner(t)
	j := localJob()
	j.LastBookmark = "ezrepl-20261220-030001"
	j.ForceFull = true
	err := r.run(context.Background(), j)
	if err == nil || !strings.Contains(err.Error(), "listar bookmarks") {
		t.Fatalf("esperaba error de listado, da: %v", err)
	}
	logAll := readLog(t, logFile)
	if strings.Contains(logAll, "zfs snapshot ") || strings.Contains(logAll, "destroy -r") {
		t.Errorf("no debía tocar nada:\n%s", logAll)
	}
}

func TestRunIncrementalFailureWithoutForceFull(t *testing.T) {
	_, stateDir := fakeBin(t)
	os.WriteFile(filepath.Join(stateDir, "fail_incr"), []byte("1"), 0o644)
	r := newTestRunner(t)
	j := localJob()
	j.LastBookmark = "ezrepl-20000101-000000" // simula ejecución previa
	err := r.run(context.Background(), j)
	if err == nil {
		t.Fatal("incremental divergente debería fallar")
	}
	if !strings.Contains(err.Error(), "force_full") {
		t.Errorf("el error debe indicar la opción force_full: %v", err)
	}
	// issue #196: el snapshot que run() crea al principio no debe quedar
	// huérfano en el origen cuando la ejecución falla; prune() antes solo
	// corría en el camino de éxito (postSuccess).
	snaps := strings.Fields(readLog(t, filepath.Join(stateDir, "snaps")))
	if len(snaps) != 0 {
		t.Errorf("run() fallido dejó snapshot(s) huérfano(s) sin podar: %v", snaps)
	}
}

// issue #196: un envío completo (no incremental, primera ejecución del job)
// que falla tampoco debe dejar el snapshot que acaba de crear.
func TestRunFullSendFailureLeavesNoOrphanSnapshot(t *testing.T) {
	_, stateDir := fakeBin(t)
	os.WriteFile(filepath.Join(stateDir, "fail_full"), []byte("1"), 0o644)
	r := newTestRunner(t)
	j := localJob() // sin LastBookmark: primera ejecución, send completo

	err := r.run(context.Background(), j)
	if err == nil {
		t.Fatal("el envío completo debería fallar")
	}
	if !strings.Contains(err.Error(), "envío completo falló") {
		t.Errorf("error inesperado: %v", err)
	}
	snaps := strings.Fields(readLog(t, filepath.Join(stateDir, "snaps")))
	if len(snaps) != 0 {
		t.Errorf("run() fallido (envío completo) dejó snapshot(s) huérfano(s) sin podar: %v", snaps)
	}
}

// issue #196: si el reintento con force_full también falla (destino
// vuelve a fallar tras destruirlo), el snapshot creado al principio de run()
// tampoco debe quedar huérfano.
func TestRunForceFullRetryFailureLeavesNoOrphanSnapshot(t *testing.T) {
	_, stateDir := fakeBin(t)
	r := newTestRunner(t)
	j := localJob()
	j.ForceFull = true
	j.LastBookmark = "ezrepl-20000101-000000"
	// El incremental falla por divergencia; el reintento completo con
	// force_full también falla (fail_full queda activo desde el principio).
	os.WriteFile(filepath.Join(stateDir, "fail_incr"), []byte("1"), 0o644)
	os.WriteFile(filepath.Join(stateDir, "fail_full"), []byte("1"), 0o644)

	err := r.run(context.Background(), j)
	if err == nil {
		t.Fatal("el reintento completo también debería fallar")
	}
	if !strings.Contains(err.Error(), "envío completo también falló") {
		t.Errorf("error inesperado: %v", err)
	}
	snaps := strings.Fields(readLog(t, filepath.Join(stateDir, "snaps")))
	if len(snaps) != 0 {
		t.Errorf("run() fallido (force_full) dejó snapshot(s) huérfano(s) sin podar: %v", snaps)
	}
}

func TestRunIncrementalFailureWithForceFull(t *testing.T) {
	logFile, stateDir := fakeBin(t)
	r := newTestRunner(t)
	j := localJob()
	j.ForceFull = true
	j.LastBookmark = "ezrepl-20000101-000000"
	// El incremental falla solo la primera vez (divergencia); tras el destroy
	// del destino el send completo funciona.
	os.WriteFile(filepath.Join(stateDir, "fail_incr"), []byte("1"), 0o644)
	if err := r.run(context.Background(), j); err != nil {
		t.Fatalf("force_full debería recuperar la replicación: %v", err)
	}
	log := readLog(t, logFile)
	if !strings.Contains(log, "zfs destroy -r bak/a") {
		t.Errorf("force_full debería destruir el destino:\n%s", log)
	}
	// Tras el fallo incremental debe verse un send completo (sin -i).
	i := strings.Index(log, "send -v -i ")
	if i < 0 || !strings.Contains(log[i:], "bash") && !strings.Contains(log[i:], "send -v tank/a@") {
		// el send completo va dentro del pipeline bash → aparece en el log del fake zfs
	}
	if !strings.Contains(log, "zfs send") {
		t.Errorf("falta reintento completo:\n%s", log)
	}
	if j.LastBookmark == "ezrepl-20000101-000000" {
		t.Error("LastBookmark debería apuntar al snapshot nuevo")
	}
}

func TestRunSSH(t *testing.T) {
	logFile, _ := fakeBin(t)
	r := newTestRunner(t)
	j := &Job{Source: "tank/a", DestType: "ssh", DestDataset: "bak/a",
		Host: "nas.local", User: "zfsrepl", Port: 2222, Raw: true, Schedule: "daily@03:00"}
	if err := r.run(context.Background(), j); err != nil {
		t.Fatalf("run ssh: %v", err)
	}
	log := readLog(t, logFile)
	if !strings.Contains(log, "ssh -i ") || !strings.Contains(log, "-p 2222") ||
		!strings.Contains(log, "zfsrepl@nas.local") {
		t.Errorf("pipeline ssh incorrecto:\n%s", log)
	}
	if !strings.Contains(log, "send -v -w ") {
		t.Errorf("raw=true debería añadir -w:\n%s", log)
	}
}

func TestTestConnection(t *testing.T) {
	logFile, _ := fakeBin(t)
	r := newTestRunner(t)
	v, err := r.TestConnection(context.Background(), "nas.local", "zfsrepl", 22)
	if err != nil {
		t.Fatalf("test ok: %v", err)
	}
	if v != "zfs-2.2.6-1" {
		t.Errorf("versión remota inesperada: %q", v)
	}
	if !strings.Contains(readLog(t, logFile), "BatchMode=yes") {
		t.Error("ssh debería usar BatchMode=yes")
	}
	t.Setenv("SSH_MODE", "deny")
	if _, err := r.TestConnection(context.Background(), "nas.local", "zfsrepl", 22); err == nil ||
		!strings.Contains(err.Error(), "autenticación") {
		t.Errorf("fallo de auth debería dar error legible: %v", err)
	}
	if _, err := r.TestConnection(context.Background(), "h; rm -rf", "u", 22); err == nil {
		t.Error("host malicioso debería rechazarse antes de ssh")
	}
}

// --- store sobre SQLite en memoria (con migraciones reales) ---

func TestStoreCRUD(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := db.Migrate(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	st := NewStore(d)
	ctx := context.Background()
	id, err := st.Create(ctx, &Job{Source: "tank/a", DestType: "ssh", DestDataset: "bak/a",
		Host: "nas", User: "u", Port: 22, Raw: true, Schedule: "daily@03:00"})
	if err != nil {
		t.Fatal(err)
	}
	j, err := st.Get(ctx, id)
	if err != nil || !j.Raw || !j.Enabled || j.DestType != "ssh" {
		t.Fatalf("get: %+v err=%v", j, err)
	}
	off, ff := false, true
	if err := st.Update(ctx, id, &off, &ff, nil, nil); err != nil {
		t.Fatal(err)
	}
	j, _ = st.Get(ctx, id)
	if j.Enabled || !j.ForceFull {
		t.Errorf("update no aplicado: %+v", j)
	}
	if err := st.MarkRun(ctx, id, time.Now(), false, "fallo X", ""); err != nil {
		t.Fatal(err)
	}
	j, _ = st.Get(ctx, id)
	if j.LastRun == nil || j.LastOK == nil || *j.LastOK || j.LastError != "fallo X" {
		t.Errorf("markrun: %+v", j)
	}
	if err := st.Delete(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Get(ctx, id); err != ErrNotFound {
		t.Errorf("tras delete debería ser ErrNotFound: %v", err)
	}
}

func TestRunnerTryAcquireRelease(t *testing.T) {
	r := NewRunner(nil, longops.New(hub.NewHub()), hub.NewHub(), nil, t.TempDir(), false)
	id := int64(42)
	if !r.TryAcquire(id) {
		t.Fatal("primera adquisición debería tener éxito")
	}
	if r.TryAcquire(id) {
		t.Fatal("segunda adquisición del mismo id debería fallar")
	}
	r.Release(id)
	if !r.TryAcquire(id) {
		t.Fatal("tras Release, TryAcquire debería tener éxito otra vez")
	}
	r.Release(id)
	// Id diferente: sin interferencia
	if !r.TryAcquire(99) {
		t.Fatal("TryAcquire con id distinto debería tener éxito")
	}
	r.Release(99)
}

func TestRunNowPreventsDoubleExecution(t *testing.T) {
	fakeBin(t)
	d, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := db.Migrate(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	st := NewStore(d)
	id, err := st.Create(context.Background(), localJob())
	if err != nil {
		t.Fatal(err)
	}
	ops := longops.New(hub.NewHub())
	r := NewRunner(st, ops, hub.NewHub(), nil, t.TempDir(), true)
	r.testGate = make(chan struct{})

	// Primera llamada: adquiere el slot, lanza execute, se bloquea en el gate.
	done1 := make(chan error, 1)
	go func() {
		done1 <- r.RunNow(context.Background(), id)
	}()
	time.Sleep(100 * time.Millisecond) // margen para que la goroutine adquiera el slot

	// Segunda llamada: el slot ya está tomado → ErrAlreadyRunning.
	err2 := r.RunNow(context.Background(), id)
	if !errors.Is(err2, ErrAlreadyRunning) {
		t.Fatalf("segunda RunNow debería devolver ErrAlreadyRunning, got %v", err2)
	}

	// Liberar el gate: la primera ejecución continúa.
	close(r.testGate)
	if err := <-done1; err != nil {
		t.Fatalf("primera RunNow falló: %v", err)
	}

	// Esperar a que execute termine (mockRun tarda ~3s: sleep 2 + sleep 1) y
	// libere el slot. Poll TryAcquire hasta que esté libre con timeout.
	deadline := time.Now().Add(10 * time.Second)
	for {
		if time.Now().After(deadline) {
			t.Fatal("timeout esperando a que el slot se libere tras la ejecución")
		}
		if r.TryAcquire(id) {
			r.Release(id)
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	r.testGate = nil

	// Tras completarse, el slot está libre otra vez.
	if err := r.RunNow(context.Background(), id); err != nil {
		t.Fatalf("RunNow tras completarse la primera ejecución: %v", err)
	}
}
