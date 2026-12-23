#!/bin/sh
# easyzfs-update-weekly.sh — chequeo y aplicación semanal de actualizaciones.
#
# Ejecutado por easyzfs-update-weekly.timer (systemd, cadencia semanal).
# Descarga la release ESTABLE de GitHub, verifica sha256 y DELEGA la
# instalación en easyzfs-apply.sh.
#
# A diferencia del apply in-app (POST /api/update/apply → .restart-me flag →
# easyzfs-update.path → easyzfs-apply.sh), este script es AUTÓNOMO:
# no depende de que el servicio esté corriendo ni de un admin que pulse un botón.
#
# Por qué delega en vez de instalar él mismo: instalaba el binario por su
# cuenta, y entonces los dos caminos de actualización hacían cosas distintas
# después de descargar. Este se saltaba todo lo que viene después de copiar el
# fichero (#316):
#
#   - La copia para volver atrás iba a ${INSTALL_BIN}.bak-<fecha>, que no lee
#     nadie: el rollback solo mira <upd_dir>/easyzfs.prev. Medido en un host con
#     10 actualizaciones semanales: la copia de la víspera estaba en disco, 24 MB,
#     y la interfaz no ofrecía rollback porque easyzfs.prev no existía.
#   - Los helpers privilegiados empotrados en el binario no se sincronizaban
#     (#290), que es la desincronización que #290 vino a arreglar, de vuelta por
#     el único camino que corre solo.
#   - Y el fichero .bak-<fecha> se quedaba para siempre: 10 copias, 128 MB en
#     cuatro meses, sin nadie que las podara ni que las leyera.
#
# easyzfs-apply.sh ya hace todo eso (copia con su versión, comprueba que el
# binario arranca antes de pisar el que funciona, sincroniza helpers, reinicia),
# y install.sh lo instala SIEMPRE, fuera de la rama del auto-update semanal, así
# que está en cualquier host que tenga este timer.
#
# Uso: easyzfs-update-weekly.sh [<directorio-de-actualización> <binario-instalado>]
# Sin argumentos (unidades escritas por instaladores anteriores) las rutas se
# sacan de la unidad que ya invoca easyzfs-apply.sh en este host.
#
# Solo para tests (los fija el arnés, nunca el instalador):
#   EASYZFS_WEEKLY_PREFIX   directorio de los helpers (defecto /opt/easyzfs)
set -eu

APP=easyzfs
REPO=gnacho/easyzfs
PREFIX="${EASYZFS_WEEKLY_PREFIX:-/opt/easyzfs}"
MARKER="${PREFIX}/.release-id"
APPLY="${PREFIX}/easyzfs-apply.sh"
DEFAULT_BIN=/usr/local/bin/easyzfs
DEFAULT_UPD_DIR=/var/lib/easyzfs/update
TMP_DIR=$(mktemp -d)
trap 'rm -rf "$TMP_DIR"' EXIT INT TERM

log() { logger -t "$APP-update-weekly" "$@"; }

# Rutas: argumentos primero; si no, las de la unidad de apply ya instalada, que
# es donde install.sh dejó escrito el par (directorio, binario) de ESTE host;
# si tampoco, los valores por defecto.
UPD_DIR="${1:-}"
INSTALL_BIN="${2:-}"
if [ -z "$UPD_DIR" ] || [ -z "$INSTALL_BIN" ]; then
  unit_args=$(systemctl cat easyzfs-update.service 2>/dev/null \
    | awk -F'easyzfs-apply.sh' '/^ExecStart=/ && NF > 1 {print $2; exit}')
  # shellcheck disable=SC2086
  set -- $unit_args
  [ -n "$UPD_DIR" ] || UPD_DIR="${1:-$DEFAULT_UPD_DIR}"
  [ -n "$INSTALL_BIN" ] || INSTALL_BIN="${2:-$DEFAULT_BIN}"
fi

