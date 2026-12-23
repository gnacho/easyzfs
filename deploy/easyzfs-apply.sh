#!/bin/sh
# easyzfs-apply.sh - instala una versión preparada por el updater y reinicia.
#
# Lo lanza easyzfs-update.service cuando easyzfs-update.path ve cambiar una de
# las dos banderas del directorio de actualización:
#
#   .restart-me   -> aplicar: instala easyzfs.new  (lo escribe /api/update/apply)
#   .rollback-me  -> volver atrás: instala easyzfs.prev (lo escribe /api/update/rollback)
#
# Por qué existe este script y no un ExecStart de una línea:
#
#  1. ANTES de pisar el binario en marcha hay que guardarlo. El updater corre
#     como el usuario del servicio y no puede escribir en INSTALL_BIN, así que
#     la copia solo se puede hacer aquí, que es donde hay root. Sin esa copia
#     no hay a qué volver y el rollback es una promesa vacía (#229).
#  2. Lo que se va a instalar se comprueba primero. 'install' acepta
#     igual de bien un fichero de 0 bytes, uno truncado a medias o uno de otra
#     arquitectura, y el resultado es un servicio que ya no arranca y una
#     interfaz que ya no existe para arreglarlo.
#
#  3. Los helpers privilegiados (easyzfs-sysd, easyzfs-hostns y este mismo
#     script) viajan dentro del binario y se sincronizan desde aquí, que es
#     donde hay root. Ver sync_helpers más abajo (#290).
#
#  4. Tras reiniciar se comprueba que la versión nueva arranca de verdad: la
#     app escribe su versión en <upd_dir>/.alive cuando ya escucha. Si no
#     aparece a tiempo, se vuelve a poner la copia (failback) y se apunta la
#     versión que falló en .update-failed, que el auto-update semanal no
#     vuelve a intentar hasta que salga otra (#434).
#
# Uso: easyzfs-apply.sh <directorio-de-actualización> <binario-instalado>
set -eu

UPD_DIR="${1:?falta el directorio de actualización}"
INSTALL_BIN="${2:?falta la ruta del binario instalado}"

NEW="${UPD_DIR}/easyzfs.new"
PREV="${UPD_DIR}/easyzfs.prev"
PREV_VER="${PREV}.version"

log() { echo "easyzfs-apply: $*"; }

ALIVE="${UPD_DIR}/.alive"
FAILED="${UPD_DIR}/.update-failed"
# Cuánto se espera a que la versión nueva escuche, y cuánto tiene que seguir
# viva después. Arrancar incluye migrar la base de datos, así que el margen es
# amplio: un failback por impaciencia sobre una versión buena es peor que
# esperar. Solo los tests los cambian.
HEALTH_TIMEOUT="${EASYZFS_APPLY_HEALTH_TIMEOUT:-180}"
HEALTH_SETTLE="${EASYZFS_APPLY_HEALTH_SETTLE:-5}"

# runnable - 0 si el fichero es un programa que el kernel sabe cargar.
#
# La prueba es ejecutarlo con -version, pero el criterio NO puede ser "sale 0":
# los binarios anteriores a esa opción salen con 2 (flag desconocido en Go) y
# son perfectamente válidos, y son justo los que va a encontrar el primer
# rollback de un host que viene de una versión antigua. Lo que distingue a un
# fichero inservible es que la shell no haya conseguido ejecutarlo. Códigos
# medidos en este equipo:
#
#   0    binario con -version, y también un fichero VACÍO (lo caza el -s de antes)
#   2    binario de EasyZFS sin la opción -version (válido)
#   126  cabecera ELF rota, ELF truncado, ELF de otra arquitectura
#   127  texto plano sin shebang
runnable() {
  "$1" -version >/dev/null 2>&1 && return 0
  case "$?" in
    126|127) return 1 ;;
    *) return 0 ;;
  esac
}

# La bandera se retira SIEMPRE y lo primero: si se quedase puesta tras un fallo,
# easyzfs-update.path la volvería a ver y el intento entraría en bucle.
if [ -e "${UPD_DIR}/.rollback-me" ]; then
  rm -f "${UPD_DIR}/.rollback-me"
  MODE=rollback
  SRC="$PREV"
