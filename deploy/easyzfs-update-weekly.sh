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

log() { logger -t "$APP-update-weekly" "$@"; }

# Resultado de la pasada, para la interfaz (#434): se escribe SIEMPRE al
# salir, también si set -e corta a mitad (una descarga que falla queda como
# "error" con el paso en el que murió). Valores: uptodate, updated, failed
# (instalada, no arrancó y se volvió atrás), disabled, skipped, error.
RESULT=error
RVER=""
DETAIL=""
STEP=start
finish() {
  rc=$?
  rm -rf "$TMP_DIR"
  [ -n "${UPD_DIR:-}" ] && [ -d "$UPD_DIR" ] || exit "$rc"
  [ "$RESULT" = error ] && [ -z "$DETAIL" ] && DETAIL="falló en el paso ${STEP} (código ${rc})"
  {
    printf 'at=%s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)"
    printf 'result=%s\n' "$RESULT"
    printf 'version=%s\n' "$RVER"
    printf 'detail=%s\n' "$DETAIL"
  } > "${UPD_DIR}/auto-update.status.tmp" 2>/dev/null || exit "$rc"
  chmod 0644 "${UPD_DIR}/auto-update.status.tmp" 2>/dev/null || true
  mv -f "${UPD_DIR}/auto-update.status.tmp" "${UPD_DIR}/auto-update.status" 2>/dev/null || true
  exit "$rc"
}
trap finish EXIT
trap 'exit 130' INT TERM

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

# Desactivado desde la interfaz (#434): la marca la pone la app en su propio
# directorio, porque el usuario del servicio no puede tocar el timer.
if [ -e "${UPD_DIR}/.auto-update-off" ]; then
  RESULT=disabled
  DETAIL="desactivado desde la interfaz"
  log "auto-update desactivado desde la interfaz; no se comprueba nada"
  exit 0
fi

# 1. Detectar última release estable
echo "STEP:detect"
STEP=detect
VER=$(curl -fsSL --max-time 20 "https://api.github.com/repos/$REPO/releases/latest" \
  | sed -n 's/.*"tag_name": *"\(v\?[0-9][^"]*\)".*/\1/p' | head -n1)
[ -n "$VER" ] || { log "no se pudo resolver la última release estable"; exit 4; }
VER_NO_V=$(printf '%s' "$VER" | sed 's/^v//')
RVER="$VER_NO_V"

# ¿Ya instalado?
if [ -f "$MARKER" ] && [ "$(cat "$MARKER" 2>/dev/null || true)" = "$VER_NO_V" ]; then
  RESULT=uptodate
  log "al día ($VER_NO_V)"; exit 0
fi

# Esta versión ya se instaló, no arrancó y apply.sh volvió atrás: no se repite
# cada semana. Se intentará la siguiente que se publique (o a mano desde la UI).
FAILED_VER="$(sed -n 's/^version=//p' "${UPD_DIR}/.update-failed" 2>/dev/null | sed 's/^v//' | head -n1)"
if [ -n "$FAILED_VER" ] && [ "$FAILED_VER" = "$VER_NO_V" ]; then
  RESULT=skipped
  DETAIL="la versión ${VER_NO_V} no arrancó en el intento anterior; se espera a la siguiente"
  log "$DETAIL"
  exit 0
fi

# 2. Descargar binario y checksums
echo "STEP:download"
STEP=download
ARCH=$(uname -m | sed 's/x86_64/amd64/;s/aarch64/arm64/')
BIN="${APP}_linux_${ARCH}"
BASE="https://github.com/$REPO/releases/download/$VER"
curl -fL --max-time 120 "$BASE/$BIN" -o "$TMP_DIR/$APP"
curl -fL --max-time 30 "$BASE/checksums.txt" -o "$TMP_DIR/checksums.txt"

# 3. Verificar sha256
echo "STEP:verify"
STEP=verify
expected=$(awk -v f="$BIN" '$2=="'"$BIN"'" || index($0, "  '"$BIN"'") {print $1; exit}' "$TMP_DIR/checksums.txt" 2>/dev/null || true)
[ -n "$expected" ] || { DETAIL="checksums.txt sin entrada para $BIN"; log "$DETAIL (¿release sin checksums?)"; exit 5; }
got=$(sha256sum "$TMP_DIR/$APP" | awk '{print $1}')
[ "$expected" = "$got" ] || { DETAIL="SHA256 no coincide para $BIN"; log "$DETAIL"; exit 5; }
log "sha256 verificado: $BIN"

# 4. Instalar y reiniciar: lo hace easyzfs-apply.sh.
echo "STEP:install"
STEP=install
if [ ! -x "$APPLY" ]; then
  # Sin él no hay copia de seguridad, ni prueba de que el binario descargado
  # arranque, ni helpers al día. Instalarlo a pelo aquí es justo lo que dejaba
  # el host sin rollback, y un binario truncado instalado a ciegas deja el
  # servicio caído y sin interfaz desde la que arreglarlo. Es mejor no
  # actualizar: se reintenta la semana que viene y se arregla reinstalando.
  DETAIL="falta ${APPLY}; reinstala EasyZFS para reponerlo"
  log "ABORTADO: falta ${APPLY}; sin él no se actualiza (reinstala EasyZFS para reponerlo)"
  exit 6
fi
if [ -e "${UPD_DIR}/.rollback-me" ]; then
  # Alguien ha pedido volver atrás y la unidad de path todavía no ha llegado.
  # Pasar por encima instalaría la versión nueva y se comería el rollback.
  RESULT=skipped
  DETAIL="hay una vuelta atrás pendiente"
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
if ! "$APPLY" "$UPD_DIR" "$INSTALL_BIN"; then
  # apply.sh deja .update-failed cuando instaló, la versión no arrancó y volvió
  # atrás. Cualquier otro fallo (no pudo instalar) se queda como error.
  if [ "$(sed -n 's/^version=//p' "${UPD_DIR}/.update-failed" 2>/dev/null | sed 's/^v//' | head -n1)" = "$VER_NO_V" ]; then
    RESULT=failed
    DETAIL="la versión ${VER_NO_V} no arrancó; se volvió a la anterior"
  else
    DETAIL="easyzfs-apply.sh no pudo instalar ${VER_NO_V}"
  fi
  log "$DETAIL"
  exit 7
fi

# El marcador solo se escribe si la instalación ha ido bien: si apply falla,
# set -e corta antes de llegar aquí y la semana que viene se reintenta.
printf '%s\n' "$VER_NO_V" > "$MARKER"
RESULT=updated

log "actualizado a $VER_NO_V"
echo "OK:$VER_NO_V"