# 1. Detectar última release estable
echo "STEP:detect"
VER=$(curl -fsSL --max-time 20 "https://api.github.com/repos/$REPO/releases/latest" \
  | sed -n 's/.*"tag_name": *"\(v\?[0-9][^"]*\)".*/\1/p' | head -n1)
[ -n "$VER" ] || { log "no se pudo resolver la última release estable"; exit 4; }
VER_NO_V=$(printf '%s' "$VER" | sed 's/^v//')

# ¿Ya instalado?
if [ -f "$MARKER" ] && [ "$(cat "$MARKER" 2>/dev/null || true)" = "$VER_NO_V" ]; then
  log "al día ($VER_NO_V)"; exit 0
fi

# 2. Descargar binario y checksums
echo "STEP:download"
ARCH=$(uname -m | sed 's/x86_64/amd64/;s/aarch64/arm64/')
BIN="${APP}_linux_${ARCH}"
BASE="https://github.com/$REPO/releases/download/$VER"
curl -fL --max-time 120 "$BASE/$BIN" -o "$TMP_DIR/$APP"
curl -fL --max-time 30 "$BASE/checksums.txt" -o "$TMP_DIR/checksums.txt"

# 3. Verificar sha256
echo "STEP:verify"
expected=$(awk -v f="$BIN" '$2=="'"$BIN"'" || index($0, "  '"$BIN"'") {print $1; exit}' "$TMP_DIR/checksums.txt" 2>/dev/null || true)
[ -n "$expected" ] || { log "checksums.txt sin entrada para $BIN (¿release sin checksums?)"; exit 5; }
got=$(sha256sum "$TMP_DIR/$APP" | awk '{print $1}')
[ "$expected" = "$got" ] || { log "SHA256 NO coincide para $BIN"; exit 5; }
log "sha256 verificado: $BIN"

# 4. Instalar y reiniciar: lo hace easyzfs-apply.sh.
echo "STEP:install"
if [ ! -x "$APPLY" ]; then
  # Sin él no hay copia de seguridad, ni prueba de que el binario descargado
  # arranque, ni helpers al día. Instalarlo a pelo aquí es justo lo que dejaba
  # el host sin rollback, y un binario truncado instalado a ciegas deja el
  # servicio caído y sin interfaz desde la que arreglarlo. Es mejor no
  # actualizar: se reintenta la semana que viene y se arregla reinstalando.
  log "ABORTADO: falta ${APPLY}; sin él no se actualiza (reinstala EasyZFS para reponerlo)"
  exit 6
fi
if [ -e "${UPD_DIR}/.rollback-me" ]; then
  # Alguien ha pedido volver atrás y la unidad de path todavía no ha llegado.
  # Pasar por encima instalaría la versión nueva y se comería el rollback.
  log "hay un rollback pendiente; esta semana no se actualiza"
  exit 0
fi
# Las rutas quedan dichas en el journal: son las de ESTE host (argumentos,
# unidad o valores por defecto) y hasta ahora no había forma de saber con cuáles
# había trabajado una actualización que salió mal.
log "aplicando ${VER_NO_V} en ${UPD_DIR} sobre ${INSTALL_BIN} (vía ${APPLY})"
mkdir -p "$UPD_DIR"
install -m 0755 "$TMP_DIR/$APP" "${UPD_DIR}/easyzfs.new"
# El directorio es del usuario del servicio: la copia se le deja a él para que
# el updater in-app pueda seguir escribiendo ahí sin tropezar con un fichero
# de root.
chown --reference="$UPD_DIR" "${UPD_DIR}/easyzfs.new" 2>/dev/null || true
"$APPLY" "$UPD_DIR" "$INSTALL_BIN"

# El marcador solo se escribe si la instalación ha ido bien: si apply falla,
# set -e corta antes de llegar aquí y la semana que viene se reintenta.
printf '%s\n' "$VER_NO_V" > "$MARKER"

log "actualizado a $VER_NO_V"
echo "OK:$VER_NO_V"