else
  rm -f "${UPD_DIR}/.restart-me"
  MODE=apply
  SRC="$NEW"
fi

if [ ! -s "$SRC" ]; then
  log "ABORTADO: ${SRC} no existe o está vacío (${MODE})"
  exit 1
fi
chmod 0755 "$SRC" 2>/dev/null || true
# Prueba de vida con el binario bueno todavía en su sitio: un fichero truncado,
# de otra arquitectura o que no sea un programa muere aquí.
if ! runnable "$SRC"; then
  log "ABORTADO: el kernel no puede ejecutar ${SRC}; no se instala nada (${MODE})"
  exit 1
fi
NEW_VER="$("$SRC" -version 2>/dev/null || echo desconocida)"

if [ "$MODE" = apply ]; then
  # Copia de seguridad del binario que está en marcha, junto a su versión, para
  # que el rollback tenga algo real a lo que volver y la interfaz pueda decir a
  # qué versión volvería. Si el binario instalado es anterior a '-version' no
  # se sabe cuál es, pero la copia sirve igual.
  if cp -a "$INSTALL_BIN" "${PREV}.tmp" 2>/dev/null; then
    mv -f "${PREV}.tmp" "$PREV"
    BACKED_UP=1
    # Solo se escribe si se conoce: un binario anterior a -version no la sabe
    # decir, y la interfaz prefiere no decir nada antes que inventar un número.
    if PREV_V="$("$PREV" -version 2>/dev/null)" && [ -n "$PREV_V" ]; then
      printf '%s\n' "$PREV_V" > "$PREV_VER"
    else
      rm -f "$PREV_VER"
    fi
    log "copia de seguridad: ${PREV} (versión ${PREV_V:-desconocida})"
  else
    rm -f "${PREV}.tmp"
    log "AVISO: no se pudo copiar ${INSTALL_BIN}; esta actualización se queda sin rollback"
  fi
fi

install -m 0755 "$SRC" "$INSTALL_BIN"
log "${MODE}: instalada la versión ${NEW_VER} en ${INSTALL_BIN}"

# Los helpers privilegiados que acompañan a ESTA versión los lleva dentro el
# propio binario, así que se sincronizan aquí, con el binario ya instalado y
# antes de reiniciar. Hasta ahora no se tocaban nunca: el updater reemplazaba el
# binario y easyzfs-sysd se quedaba como estuviera el día de la instalación,
# con lo que cada arreglo del helper no llegaba jamás a un host en marcha
# (#290). Vale igual para el rollback: lo que corresponde es el helper de la
# versión que se acaba de poner.
sync_helpers() {
  bin="$1"
  # Un binario anterior a esta función no conoce la opción y no hay nada que
  # sincronizar: no es un error, es el host del que venimos.
  if ! "$bin" -helpers >/dev/null 2>&1; then
    log "el binario instalado no lleva helpers empotrados; no se sincroniza nada"
    return 0
  fi
  if ! command -v sha256sum >/dev/null 2>&1; then
    log "AVISO: sin sha256sum no se pueden comparar los helpers; no se sincroniza nada"
    return 0
  fi
  "$bin" -helpers | while read -r name mode path sha; do
    [ -n "$name" ] && [ -n "$path" ] && [ -n "$sha" ] || continue
    # Solo se actualiza lo que ya está instalado donde se espera. Si no está,
    # este script no es quién para decidir dónde debería ir: eso es cosa de
    # install.sh, y la interfaz avisa de lo que no cuadre.
    if [ ! -f "$path" ]; then
      log "helper ausente, no se instala desde aquí: ${path}"
      continue
    fi
    cur="$(sha256sum "$path" | cut -d" " -f1)"
    [ "$cur" = "$sha" ] && continue
    tmp="$(mktemp "$(dirname "$path")/.easyzfs-helper.XXXXXX")" || continue
    if ! "$bin" -write-helper "$name" > "$tmp"; then
      rm -f "$tmp"
      log "AVISO: no se pudo extraer ${name} del binario; ${path} se queda como estaba"
      continue
    fi
    got="$(sha256sum < "$tmp" | cut -d" " -f1)"
    if [ "$got" != "$sha" ]; then
      rm -f "$tmp"
      log "AVISO: lo extraído para ${name} no cuadra con su hash; ${path} se queda como estaba"
      continue
    fi
    chmod "$mode" "$tmp"
    # mv y no install: este script es uno de los helpers que se actualizan, y
    # reescribir en el sitio un fichero que la shell está leyendo no lo
    # garantiza nadie. Con mv el proceso en marcha conserva su inodo.
    mv -f "$tmp" "$path"
    log "helper actualizado: ${path} (${name})"
  done
}
sync_helpers "$INSTALL_BIN"

