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
# Uso: easyzfs-apply.sh <directorio-de-actualización> <binario-instalado>
set -eu

UPD_DIR="${1:?falta el directorio de actualización}"
INSTALL_BIN="${2:?falta la ruta del binario instalado}"

NEW="${UPD_DIR}/easyzfs.new"
PREV="${UPD_DIR}/easyzfs.prev"
PREV_VER="${PREV}.version"

log() { echo "easyzfs-apply: $*"; }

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

if [ "$MODE" = rollback ]; then
  # La copia se consume: ya está instalada, así que dejarla anunciaría un
  # rollback que no llevaría a ninguna parte.
  rm -f "$PREV" "$PREV_VER"
fi

systemctl restart easyzfs.service