if [ "$MODE" = rollback ]; then
  # La copia se consume: ya está instalada, así que dejarla anunciaría un
  # rollback que no llevaría a ninguna parte.
  rm -f "$PREV" "$PREV_VER"
  systemctl restart easyzfs.service
  exit 0
fi

# wait_alive <versión> - 0 si el servicio llega a escuchar con esa versión y
# sigue activo un rato después. La prueba la escribe la propia app (.alive) al
# abrir el puerto; que systemd diga "active" no basta, porque lo dice en cuanto
# lanza el proceso, aunque muera un segundo después.
wait_alive() {
  i=0
  while [ "$i" -lt "$HEALTH_TIMEOUT" ]; do
    if [ "$(sed 's/^v//' "$ALIVE" 2>/dev/null)" = "$1" ]; then
      [ "$HEALTH_SETTLE" -gt 0 ] && sleep "$HEALTH_SETTLE"
      systemctl is-active --quiet easyzfs.service
      return $?
    fi
    sleep 1
    i=$((i + 1))
  done
  return 1
}

# record_failure <versión> <desde> - para la interfaz y para el auto-update.
record_failure() {
  {
    printf 'version=%s\n' "$1"
    printf 'from=%s\n' "$2"
    printf 'at=%s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  } > "${FAILED}.tmp" && chmod 0644 "${FAILED}.tmp" && mv -f "${FAILED}.tmp" "$FAILED"
}

rm -f "$ALIVE"
systemctl restart easyzfs.service

WANT="$(printf '%s' "$NEW_VER" | sed 's/^v//')"
if [ "$NEW_VER" = desconocida ]; then
  # Solo un binario anterior a -version llega aquí, y ese tampoco escribe
  # .alive: esperar sería volver atrás sin motivo.
  log "versión instalada desconocida: no se comprueba el arranque"
  exit 0
fi
if wait_alive "$WANT"; then
  rm -f "$FAILED"
  log "la versión ${WANT} está en marcha"
  exit 0
fi

FROM="$(cat "$PREV_VER" 2>/dev/null || echo desconocida)"
log "FALLO: la versión ${WANT} no ha arrancado en ${HEALTH_TIMEOUT}s"
# Solo se vuelve a la copia hecha en ESTA pasada: una más vieja que hubiera
# quedado de antes no es el binario que funcionaba hace un minuto.
if [ "${BACKED_UP:-0}" != 1 ] || [ ! -s "$PREV" ] || ! runnable "$PREV"; then
  record_failure "$WANT" "$FROM"
  log "sin copia de esta pasada: no se puede volver atrás"
  exit 1
fi
install -m 0755 "$PREV" "$INSTALL_BIN"
sync_helpers "$INSTALL_BIN"
record_failure "$WANT" "$FROM"
# La copia ya está instalada: dejarla anunciaría un rollback a la misma versión.
rm -f "$PREV" "$PREV_VER" "$ALIVE"
systemctl restart easyzfs.service
if [ "$FROM" = desconocida ]; then
  log "failback: reinstalada la copia (versión desconocida, no se espera su arranque)"
elif wait_alive "$(printf '%s' "$FROM" | sed 's/^v//')"; then
  log "failback: de vuelta en ${FROM}"
else
  log "AVISO: failback a ${FROM} hecho, pero tampoco ha respondido a tiempo"
fi
exit 1
