# EasyZFS

<p align="center">
  <a href="README.md">English</a> |
  <a href="README.es.md">Español</a>
</p>

<p align="center">
  <a href="https://easyzfs.cloudless.club"><img alt="Sitio web" src="https://img.shields.io/badge/Website-easyzfs.cloudless.club-blue"></a>
  <a href="https://demo.easyzfs.cloudless.club"><img alt="Demo en vivo" src="https://img.shields.io/badge/Live%20demo-demo.easyzfs.cloudless.club-blue"></a>
  <a href="https://github.com/gnacho/easyzfs/releases"><img alt="Release" src="https://img.shields.io/github/v/release/gnacho/easyzfs"></a>
  <a href="https://github.com/gnacho/easyzfs/actions/workflows/release.yml"><img alt="CI" src="https://img.shields.io/github/actions/workflow/status/gnacho/easyzfs/release.yml?branch=main"></a>
  <a href="LICENSE"><img alt="Licencia" src="https://img.shields.io/github/license/gnacho/easyzfs"></a>
  <a href="https://ko-fi.com/gnacho"><img alt="Apóyame en Ko-fi" src="https://img.shields.io/badge/Ko--fi-Donate-ff5e5b?logo=ko-fi&logoColor=white"></a>
</p>

<p align="center"><a href="https://demo.easyzfs.cloudless.club"><strong>Prueba la demo en vivo</strong></a> en <code>demo.easyzfs.cloudless.club</code></p>

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/hero-es-dark.png">
    <source media="(prefers-color-scheme: light)" srcset="assets/hero-es-light.png">
    <img alt="Panel de EasyZFS mostrando dos pools (tank raidz1 degradado con oferta de reconstrucción, mirror ssd reconstruyéndose al 53%), barras de capacidad, estado de discos y de scrub" src="assets/hero-es-light.png" width="800">
  </picture>
</p>

EasyZFS es una app de gestión ZFS que vive **en el propio NAS**: un único
binario Go estático que envuelve los comandos del sistema (`zpool`, `zfs`,
`smartctl`, sensores hwmon), expone una API REST + SSE y sirve una PWA
embebida. Corre 24/7 con una huella mínima y se despliega en un LXC Debian
+ systemd. Sin Docker, sin sistema operativo de appliance, sin stack
pesado.

> **Prueba la demo en vivo**
>
> Mírala en funcionamiento sin instalar nada. Entra en **[demo.easyzfs.cloudless.club](https://demo.easyzfs.cloudless.club)** - dos pools de ejemplo con datos mock realistas, sin registro. En modo demo las acciones destructivas están bloqueadas, así que puedes explorar sin riesgo.

## ¿Por qué existe?

Tras años con NAS comerciales (primero Synology, luego QNAP) acabé con
ecosistemas cautivos sobre hardware que envejece rápido y no se puede
actualizar. Así que pasé a un HP mini con Proxmox, unificando NAS y homelab
en una sola caja. Proxmox no tiene una interfaz amigable para gestionar el
RAID, así que probé una MV con TrueNAS. Spoiler: fue un error. Todo
funcionaba, pero cada reinicio dejaba a los contenedores esperando a un
arranque lento de TrueNAS, consumía mucha RAM, pedía mantenimiento aparte y
orquestarlo con el resto del stack acabó siendo una fuente de estrés. Ganó
lo obvio: quitar TrueNAS e importar los pools directamente en Proxmox.
Gestionar ZFS a mano me enseñó los comandos, pero seguía echando de menos
una UI web pequeña, amigable y minimalista para el día a día. No encontré
ninguna que me convenciera, así que la construí.

## EasyZFS vs TrueNAS CE vs OpenMediaVault

El encuadre importa: TrueNAS y OMV son sistemas NAS completos (shares,
apps, VMs). EasyZFS no intenta serlo. Responde a una pregunta más
estrecha: ¿con qué gestionas tus pools ZFS? En esa categoría, este es el
panorama (análisis completo en [docs/easyzfs-vs-plataformas.md](docs/easyzfs-vs-plataformas.md)):

| | EasyZFS | TrueNAS CE | OMV 8 |
|---|:---:|:---:|:---:|
| RAM necesaria | **decenas de MB** | 8 GB (16 recomendados) | ~1 GB |
| Corre en | cualquier Linux, VM, LXC de 256 MB | solo su appliance | una Debian dedicada |
| ZFS es | el producto entero | el producto | un plugin de terceros |
| `zfs rewrite` (el defrag real) con UI | ✅ | solo CLI | ❌ |
| Checkpoint de pool con UI | ✅ | solo CLI | ❌ |
| Expansión RAID-Z con progreso en vivo | ✅ | ✅ | ❌ |
| Recomendaciones de sustitución de discos (qué disco, por qué, guardas) | ✅ | ❌ | ❌ |
| Avisos push al móvil, cero terceros | ✅ (Web Push) | email/webhooks | email |
| Eventos zed en vivo + progreso de operaciones (SSE) | ✅ | parcial | ❌ |
| Shares SMB/NFS, apps, VMs | ❌ (por diseño) | ✅ | ✅ |

Tres puntos cierran el caso:

1. **Corre donde las otras no caben.** Un LXC de 256 MB con cualquier
   distro ya es un servidor EasyZFS completo. TrueNAS exige 8 GB y la
   máquina entera; OMV exige una Debian dedicada.
2. **Avisos que llegan al bolsillo.** Web Push real al móvil con la app
   cerrada: horas de silencio, severidades, ES/EN, sin ningún servicio de
   terceros por medio. El aviso de "disco degradado" en 5 segundos vale
   más que un informe histórico.
3. **Cero riesgo de pivote.** EasyZFS hace una cosa y la seguirá haciendo.
   TrueNAS ha cambiado de rumbo tres veces en tres años y abandonó CORE;
   OMV mantiene ZFS vivo a través de un plugin de extras.

La cara honesta: no hay shares SMB/NFS/iSCSI, ni apps ni VMs, y TrueNAS
gana en RBAC granular, auditoría empresarial, madurez de la replicación y
comunidad. Si necesitas un NAS completo, usa TrueNAS. Si necesitas
controlar ZFS en cualquier Linux con 50 MB de RAM y un binario, EasyZFS es
la única herramienta de su categoría.

## ¿Por qué este stack?

- **Go, un único binario estático**: un daemon 24/7 en un LXC pequeño:
  ~12 MB, RSS mínima, sin runtime que mantener; una actualización es
  cambiar un fichero.
- **`modernc.org/sqlite` (Go puro)**: mantiene `CGO_ENABLED=0`, así el
  binario es totalmente estático y no necesita toolchain C en el NAS. Solo un
  conjunto pequeño de dependencias Go, a propósito.
- **Colectores + caché, nunca CLI desde HTTP**: los colectores sondean
  `zpool`/`smartctl`/sensores a una caché en memoria y publican SSE; los
  handlers solo leen la caché. La UI responde al instante por lentos que
  sean los discos.
- **systemd + sudoers limitado, sin Docker**: el servicio corre sin
  privilegios y solo eleva los binarios en whitelist (`zpool`, `zfs`,
  `smartctl`…). Docker añadiría una capa sin aportar nada aquí.
- **PWA embebida React + Vite**: la shell de UI (tema, i18n, ajustes) es
  compartida con mis otras apps, así que un arreglo llega a todas a la vez.

## Características

- Pools, datasets, snapshots, discos (SMART), temperaturas, en vivo por SSE
- Tareas programadas: snapshots, scrubs, tests SMART
  (`easyzfs-auto-AAAAMMDD-HHMM` más el id de la tarea, `-j<id>`, con retención
  por tarea: cada tarea solo poda los snapshots que ha creado ella, así que los
  escalones horario/diario/semanal sobre el mismo dataset funcionan, y un
  nombre puesto a mano está a salvo aunque empiece por el prefijo)
- Vista de tareas del sistema: timers de systemd + cron (solo lectura)
- Filtro de inventario de discos físicos: zvols, loop, particiones eMMC de
  boot y otros pseudo-dispositivos quedan ocultos; eMMC/USB sin SAT
  reportan SMART como "desconocido"
- Auth multiusuario (argon2id, roles admin/viewer), cookies de sesión
  HMAC-SHA256
- Registro de auditoría de toda acción mutante; las operaciones destructivas
  requieren `{"confirm":"<nombre>"}`
- Alertas Web Push (capacidad de pool, DEGRADED/FAULTED, scrubs con
  errores, temperatura de disco, avisos SMART); ver
  [Notificaciones push](#notificaciones-push)
- Modo demo (`DEMO=1`): datos mock realistas, toda mutación devuelve 403,
  así que es seguro para enseñar
- Endpoint MCP opcional para asistentes de IA (`EASYZFS_MCP_ENABLED=1`);
  ver [Asistentes de IA](#asistentes-de-ia-mcp)
- PWA: instalable, tema claro/oscuro, i18n es/en/auto
- SQLite embebido (WAL) para usuarios, sesiones, ajustes, alertas, series e
  historial de tareas

## Capturas

**Pools:** topología, salud y oferta de reconstrucción al detectar un disco libre**

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshot-pools-es-dark.png">
  <source media="(prefers-color-scheme: light)" srcset="assets/screenshot-pools-es-light.png">
  <img alt="Vista de pools mostrando el pool raidz1 tank degradado con banner de reconstrucción por disco libre, discos miembros con temperaturas y el mirror ssd reconstruyéndose" src="assets/screenshot-pools-es-light.png" width="800">
</picture>

**Discos:** salud SMART, temperaturas y horas encendido por disco físico**

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshot-disks-es-dark.png">
  <source media="(prefers-color-scheme: light)" srcset="assets/screenshot-disks-es-light.png">
  <img alt="Tabla de discos con modelo, serie, tamaño, temperatura, salud SMART y pool de cada disco físico, con un disco avisando de sectores reasignados" src="assets/screenshot-disks-es-light.png" width="800">
</picture>

**Ajustes:** tema, acento, usuarios, notificaciones push y backups**

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/screenshot-settings-es-dark.png">
  <source media="(prefers-color-scheme: light)" srcset="assets/screenshot-settings-es-light.png">
  <img alt="Página de ajustes con opciones de apariencia, color de acento, densidad, perfil e idioma" src="assets/screenshot-settings-es-light.png" width="800">
</picture>

## Qué debes esperar

EasyZFS es un proyecto personal, construido para mi propio homelab y
publicado como software libre (AGPL-3.0). Es y será siempre libre. No
puedo dedicarle jornada completa: evoluciona a mi ritmo, siguiendo primero
mis propias necesidades, y puedo tardar en responder a los issues. Con
colaboraciones o apoyo quizás podría crecer más rápido, pero no puedo
prometer nada. Funciona, corre 24/7 en producción en mi casa, y cada
versión se prueba ahí primero: si no la uso yo, no se publica.

## Instalación

Requisitos: Linux (x86_64 o arm64) con systemd y ZFS, acceso root.

Instalador interactivo (descarga el binario de la última release para tu
arquitectura e instala todo):

```bash
curl -fsSL https://raw.githubusercontent.com/gnacho/easyzfs/main/deploy/install.sh | bash   # (recomendado)
```

`deploy/install.sh` lo automatiza todo: detecta la distro, instala ZFS +
smartmontools si faltan, crea la cuenta de servicio (o modo root con
`--root-mode`), escribe `/etc/easyzfs/env` y la unit systemd, y verifica el
arranque. Soporta `--binary`, `--source`, `--port`, `--yes`
(no interactivo), `--no-auto-update` (no instala el timer de auto-update
semanal, útil si otra herramienta gestiona las actualizaciones),
`--uninstall` y `DRY_RUN=1` para un ensayo sin cambios. Sin `--auto-update` ni
`--no-auto-update`, una instalación nueva deja activo el auto-update semanal y
una reinstalación conserva lo que ya tenga el host, así que el instalador puede
lanzarse de nuevo desde otra herramienta sin cambiarlo. Se desactiva en
*Ajustes → Actualizaciones*. Tras cada actualización el servicio tiene que
volver a arrancar con la versión nueva; si no lo hace, se reinstala sola la
anterior y esa versión se salta hasta que salga otra.
[Léelo antes de ejecutarlo](deploy/install.sh): es shell plano.

```bash
bash deploy/install.sh --binary ./easyzfs --yes
```

<details>
<summary><strong>Instalación manual</strong></summary>

```bash
install -m 0755 easyzfs /usr/local/bin/easyzfs
useradd -r -s /usr/sbin/nologin easyzfs || true
install -d -o easyzfs -g easyzfs /var/lib/easyzfs
install -m 0644 deploy/easyzfs.service /etc/systemd/system/easyzfs.service
install -m 0440 -o root -g root deploy/easyzfs.sudoers /etc/sudoers.d/easyzfs
visudo -cf /etc/sudoers.d/easyzfs   # valida la sintaxis
# helpers root: tareas del sistema confinadas + zfs/zpool en el namespace del host
install -d -m 0755 /usr/local/libexec
install -m 0755 deploy/easyzfs-sysd deploy/easyzfs-hostns /usr/local/libexec/

# /etc/easyzfs/env (chmod 600, root:easyzfs 640):
#   SESSION_SECRET=<cadena-aleatoria-larga>
#   ADMIN_PASSWORD=<solo primer boot; si no se define, se genera una y se loguea una vez>
#   LISTEN_ADDR=127.0.0.1:8080   # recomendado si Nginx Proxy Manager vive en el mismo host
#   DB_PATH=/var/lib/easyzfs/app.db
#   COOKIE_SECURE=1        # cuando NPM sirva SSL (cookie Secure)

systemctl daemon-reload && systemctl enable --now easyzfs
journalctl -u easyzfs -f   # primer boot: anota la contraseña bootstrap si se genera
```

</details>

### Privilegios: sudoers limitado (recomendado) o root consciente

El backend necesita ejecutar un puñado de binarios como root (`zpool`,
`zfs`, `smartctl`, `lsblk`, `crontab` (solo para leer el
crontab de root en la vista Tareas), más `udisksctl`/`hdparm` para apagar
discos libres). Editar programaciones de tareas del sistema y migrar
entradas de cron a timers de systemd pasa por un helper root confinado
(`/usr/local/libexec/easyzfs-sysd`) que solo acepta tres operaciones
validadas (`cron-set`, `timer-set`, `cron-to-timer`) sobre ficheros en
whitelist. El servicio nunca tiene escritura libre en `/etc/cron*` ni
`/etc/systemd`. `zfs` y `zpool` se ejecutan a través de
`/usr/local/libexec/easyzfs-hostns`, un helper que solo acepta esos dos
comandos y los relanza en el namespace de montaje del host: la unit corre con
namespace propio (`ProtectSystem=full`, `ProtectHome`, `PrivateTmp`) y, sin
él, un dataset creado desde la UI queda montado solo dentro del servicio y el
host lo ve `mounted=no`. `executil` decide automáticamente: si el proceso **no**
corre como root, antepone `sudo -n` a cada comando; como root los ejecuta
directamente. Anulable con `EASYZFS_SUDO=0|1` (default: auto). Dos opciones
de despliegue:

**Opción A: usuario `easyzfs` + sudoers limitado (recomendado).** El
servicio corre sin privilegios y solo puede elevar esos binarios. Es la
configuración del `easyzfs.service` incluido (por eso **no** lleva
`NoNewPrivileges=yes`: sudo necesita el bit setuid). Instala
`deploy/easyzfs.sudoers`:

```
easyzfs ALL=(root) NOPASSWD: /usr/sbin/zpool, /usr/sbin/zfs, /usr/sbin/smartctl, /usr/bin/lsblk, /usr/bin/crontab -l, /usr/sbin/hdparm -y /dev/*, /usr/bin/udisksctl power-off -b /dev/*, /usr/bin/dd if=/dev/* of=/dev/null bs=1M count=2048, /usr/local/libexec/easyzfs-sysd, /usr/local/libexec/easyzfs-hostns
```

`crontab`, `hdparm`, `udisksctl` y `dd` quedan fijados a los argumentos
exactos que usa el código (lectura del crontab; standby/apagado de disco;
una lectura acotada del dispositivo para hacer parpadear su LED), de modo
que no puedan usarse como vía de ejecución de código como root.

Fíjate en lo que **no** está en la lista: ningún intérprete de shell y
ningún `ssh`. Autorizar cualquiera de los dos equivaldría a `NOPASSWD: ALL`,
porque `bash -c` acepta código arbitrario y `ssh -o ProxyCommand=...`
ejecuta un comando local arbitrario. Por eso el pipeline de replicación
lanza su shell sin privilegios y eleva los `zfs` de dentro, y `ssh` no se
eleva nunca: su clave vive en el directorio de datos del propio usuario del
servicio.

**Opción B: root consciente.** Cambia `User=easyzfs`/`Group=easyzfs` a
`User=root` en la unit (o define `EASYZFS_SUDO=0` con otro usuario lo
bastante privilegiado). Una elección consciente y documentada para un
appliance cuyo propósito es administrar el sistema, pero concede mucho más
que la opción A.

Si hay un proxy delante (NPM/Caddy), SSE ya envía
`X-Accel-Buffering: no`; en nginx añade también `proxy_buffering off` para
`/api/events`.

> **Nginx Proxy Manager en el mismo host**: usa
> `LISTEN_ADDR=127.0.0.1:8080` para que el backend solo sea alcanzable a
> través de NPM, y `COOKIE_SECURE=1` cuando NPM sirva SSL.

## Configuración

El servicio lee `/etc/easyzfs/env`:

| Var | Default | Descripción |
|---|---|---|
| `LISTEN_ADDR` | `:8080` | Dirección de escucha |
| `DB_PATH` | `/var/lib/easyzfs/app.db` | Ruta de la BD SQLite |
| `SESSION_SECRET` | *(efímero)* | Secreto HMAC de sesiones (defínelo en producción) |
| `ADMIN_PASSWORD` | *(generada)* | Primera contraseña de admin (bootstrap) |
| `DEMO` | - | `1` = modo demo (mock + mutaciones bloqueadas) |
| `MOCK` | - | `1` = colectores mock |
| `COOKIE_SECURE` | - | `1` = cookie Secure (tras proxy TLS) |
| `EASYZFS_MCP_ENABLED` | - | `1` = endpoint MCP para asistentes de IA en `/mcp` |
| `EASYZFS_MCP_RATE_PER_MIN` | `60` | Rate limit por IP para peticiones `/mcp` |
| `EASYZFS_SUDO` | auto | `1`/`0` fuerza o desactiva `sudo -n` en zpool/zfs/smartctl/lsblk/crontab |
| `EASYZFS_EMBED_ORIGIN` | - | Origen (o varios, separados por espacios) al que se permite embeber la interfaz web en un iframe. Si se define, se envía `frame-ancestors` para esos orígenes y no se envía `X-Frame-Options`. Sin definir: el embebido se deniega. Ver "Embeber la interfaz web en otro panel" |
| `EASYZFS_BASE_PATH` | - | Ruta base bajo la que se sirve la app en el modo integrado de ProxMenux (por ejemplo `/plugins/easyzfs`). Requiere `EASYZFS_PLUGIN_SECRET` |
| `EASYZFS_PLUGIN_SECRET` | - | Clave HMAC en hexadecimal (64 caracteres) que firma las cabeceras de identidad del Monitor de ProxMenux en modo integrado |
| `RETENTION_DAYS` | `30` | Días que se guardan las muestras crudas antes de agregarse a media diaria, 1-1825 (de madrugada, a las 03:30). La media diaria se conserva 5 años, así que cambiar este valor no acorta el histórico que se ve en las gráficas |
| `EASYZFS_SENSORS_INTERVAL` | `30` | Intervalo de lectura de temperatura de discos en segundos, 1-86400. En discos donde leer la temperatura reinicia el temporizador de spindown, la propia documentación de `drivetemp` del kernel dice que hay que usar un intervalo mayor que el doble del timeout de spindown, o los discos afectados no se duermen nunca |
| `EASYZFS_ZPOOL_INTERVAL` | `10` | Intervalo de recolección completa en segundos, 1-86400, con la web UI abierta |
| `EASYZFS_ZPOOL_ALERT_INTERVAL` | `60` | Intervalo del heartbeat de salud/alertas en segundos, 1-86400, con la UI cerrada |
| `EASYZFS_ZPOOL_IDLE_INTERVAL` | `300` | Intervalo de recolección completa en segundos, 1-86400, con la UI cerrada |
| `VAPID_PUBLIC_KEY` | - | Clave pública Web Push (generada por el instalador) |
| `VAPID_PRIVATE_KEY` | - | Clave privada Web Push (solo servidor; push desactivado si falta) |
| `VAPID_SUBJECT` | `mailto:easyzfs@localhost` | Contacto VAPID (`mailto:`, requerido por Safari) |

Reinicia tras cambios: `sudo systemctl restart easyzfs`.

Cuando `deploy/install.sh` se ejecuta otra vez sobre una instalación existente reescribe el fichero con las variables que gestiona (dirección de escucha, base de datos, secretos, claves VAPID y `DEMO`) y deja el resto como estaban, así que los ajustes opcionales añadidos a mano, como `COOKIE_SECURE`, `EASYZFS_MCP_ENABLED` o `EASYZFS_EMBED_ORIGIN`, sobreviven a una reinstalación.

### Embeber la interfaz web en otro panel

Define `EASYZFS_EMBED_ORIGIN` con el origen de la página que embebe EasyZFS (un origen, o varios separados por espacios, por ejemplo `https://panel.example.com:8443`). Las respuestas pasan a llevar `frame-ancestors` para esos orígenes y dejan de enviar `X-Frame-Options`, así que la interfaz se puede embeber desde esos orígenes y solo desde esos. Sin la variable, el embebido sigue denegado.

La cookie de sesión usa `SameSite=Lax`, así que el navegador solo la envía dentro de la página embebida cuando quien la embebe está en el mismo sitio que EasyZFS: mismo dominio registrado y mismo esquema. `https://panel.example.com` embebiendo `https://nas.example.com:8080` funciona. Una página de otro sitio obtiene la pantalla de inicio de sesión y no puede entrar. En ese caso, sirve ambos desde el mismo sitio o embebe EasyZFS a través de un proxy inverso en el origen que embebe.

## Asistentes de IA (MCP)

EasyZFS puede exponer un endpoint local de [MCP](https://modelcontextprotocol.io/)
para asistentes de IA. Está desactivado por defecto y es de solo lectura:

1. Añade `EASYZFS_MCP_ENABLED=1` a `/etc/easyzfs/env` y reinicia el servicio.
2. Crea una API key de solo lectura en **Ajustes → API keys**.
3. Apunta tu cliente MCP a `http://<host>:8080/mcp` y envía la clave como
   `Authorization: Bearer ez_...`.

El endpoint nunca acepta la cookie de sesión del navegador. La primera tanda de
tools es de solo lectura y responde desde las cachés de los colectores:
`server_status`, `list_pools`, `pool_health`, `list_datasets`,
`list_snapshots`, `list_disks` y `alerts`. `/mcp` tiene rate limit por IP,
60 peticiones/minuto por defecto, ajustable con `EASYZFS_MCP_RATE_PER_MIN`.

Ejemplo para OpenCode:

```json
{
  "$schema": "https://opencode.ai/config.json",
  "mcp": {
    "easyzfs": {
      "type": "remote",
      "url": "http://127.0.0.1:8080/mcp",
      "oauth": false,
      "headers": {
        "Authorization": "Bearer {env:EASYZFS_MCP_TOKEN}"
      }
    }
  }
}
```

Define `EASYZFS_MCP_TOKEN` con la API key de solo lectura que se muestra una
vez en Ajustes.

## Modos demo y mock

- `DEMO=1`:datos mock realistas (pools `tank`/`ssd`, 7 discos, un scrub
  progresando en vivo por SSE) y **toda mutación devuelve 403
  `demo_mode`**.
- `MOCK=1`:mismos datos mock pero las mutaciones intentan ejecutar los
  comandos reales (fallarán sin ZFS). Para desarrollo de frontend sin un
  host ZFS.

## Notificaciones push

EasyZFS puede enviar alertas **Web Push** a tu móvil/navegador **con la app
cerrada** (capacidad de pool, pools DEGRADED/FAULTED, scrubs con errores,
temperatura de disco, avisos SMART). Con la app abierta ya las recibes en
vivo por SSE. El push es solo para dispositivos con la app cerrada; las
alertas críticas siempre notifican.

- **Claves VAPID**: el instalador las genera automáticamente en la primera
  instalación (`easyzfs -generate-vapid`) y guarda `VAPID_PUBLIC_KEY`,
  `VAPID_PRIVATE_KEY` y `VAPID_SUBJECT` en `/etc/easyzfs/env`. Las
  reinstalaciones conservan las claves existentes (regenerarlas invalidaría
  todas las suscripciones). Sin claves el servidor arranca con el push
  desactivado.
- **HTTPS obligatorio**: Web Push solo funciona en contextos seguros.
  `localhost` vale tal cual; para acceso remoto pon EasyZFS tras Nginx
  Proxy Manager con SSL.
- **iOS/iPadOS**: el push requiere la PWA instalada en la pantalla de
  inicio (Compartir → "Añadir a pantalla de inicio"), y luego activar las
  alertas desde Ajustes.
- Actívalas por dispositivo en **Ajustes → Notificaciones push**.

## Formato de programación de tareas

`hourly@:15` · `daily@06:00` · `weekly:sun@03:00` · `monthly:1@02:00`
(hora local del NAS; monthly acepta días 1-28).

## Arquitectura

```
main.go                 wiring: config → db → collectors → scheduler → hub → HTTP
internal/
  config/               env → struct validado
  db/                   SQLite (modernc.org/sqlite, WAL, busy_timeout) + migraciones
  settings/             ajustes (única fila JSON) y umbrales de alerta
  users/                multiusuario, contraseñas argon2id, bootstrap de admin
  auth/                 sesiones cookie HttpOnly token|HMAC-SHA256 + middleware de roles
  collectors/           zpool / smart / sensors / schedsys / maintenance / mock (caché en memoria)
  actions/              operaciones ZFS reales (whitelists, confirm, audit_log)
  scheduler/            tareas snapshot/scrub/smart con formato de programación propio
  alerts/               umbrales (capacidad, temp, SMART, scrub) → tabla alerts + SSE
  hub/                  broker SSE (heartbeat 25s, X-Accel-Buffering: no)
  httpapi/              handlers REST (leen caché, NUNCA ejecutan CLI)
  mcp/                  endpoint MCP para asistentes de IA (Bearer-only, tools read-only)
  model/                tipos del contrato API
  executil/             exec.CommandContext defensivo con timeout (sudo -n auto si no es root)
```

Los handlers HTTP **leen la caché de los colectores**; nunca ejecutan
comandos del sistema. Las operaciones largas (scrub, resilver, tests
SMART) se lanzan como acciones y su progreso se observa vía el colector
correspondiente, que publica eventos SSE.

## Contrato API

Ver [`docs/api-contract.md`](docs/api-contract.md). Resumen: auth por
cookie `easyzfs_session`; errores `{"error","message"}`; las operaciones
destructivas requieren `{"confirm":"<nombre>"}` y quedan en `audit_log`;
bajo `DEMO=1` las mutaciones devuelven 403 `demo_mode`.

## Compilación

Requisitos: Go 1.23+, Node 20+ (solo si recompilas el front).

```bash
go mod tidy        # go.sum está commiteado; tidy solo si cambian deps
make build         # = web (vite) + CGO_ENABLED=0 go build -o easyzfs .
```

Dependencias Go (mantenidas a 2 a propósito):

- `modernc.org/sqlite`:driver SQLite en Go puro: permite `CGO_ENABLED=0`
  (binario estático, sin toolchain C en el NAS).
- `golang.org/x/crypto`:`argon2.IDKey` para los hashes de contraseña (la
  stdlib no trae argon2).

## Documentos

- [EasyZFS vs TrueNAS CE vs OpenMediaVault](docs/easyzfs-vs-plataformas.md): comparativa honesta de control ZFS.
- ["Defrag" en ZFS (`zfs rewrite`) y comparativa de roadmap](docs/easyzfs-comparativa-roadmap.md).
- [Contrato API](docs/api-contract.md).

## Registro de cambios

### v2.10.4

Seis arreglos, todos salidos de una auditoría de los caminos de instantáneas,
replicación, notificaciones e instalador. Dos pueden perder datos que habías
pedido conservar, así que esta conviene no dejarla esperando.

**Arreglos**

- Una tarea de instantáneas nueva podía borrar las instantáneas que guardaba una
  borrada. Las instantáneas automáticas llevan en el nombre el id de su tarea y
  cada tarea solo poda las suyas, pero la tabla `jobs` no tenía `AUTOINCREMENT`,
  así que SQLite daba el id de la última tarea borrada a la siguiente que se
  creaba, y esa tarea nueva aplicaba su retención a instantáneas que no había
  tomado ella (#551). Los ids ya no se reutilizan y, además, una tarea se niega
  a podar una instantánea anterior a ella misma, lo que cubre también una
  instalación nueva o una copia importada, donde los ids todavía pueden
  coincidir.
- La replicación no se recuperaba sola si el primer envío completo se cortaba
  por la red o por un reinicio: el destino se quedaba con una recepción a medias
  que solo el camino incremental sabía limpiar, así que todas las ejecuciones
  siguientes fallaban con `contains partially-complete state`, también con
  `force_full`. La única salida era ejecutar `zfs receive -A` a mano (#556).
  Ahora lo limpia él, y solo cuando el token de continuación dice que esa
  recepción a medias salió de esta tarea. Si salió de otro sitio, la tarea se
  para y te dice el comando, en vez de tocar datos que no son suyos.
- Un `zfs bookmark` fallido dejaba la replicación sin base incremental, así que
  la tarea se quedaba atascada o, con `force_full`, destruía el destino y lo
  enviaba todo otra vez aunque ambos lados siguieran compartiendo una
  instantánea (#557). Cuando se escribe el marcador la copia ya está en el
  destino, de modo que un fallo ahí ya no tumba la tarea: el siguiente
  incremental continúa desde la instantánea. Con tres o más tareas sobre un
  mismo origen, cada una podaba además las instantáneas de replicación de las
  demás, y podía quitarles la base que necesitaban. Ahora cada tarea conserva
  las suyas.
- Reinstalar como usuario normal con `sudo` borraba la configuración. El fichero
  de entorno es de root con permisos 600, y el instalador lo escribía con `sudo`
  pero lo leía sin él, así que daba la máquina por nueva y regeneraba
  `SESSION_SECRET`, `WEBHOOK_SECRET` y las claves VAPID, perdiendo las sesiones
  y las suscripciones de notificaciones (#559). También conserva ya la dirección
  de escucha: reinstalar no puede abrir a toda la red un panel que escuchaba
  solo en 127.0.0.1.
- Una alerta sale ahora a todas las suscripciones a la vez. Un destino lento, o
  uno que pedía esperar, retenía a los demás, y la cola de las horas de silencio
  hacía lo mismo. `Retry-After` se sigue respetando, con un tope de diez
  minutos, porque ese destino lo pone el navegador de cada usuario.
- Migrar una línea de cron con los campos separados por tabuladores o por varios
  espacios creaba un temporizador roto, sin avisar: el usuario y el comando
  quedaban desplazados (#554).
- Los flujos de eventos seguían abiertos tras cerrar sesión. El flujo dura horas
  y la sesión solo se comprobaba al abrirlo, así que seguía entregando hasta que
  lo cerraba el navegador. Ahora se revalida en cada latido.
- Activar las notificaciones del navegador en modo integrado de ProxMenux
  respondía `500` con `FOREIGN KEY constraint failed` debajo: en ese modo la
  identidad la firma el Monitor y no se crea fila en `users`, que es a quien
  referencian las suscripciones (#562). Ahí ya no se ofrecen notificaciones del
  navegador, y la página de ajustes explica por qué. Guardar cuentas que EasyZFS
  no gestiona sería peor que quedarse sin ellas en ese modo, donde las alertas
  siguen saliendo por los demás canales.

### v2.10.3

Un solo arreglo, publicado aparte porque rompe la replicación a cualquiera que
venga de la 2.9.x.

**Arreglos**

- El primer incremental de cada trabajo de replicación fallaba tras actualizar
  desde 2.9.x: el bookmark heredado `#ezrepl-last` no se detectaba nunca.
  OpenZFS no lista los bookmarks del propio dataset si al listado no se le pasa
  `-d 1`, así que `sourceBookmarks()` volvía vacío y el trabajo no tenía desde
  dónde continuar. Según el trabajo, caía a envío completo o se paraba (#539).
  Lo reportó y diagnosticó @javilopezalarcon, que además propuso el arreglo.
  Quien lo sorteó con `zfs bookmark <ds>#ezrepl-last <ds>#ezrepl-last-jN` puede
  dejar ese bookmark donde está: ya no estorba.

Lo demás desde la 2.10.2 es fontanería de compilación y no llega al producto:
Dependabot mantiene el repositorio al día, los dos workflows leen la versión de
Go de `go.mod` en vez de fijarla por duplicado, y las familias de dependencias
acopladas llegan como una sola actualización en lugar de paquete a paquete.

### v2.10.2

Arreglos de las issues que estaban aparcadas, con un repaso de todos antes de publicar. Reconocer una alerta ya sirve de algo, los errores salen en el idioma de la interfaz y un admin puede desbloquear a quien ha perdido el segundo factor.

**Cambios de comportamiento**

- **Reconocer una alerta la silencia hasta que la condición se despeja (#368)**: un pool que sigue DEGRADED ya no vuelve con un aviso nuevo en la siguiente pasada. Vuelve a avisar si empeora (sube de nivel, o un pool o un disco cambia de estado) o si la condición se despeja y reaparece. Los sucesos sueltos sin señal de "despejado" (errores nuevos de disco, un scrub con errores, eventos de ZED) no se silencian. Las alertas reconocidas antes de esta versión cuentan como despejadas.
- **El botón de demo del login viene desactivado, y se desactiva una vez en las instalaciones existentes (#514)**. Se puede volver a activar con `PUT /api/settings`. El interruptor de la actualización automática pasa a la derecha de la barra de admin.
- **Cambios en la API**: `GET /api/snapshots/diff` devuelve como mucho 10.000 elementos y pone `X-Diff-Truncated: true` si había más. Un diff vacío es `[]` en vez de `null` (#375). `GET /api/users` incluye `totp_enabled` (#216).

**Novedades**

- Un admin puede quitar la verificación en dos pasos de otro usuario desde Ajustes > Usuarios, para quien ha perdido el autenticador y los códigos de recuperación (#216).
- Los errores de la API salen en el idioma de la interfaz. También el tooltip del indicador SMART (#222).

**Arreglos**

- Un hash de contraseña guardado con parámetros argon2 fuera de rango podía tumbar el servicio por falta de memoria. Ahora se rechaza (#234).
- Un error de la base de datos al vaciar la cola de push ya no envía la mitad ni pierde lo que se encoló durante el envío (#219).
- Ajustes montaba dos veces la comprobación de actualizaciones (#231).
- El aviso de "actualización aplicada" podía salir con una versión que no era la que estaba en marcha (#397).
- Un pool recreado con el mismo nombre ya no hereda el historial del anterior (#410).
- Comparar dos snapshots con millones de cambios ya no mete toda la salida en memoria (#375).
- Un disco que pasaba de DEGRADED a FAULTED o REMOVED no avisaba, porque todos esos estados tienen el mismo nivel. Además, un pool que vuelve a ONLINE despeja las alertas de estado de sus discos, así que un disco de repuesto que reutilice el nombre no queda silenciado.

### v2.10.1

Tres arreglos pequeños sobre la v2.10.0. Si actualizas una instalación existente, sigue valiendo la nota de la v2.10.0: pasa `deploy/install.sh` una vez para que los helpers, incluido el script de la actualización automática semanal, sean los nuevos.

- **Datasets solo ofrece las acciones que ZFS aceptaría (#490)**: Montar o Desmontar según el estado, Promover solo en clones, sin Borrar ni Renombrar en el dataset raíz de un pool y Rewrite solo con el dataset montado. `GET /api/datasets` incluye ahora `mounted` y `origin`.
- **La barra de uso sigue los umbrales de capacidad de Ajustes (#453)**: la barra de la tarjeta del pool y el medidor de capacidad del panel usaban un 80/90 % fijo mientras las alertas usaban los umbrales configurados. `GET /api/pools` y `GET /api/overview` incluyen ahora `cap_warn_pct` y `cap_crit_pct`.
- **Un scan que empieza y acaba entre dos recolectas ya actualiza las vistas (#463)**: Pools y el panel se quedaban con la fecha y los errores del scan anterior hasta recargar.
- Las notas de la v2.10.0 incluyen ahora el aviso para instalaciones existentes (#506).

### v2.10.0

Una versión de mantenimiento a fondo: más de cien correcciones desde la v2.9.37, una actualización automática semanal que vuelve atrás sola y un registro de cambios dentro de la app.

**Notas de actualización**

- **La actualización automática viene activada (#436)**: una vez por semana EasyZFS instala la última versión, comprueba que el servicio responde y, si no, vuelve al binario anterior. Una versión que falló se salta hasta que salga otra más nueva. Se desactiva con un interruptor en Ajustes.
- **Los helpers de root van dentro del binario (#303, #304)** y se sincronizan en cada actualización, también en la semanal (#317). Ajustes avisa si los helpers del disco no son los de la versión en marcha.
- **Instalaciones existentes: pasa el instalador una vez después de actualizar.** La actualización a la 2.10.0 la hacen los scripts que ya hay en disco, que son anteriores a la sincronización, así que los helpers se quedan como estaban, incluido el script de la actualización automática semanal. Hasta que vuelvas a ejecutar `deploy/install.sh` sobre la instalación, la semanal sigue instalando sin comprobar el arranque ni volver atrás, y Ajustes muestra los helpers como desfasados o ausentes. Volver a ejecutarlo conserva la base de datos, tus ajustes y tu elección sobre la actualización automática (#169).
- **Se rechazan las modificaciones que llegan desde otro sitio en el navegador (#389)**: una petición con `Sec-Fetch-Site: same-site` o `cross-site` recibe `403 csrf`. Los scripts y demás clientes que no son navegador no se ven afectados, y el modo integrado queda fuera.
- **Cambios en la API**: regenerar los códigos de recuperación del 2FA es `POST /api/me/2fa/recovery` (antes era un GET, #346). Desactivar o regenerar el 2FA pide el segundo factor (#379). `PUT /api/channels/webhook` sin `url` conserva el webhook actual y `""` lo borra (#502). Dos importaciones de copia a la vez reciben `409 import_in_progress` (#501).

**Novedades**

- Actualización automática semanal con comprobación de arranque, vuelta atrás e interruptor en Ajustes (#436).
- Contadores de errores de lectura, escritura y checksum por dispositivo en la topología del pool (#257).
- Alertas por errores de disco que están ocurriendo ahora, no por el total acumulado (#275), y por tareas programadas o réplicas que fallan (#473).
- Las alertas de eventos ZFS se pueden desactivar en tres grupos (#455).
- La réplica poda sus snapshots `ezrepl-*` en el destino según la retención (#475).
- Temas de foro de Telegram con un `message_thread_id` opcional (#211).
- Intervalo de lectura de temperatura de discos configurable (#331).
- Registro de cambios dentro de la app con demos en vivo, y un acceso a la web en Acerca de (#439).

**Alertas y notificaciones**

- Un pool FAULTED no generaba ninguna alerta (#224), y el colector de eventos de ZFS tampoco (#262, #327, #357, #359, #367).
- Una alerta que empeora (#366), o que se resuelve y vuelve (#399), se notifica otra vez. Lo mismo con los eventos de scrub o resilver repetidos y con un vdev que vuelve a fallar (#457). Una alerta activa ya no se cae del final de la lista (#247).
- Los reintentos del webhook hacen lo que dicen (#233) y la URL ya no acaba en la DLQ ni en el journal (#394). Tampoco se sirve a quien no es admin (#342).
- El correo llega a todos los destinatarios (#323), el texto plano usa `text/template` (#350), SMTP `tls` es TLS implícito y `starttls` es obligatorio (#425), y el cambio de mailer no tiene carreras (#363).
- El JSON de ntfy va a la URL raíz y syslog se envía como notice (#423). Web Push ya no sigue redirecciones (#372) y usa un Topic estable (#427).

**Pools, discos y lecturas**

- Las temperaturas ya no se atribuyen al disco equivocado (#249, #272), y la temperatura en vivo llega a los vdevs by-id y con partición (#498).
- Fecha real del último scrub (#253), progreso del scan según la versión de ZFS y scrubs en pausa (#277), conteos de errores abreviados del scrub (#459), resilver terminado en el estado de texto (#461) y, por fin, el estado de TRIM visible (#283).
- Vdevs clasificados por tipo y clase (#221), vdevs auxiliares bien leídos (#261), la expansión de RAID-Z añade el disco por su ruta by-id (#471) y la comprobación de "el disco nuevo no es más pequeño" funciona (#282).
- SMART: los registros se leen con las claves que emite `smartctl` (#264), el aumento de CRC se atribuye al disco correcto (#251) y una lectura fallida ya no convierte el CRC histórico en errores nuevos (#465).
- Los discos montados, btrfs incluido, ya no se ofrecen como libres ni se pueden apagar (#285, #377, #392). Crear un pool ya no ofrece discos en uso (#487).
- Tasa de aciertos del ARC del intervalo de muestreo (#337), se conserva el último rendimiento si falla `zpool iostat` (#467) y las funciones del kernel se miran según la versión del módulo cargado (#469).

**Snapshots, réplicas y tareas programadas**

- La retención de snapshots es por tarea y está acotada (#226, #396), y la poda solo borra los snapshots que creó el programador (#238).
- Réplicas: snapshots y bookmarks con identidad de tarea (#228), la llave SSH se regenera en vez de fallar para siempre (#245, #387), `force_full` solo destruye el destino si de verdad ha divergido (#407) y un destino que falta se recrea en lugar de atascarse (#409).
- Una sola ejecución por tarea a la vez (#352), y una tarea que coincide con la misma operación en curso se salta en vez de fallar (#477).
- cron: editar una programación ya no deja una copia ejecutable en `/etc/cron.d` (#291, #431), las migraciones conservan la programación, el shell y las barras invertidas (#293, #297, #302, #412) y se rechazan las programaciones que cron no acepta (#306).
- Temporizadores de systemd: el calendario se lee de la propiedad correcta (#266) y las marcas de tiempo llevan zona horaria (#287).
- Rutas de `zfs diff` (#280), y el snapshot del dataset raíz ya no es siempre recursivo (#483).

**Seguridad**

- Los comandos solo se elevan si el sudoers lo permite (#236), y el helper de root rechaza rutas fuera de `/etc/cron.d` y caracteres de control (#300, #381).
- El límite de intentos de inicio de sesión ya no se puede esquivar (#340, #344, #351). Cambiar la propia contraseña tiene límite y queda auditado (#383), y los códigos de recuperación funcionan en el paso de 2FA (#414).
- Cambiar la clave de un dataset cifrado comprueba antes la frase actual (#418).
- El registro de actividad recoge API keys, canales, actualizaciones y 2FA (#370).

**Robustez**

- Los tiempos máximos de los comandos se cumplen, también con sudo (#243, #420, #335).
- Copias de seguridad: se rechazan las importaciones con las que EasyZFS no arrancaría (#385), systemd reinicia tras importar (#313), dos importaciones a la vez ya no pueden instalar una base sin verificar (#501) y una segunda copia en el mismo segundo ya no borra la primera (#405).
- Actualizaciones: la vuelta atrás existe de verdad (#230), una actualización fallida retira `.pending-apply` (#416) y el asistente sigue una actualización que ya estaba en marcha (#452).
- Ajustes rechaza los valores fuera de rango (#319), y los guardados de canales y ajustes ya no se pisan entre sí (#502).
- Series y mantenimiento: no se purgan los datos en bruto si falla el resumen diario (#355), y el límite entre datos en bruto y diarios sale de los propios datos (#325, #218).

**Interfaz web**

- Vistas, modales, Ajustes y el panel muestran los errores de carga con Reintentar en lugar de quedarse en blanco o con el spinner para siempre (#441, #445, #479, #481, #489).
- Los guardados rechazados en Ajustes y en las preferencias push se deshacen (#494, #496), una cuota mal escrita al crear un dataset se rechaza (#485) y el panel de 2FA ya no dice que está desactivado cuando falla la consulta (#492).
- Solo un 401 `unauthorized` cierra la sesión (#447), y las vistas se recargan tras reconectar el SSE (#450).
- El inicio de sesión distingue el límite de intentos de un paso de 2FA caducado (#443), y Datasets muestra los errores al montar, desmontar y promover (#438).

### v2.9.37

- **Se rechazan los códigos TOTP repetidos al iniciar sesión y al activar 2FA (#199, CWE-294)**: un código TOTP se podía reproducir dentro de su ventana de validez de 30 s porque nada llevaba cuenta de qué códigos ya se habían aceptado. Cada cuenta recuerda ahora el último código consumido y lo rechaza hasta que cambia el paso de tiempo.
- **Abrir el panel de 2FA ya no invalida los recovery codes existentes (#207)**: el panel repetía la consulta de estado cada vez que se mostraba, y esa llamada regeneraba los recovery codes como efecto secundario, a diferencia del botón explícito "Regenerar", que sí pide confirmación. Consultar el estado de 2FA ya no toca los códigos.
- **Replicación: una ejecución fallida ya no deja un snapshot huérfano (#196)**: cuando una replicación fallaba después de tomar su snapshot, el snapshot temporal `ezrepl-*` del origen se quedaba para siempre. Ahora se limpia siempre que la ejecución no termina.
- **Un pool recreado con el mismo nombre ya no hereda estado obsoleto (#197)**: autotrim, compressratio y el estado de TRIM podían mostrar brevemente los valores del pool destruido al que sustituían, porque se indexaban solo por nombre. Ahora se indexan también por GUID del pool, así que uno nuevo empieza limpio.
- **Un pool perdido solo se ofrece para importar cuando `zpool import` lo encuentra de verdad (#195, gracias @MacRimi)**: un pool podía aparecer como importable en la tabla de exportados incluso después de haberse destruido fuera de EasyZFS. La lista de importación ahora contrasta con `zpool import` antes de ofrecer un pool.
- **Autotrim, checkpoint, ratio de compresión y estado de TRIM del pool ya no caen a cero entre lecturas (#194)**: estos valores tienen TTL y ahora se conservan por pool entre pasadas del colector; la detección de checkpoint también pasa a leer `checkpoint_stats.state` de `zpool status`, fiable desde OpenZFS 2.3, en vez de la propiedad `checkpoint`, que es un tamaño, no un flag.
- **Arreglada una race de datos en el flag de ejecución del subsistema de backups (#201)**: un bool simple leído y escrito desde goroutines distintas sin sincronización podía anunciar un backup como terminado mientras seguía en marcha, o al revés. Ahora va protegido por un mutex.
- **`Check()` ya no rompe el guard de concurrencia de Apply/Rollback (#203)**: la comprobación de salud reseteaba el flag de "actualización en curso" a mitad de camino, así que una actualización aplicada mientras se ejecutaba una comprobación podía perder su propia protección contra un segundo apply o un rollback concurrente.
- **`RollupSeriesToDaily` ya no duplica contadores si el proceso muere a mitad del rollup (#205)**: el rollup diario insertaba la fila nueva y solo después borraba las filas origen; una caída entre los dos pasos dejaba contadas tanto las filas en bruto como el rollup. La operación ahora es atómica.

### v2.9.36

- **Las listas muestran un pool, dataset o snapshot nuevo en cuanto termina la acción (#193)**: crear, importar, borrar o cambiar un pool, dataset, propiedad o snapshot ahora espera a que el colector refresque la caché antes de responder (como máximo 10 s), así que la vista en la que estás enseña el cambio sin cambiar de página ni recargar. Los jobs programados de snapshot, scrub y trim y las replicaciones también refrescan antes de avisar de que terminaron, la vista de Datasets recarga tras montar, desmontar y promover, y la lectura de `zpool history` pasa a su propia goroutine para que un historial grande no retrase una acción.
- **Los menús del instalador ya no se salen del cuadro (#192)**: whiptail abría todos los menús a 72 columnas y el de privilegios necesita unas 78. El ancho ahora se ajusta a la opción más larga, con tope en el tamaño del terminal y nunca por debajo de 72.
- **Un pool presente en `zpool list` no se anuncia como perdido (#190)**: cuando no se puede actualizar `known_pools.last_seen_at` (base de datos en solo lectura), la última lista de `zpool list` basta para que un pool importado no salga en el aviso de perdidos. En modo no-root el instalador devuelve `app.db` y `backups/` existentes al usuario del servicio, así que una primera ejecución como root ya no rompe el servicio. En móviles, el badge de estado del disco se oculta solo en vdevs ONLINE; uno con fallo conserva el badge y sus botones pasan a una segunda línea.
- **Dependencias**: vite actualizado a 8.4.4 en /web (#191).

### v2.9.35

- **EasyZFS ya puede correr como plugin integrado de ProxMenux (#188)**: instalado por el Catálogo en modo integrado, el Monitor sirve la app bajo una ruta base (`/plugins/easyzfs/`) y esta escucha solo en la dirección local que le pasa (`PROXMENUX_LISTEN`), así que cada página, recurso, llamada a la API y stream SSE viven bajo esa ruta. También confía en las cabeceras firmadas `X-ProxMenux-*` en vez de su propio login, mapeando `admin`, `user` y un nuevo rol `viewer` de solo lectura (las mutaciones responden 403). La instalación independiente no cambia, y el instalador conserva `PROXMENUX_BASE_PATH`, `PROXMENUX_LISTEN` y `PROXMENUX_PLUGIN_SECRET` la próxima vez que se ejecuta.

### v2.9.34

- **La interfaz sigue el tema y el idioma de la página que la embebe (#181)**: cuando la interfaz corre dentro de otro panel, la primera carga trae `?proxmenux_theme=light|dark&proxmenux_lang=<código>` y los cambios posteriores llegan por `postMessage`. Ambos se aplican al modo de tema `system` y al idioma `auto`, así la pestaña coincide con la página que la rodea. Una elección explícita hecha dentro de EasyZFS sigue mandando, no se guarda nada y una instalación directa se comporta igual que antes.
- **El embebido vuelve a estar restringido (#183)**: definir `EASYZFS_EMBED_ORIGIN` retiraba `X-Frame-Options` y añadía `frame-ancestors` sin el separador, así que la directiva no existía y cualquier página podía embeber la interfaz. Ahora es una directiva real y el navegador rechaza un origen que no esté en la lista.
- **El instalador ya no pide cabeceras del kernel cuando el kernel ya trae ZFS (#186)**: que `zpool version` responda basta para saltar el paso de DKMS, que en Proxmox significaba un `apt-get` que fallaba en PVE 9 y, donde el paquete resuelve, unos 105 MB de cabeceras por cada kernel nuevo. Los kernels sin ZFS siguen pidiendo las cabeceras como antes.

### v2.9.33

- **Las instalaciones nuevas vuelven a llegar al final (#176)**: el instalador descarga `deploy/easyzfs-hostns` en el paso de helpers privilegiados, pero el fichero nunca llegó a entrar en el repo: un patrón del `.gitignore` pensado para binarios (`easyzfs-*`) lo ignoraba en silencio, así que `curl | bash` se paraba ahí con un 404. El helper ya está en el repositorio, el ignore queda anclado a la raíz y un test cubre su lista blanca de comandos y la llamada a `nsenter`.
- **Endpoint público de versión (#168)**: `GET /api/public/version` responde sin sesión y devuelve solo `{"name","version"}`, de modo que otra herramienta puede mostrar qué versión está instalada mientras EasyZFS se sigue actualizando solo. `/api/version` continúa pidiendo sesión, porque también informa de rutas, carga y memoria.
- **Las preguntas de sí/no se portan bien con whiptail (#178)**: `--defaultyes` no es una opción de whiptail, así que en un host con TTY la pregunta salía con "opción desconocida" y se respondía "no" sin mostrarse, lo que desactivaba en silencio el auto-update semanal en una instalación nueva. Y cuando el defecto era "no", Enter respondía "sí", suficiente para arrancar EasyZFS en modo demo sin querer.
- **El auto-update semanal conserva la elección del host (#169)**: reinstalar ya no vuelve a activar el timer cuando el usuario había dicho que no. Una instalación nueva sigue preguntando, y `--auto-update` o `--no-auto-update` siguen mandando.
- **Reinstalar conserva las variables opcionales del fichero de entorno (#173)**: `COOKIE_SECURE`, `RETENTION_DAYS`, `EASYZFS_MCP_ENABLED`, `EASYZFS_EMBED_ORIGIN` y los intervalos del colector sobreviven, y el instalador dice cuántas ha conservado. Solo reescribe las que gestiona él.
- **La interfaz web se puede embeber desde un origen configurado (#172)**: pon `EASYZFS_EMBED_ORIGIN` en `/etc/easyzfs/env` con uno o varios orígenes y las respuestas llevan `frame-ancestors` para ellos sin `X-Frame-Options`. El valor por defecto sigue siendo `DENY`. Un límite: la cookie de sesión es `SameSite=Lax`, así que la sesión solo se mantiene si la página que embebe está en el mismo sitio.
- **El instalador ya no termina con código 64 tras instalar bien (#170)**: en hosts cuyo `hostname` no tiene la opción `-I`, como Arch, el resumen fallaba con `set -euo pipefail`. Ahora cae a `127.0.0.1` y sale con 0.

Gracias a @MacRimi, que encontró todo esto preparando EasyZFS como primer plugin de ProxMenux.

### v2.9.32

- **Los datasets creados desde la UI quedan montados en el host (#166)**: el servicio corre en su propio namespace de montaje (`ProtectSystem=full`, `ProtectHome`, `PrivateTmp`), así que `zfs create` montaba el dataset nuevo solo dentro y el host lo veía `mounted=no` con el directorio vacío. `zfs` y `zpool` pasan ahora por `deploy/easyzfs-hostns`, un helper que solo acepta esos dos comandos y los ejecuta en el namespace del host. `EASYZFS_HOSTNS=0` lo desactiva.
- **Datasets preparados para compartir (#166)**: nueva opción al crear un dataset que activa `acltype=posixacl` y `xattr=sa`, de modo que Samba, NFS o un contenedor que comparte una carpeta ya no falla con `Operation not supported` ni necesita `chmod 777`.
- **Umbrales de temperatura por tipo de disco (#166)**: cada disco se clasifica como HDD, SSD o NVMe y cada clase tiene su umbral de aviso y crítico (por defecto 60/65, 70/75 y 80/85 °C, editables en Ajustes). Un NVMe en pleno scrub ya no avisa mientras un HDD caliente deja de quedarse callado.
- **Auto-update semanal opcional (#166)**: `--no-auto-update` no instala el timer y retira los restos de una instalación anterior, necesario cuando otra herramienta lanza el instalador. Sin flags, el instalador pregunta.
- **El fallback de idioma va a inglés (#166)**: cualquier idioma del navegador que no sea español recibe la interfaz en inglés en lugar de español.
- **Arreglos del instalador**: la vía `curl | bash` descarga los helpers root y el script de actualización en vez de asumir un repo clonado, `--uninstall` retira las units de auto-update y `/opt/easyzfs`, `relatime` se aplica con su propia propiedad y `confirm` deja de devolver el valor por defecto invertido con `--yes`.

### v2.9.31

- **Las builds de desarrollo y preview ya no dicen estar al día (#155)**: cualquier versión prerelease (o build dev) muestra un aviso ámbar con enlace a la última release en lugar del estado verde de actualizado. Nunca se ofrece instalar una release anterior a la build actual. Nuevo target `make preview` que etiqueta los binarios preview como prerelease del siguiente parche (`2.9.31-alpha.<sha>`), para que las previews dejen de quedar por encima de todas las releases.
- **Las notas del asistente ganan título y enlace (#158)**: la caja de notas tiene ahora título y enlace "Ver en GitHub", además de las etiquetas Actual/Disponible traducidas.
- **Seguridad**: vite actualizado a 8.3.6 en /web, cerrando seis alertas de dependabot (#160).


### v2.9.30

- **La lista de usuarios se refresca tras las mutaciones (#98)**: crear o borrar un usuario en Ajustes actualiza la lista al instante; antes se quedaba congelada hasta salir de la vista.
- **Pull-to-refresh guardado dentro de diálogos (#64)**: hacer scroll o tirar dentro de un modal en móvil ya no recarga toda la app; el pull-to-refresh sigue funcionando en la página.
- **Pulido de movimiento en la landing (#154)**: transiciones de hover/pulsación, lightbox animado y feedback del icono de tema en el sitio público (cosmético; no forma parte del binario).

### v2.9.29

- **Apagado de discos de pool desde la interfaz (#113)**: todas las filas de disco tienen su botón de apagado. Para un disco que pertenece a un pool, un modal exige escribir el nombre del dispositivo para confirmar (el pool pasa a DEGRADED mientras el disco está apagado), lo que permite sustituciones en caliente sin shell.
- **Errores CRC en el modal de detalle de disco (#112)**: los errores CRC recientes y estables se muestran como línea destacada en el detalle, en lugar de la columna de salud.
- **Identificar fuera de la fila (#114)**: la acción de identificar vive ahora en el modal de detalle y en el diálogo de replace, donde es útil de verdad.
- **Discos en móvil sin scroll horizontal (#117)**: las acciones se colapsan a iconos y la rejilla de información apila tamaño/temperatura en pantallas estrechas.
- **Las operaciones largas conservan su salida (#151)**: rewrite y replicación ya no pierden las últimas líneas de salida cuando el proceso termina rápido.
- **Demo**: las visitas se registran con GoatCounter inyectado en runtime, solo en la instancia pública de demo (#152).
- **Seguridad**: source-map-js actualizado a 1.2.2 en /web (#149).

### v2.9.28

- **Renovación visual de la interfaz (#148)**: Archivo sustituye a Space Grotesk como fuente de la UI (JetBrains Mono sigue para los datos), el panel pasa a una rejilla compacta de 12 columnas (KPIs, salud de discos y rendimiento lado a lado, pools en paralelo, alertas, temperaturas y registro de eventos en una fila) y las tarjetas de pool estrenan una gráfica de ocupación de 30 días con valor actual, delta y rango. Los badges y las alertas usan iconos de trazo con estilo de contorno, y Classic pasa a ser el tema por defecto en instalaciones nuevas (el acento por defecto de Modern ahora es acero en lugar de violeta). Las preferencias de tema existentes se conservan. Contribución de @gerard-domatix.
- **Corregido**: el punto del banner de demo conserva su animación de latido tras la limpieza de badges (follow-up de #148).
- **Docs**: añadida política de seguridad (SECURITY.md).

### v2.9.27

- **Asistente de actualización ajustado (#144).** El asistente ya no ocupa casi toda la pantalla: unos 800x600 en escritorio con las notas haciendo scroll dentro, y la página de fondo ahora se ve claramente difuminada, no solo oscurecida.

### v2.9.26

- **Asistente de actualización más grande (#142).** El asistente de actualización ahora ocupa casi toda la ventana en escritorio, con las notas de la release formateadas (cabeceras en negrita, viñetas) en un área con scroll que crece y las acciones ancladas abajo. En móvil se mantiene la hoja inferior.

### v2.9.25

- **Actualización de dependencias del frontend (#140)**: revisión rutinaria del stack (React 19.3, Vite 8.3.2, @vitejs/plugin-react 6.1.1, autoprefixer 10.6.1, postcss 8.5.28). Solo versiones menores, sin cambios de código ni funcionalidad; el build y la suite de tests siguen en verde y sin vulnerabilidades conocidas.

### v2.9.24

- **Importar un pool existente desde la web (#138)**: la vista *Pools* ahora tiene una acción "Importar pool existente" que lista los pools importables (`zpool import`), permite elegir uno y exige escribir su nombre para confirmar. El banner del Panel "pool conocido sin importar" añade también un botón *Importar* por pool ausente, de forma que un pool que no se auto-importa (por ejemplo tras un corte de luz) se puede recuperar desde la interfaz sin consola. Solo administradores; los errores de `zpool import` se muestran al usuario.
- **Avisar cuando un pool conocido deja de estar importado (#136)**: los pools que el colector ya ha visto se recuerdan y, si uno desaparece de `zpool list` durante más de `EASYZFS_POOL_MISSING_AFTER` (300 s por defecto), se lanza una alerta crítica `pool_missing` y aparece un banner persistente en el Panel. Una instalación nueva nunca alerta de un pool que no ha visto, y las detecciones repetidas se deduplican. Solo lectura: EasyZFS nunca importa un pool por su cuenta.

### v2.9.23

- **Canal de alertas por Telegram (#134)**: las alertas ya pueden llegar a un chat de Telegram mediante la Bot API (`sendMessage`), configurado con un bot token y un chat id. Usa el mismo circuito de alertas que los demás canales (por evento, plantillas ES/EN, prefijo por severidad).
- **Los canales de alerta se configuran desde la interfaz (#134)**: Telegram, ntfy, Gotify, syslog, email SMTP y el webhook saliente se configuran desde *Ajustes → Canales de alerta*, con estado por canal, formulario en línea y botón de prueba, y los cambios se aplican sin reiniciar el servicio. La configuración se guarda en la base de datos; las variables de entorno anteriores (`TELEGRAM_BOT_TOKEN`, `TELEGRAM_CHAT_ID`, `NTFY_URL`, `GOTIFY_URL`, `SYSLOG_HOST`, `SMTP_*`, `WEBHOOK_SECRET`) solo siembran la primera ejecución. Los secretos (bot token, topic de ntfy, contraseña SMTP) son de solo escritura y nunca los devuelve la API.
- **Entrega de ntfy/Gotify/Telegram endurecida**: los errores de red ya no filtran el topic ni el bot token en los registros, solo se reintentan los fallos transitorios (429/5xx/red; los 4xx son permanentes) y los mensajes largos se truncan por límite de runas.
- **Nuevos endpoints**: `GET /api/channels`, `PUT`/`DELETE /api/channels/{name}` y `POST /api/channels/{name}/test` (admin). El webhook no tiene botón de prueba porque su entrega es asíncrona (cola con reintentos y tabla de descartes).

### v2.9.22

- **Nuevo sistema de temas con cuatro skins (#130)**: la interfaz incorpora cuatro looks distintos, conmutables desde *Ajustes → Apariencia*, manteniendo el clásico intacto para los usuarios actuales.
  - **Clásico** - el look de siempre (claro/oscuro/sistema; es el default para usuarios existentes).
  - **Moderno** - el default en instalaciones nuevas (oscuro o claro según tu SO): acento violeta, tarjetas sin borde con elevación suave, navegación activa en píldora y un halo radial sutil.
  - **Fósforo** - estética CRT/terminal: JetBrains Mono en todo, radio 0, scanlines y rejilla de fondo, tarjetas con esquinas HUD, medidores segmentados y botones/badges cuadrados en mayúsculas, con identidad verde fósforo.
  - **Brutalista** - papel crema con bordes negros de 2 px, sombras duras desplazadas, botón primario amarillo señal, títulos subrayados "marcador" y navegación activa negra con texto amarillo.
- **Tema y modo ahora van separados**: eliges una familia (*Clásico / Moderno / Fósforo / Brutalista*) y, para Clásico y Moderno, un modo (*Sistema / Claro / Oscuro*). Cada familia ofrece su propia paleta de acentos (con su acento default preseleccionado) y el picker funciona en todos los temas, mientras los colores de estado siguen siendo semánticos. Densidad y reducción de animaciones se conservan bajo cada skin.
- **Tipografía algo más grande** en el Dashboard y las secciones tipo Disk health, y el banner de rebuild ahora usa acento azul (info) en el tema Moderno.

### v2.9.21

- **Reduce la recolección de ZFS cuando la UI está cerrada (#126)**: la web UI mantiene un stream SSE abierto contra `/api/events`, así que `ZpoolCollector` usa el número de suscriptores del hub como señal de presencia. Con la UI abierta ejecuta una recolección completa cada `EASYZFS_ZPOOL_INTERVAL` (10 s por defecto). Con la UI cerrada pasa a un heartbeat ligero de salud/alertas cada `EASYZFS_ZPOOL_ALERT_INTERVAL` (60 s por defecto) y solo hace una recolección completa cada `EASYZFS_ZPOOL_IDLE_INTERVAL` (300 s por defecto). Las alertas en segundo plano (DEGRADED, scrub, capacidad) siguen evaluándose al menos cada minuto, y las series de capacidad siguen persistiendo cada 10 minutos, mientras que los nodos en reposo emiten muchísimos menos comandos `zpool`/`zfs`.

### v2.9.20

- **Reduce el volumen de logs sudo/journald de los colectores periódicos (#124)**: el servicio de EasyZFS generaba decenas de miles de entradas sudo al día porque cada comando `zpool`/`zfs` que ejecutaban los colectores se logueaba en `sudo` como comando permitido. Se añade `Defaults:easyzfs !pam_session, !log_allowed` al sudoers para que los comandos permitidos no se logueen; los intentos fallidos siguen registrándose. Se complementa con cachés TTL en `ZpoolCollector` para propiedades estables del pool (`autotrim`, `checkpoint`, `compressratio`) y para `zpool status -t`, y una nueva variable de entorno `EASYZFS_ZPOOL_INTERVAL` (60 s por defecto) para controlar el intervalo del colector. Validado en nodos reales de Proxmox: `journalctl -g 'easyzfs :'` pasa de miles de entradas al día a casi cero mientras el estado de pools, datasets y snapshots sigue actualizándose.

### v2.9.19

- **Fix del instalador: error de variable no definida resuelto**: el script de instalación ya no falla con el error "existing_webhook: unbound variable" durante la configuración. El WEBHOOK_SECRET ahora se lee correctamente del archivo env.
- **Asistente de actualización en vivo con progreso en streaming (#115)**: aplicar una actualización ahora abre un asistente en vez de una fila de polling. Empieza con un paso de confirmación (versión actual, notas de release cuando la release las aporta, las comprobaciones de readiness que fallen y un aviso explícito de caída del servicio), luego muestra las etapas reales según ocurren (descargando, instalando, reiniciando) con una barra de progreso alimentada en vivo por un stream del servidor (`GET /api/update/stream`), y por último espera a que el servicio vuelva y recarga la app. El progreso lo empuja el servidor en lugar de sondeárselo, y las comprobaciones de `GET /api/update/plan` siguen bloqueando el botón Aplicar cuando algo falla.
- **La comprobación de disponibilidad se cachea en el servidor (sin rate-limit de GitHub)**: `GET /api/update/status` ahora devuelve un resultado en caché en lugar de llamar a GitHub en cada petición. El updater comprueba una vez al arrancar y cada 24 horas, y el botón "Comprobar actualizaciones" fuerza una comprobación con `POST /api/update/check`. Así no se agota el límite sin autenticar de la API de GitHub (60 peticiones/hora por IP) en una IP compartida. El ribbon de actualización de la interfaz también lee ese estado del servidor, de modo que el navegador ya no consulta GitHub. Opcionalmente, un `GITHUB_TOKEN` en el entorno eleva aún más el límite.

### v2.9.18

- **Identificar un disco físico haciendo parpadear el LED de actividad de su bahía (#81)**: una acción "Identificar" ejecuta una ráfaga de I/O de solo lectura contra el disco (`dd` a /dev/null, unos 8-9 segundos), lo que hace parpadear el LED de actividad de la bahía y deja claro qué ranura ocupa el dispositivo antes de extraerlo, por ejemplo justo antes de un replace. Funciona en hardware sin LED de localización controlable por software (sin encierro SES/SGPIO), no requiere confirmación y es segura también para miembros de pool (es una lectura directa). Disponible en cada fila de discos, en el modal de detalle SMART y en el diálogo de replace, junto al disco que se va a sustituir. La lista sudoers restringida ganó una regla `dd` de un solo uso.
- **Eliminada la recomendación de "CRC histórico"; el historial de CRC queda solo en la burbuja info de SMART (#110)**: el motor de recomendaciones ya no emite la recomendación `crc_history` (un contador de CRC UDMA estable de por vida no aporta señal accionable; el caso accionable de crecimiento ya lo cubre `check_cable`). El recuento histórico de CRC sigue visible dentro de la burbuja info de SMART de cada disco, y la burbuja info recibió un pulido visual (orientación, título y punto, flecha).

### v2.9.17

- **Crear un pool con la alineación elegida (ashift) (#105)**: `POST /api/pools` acepta un `ashift` opcional (9-16; 0 u omitido = automático) y pasa `-o ashift=N` a `zpool create`. El asistente de crear pool lo expone como selector (Auto, 12 para discos 4K, 13 para NVMe 8K, 9 para sectores 512B). La alineación es inmutable tras crear el pool, así que elegirla al crearlo evita que el pool herede en silencio un tamaño de sector mal detectado.
- **Crear datasets eligiendo el registro de acceso (#106)**: `POST /api/datasets` acepta un `atime` opcional (`on`/`off`/`relatime`) y pasa `-o atime=` cuando se indica. El formulario de nuevo dataset usa `relatime` por defecto (la recomendación de OpenZFS), minimizando escrituras sin perder compatibilidad.
- **Pools y vdevs creados con rutas `/dev/disk/by-id` estables (#107)**: crear pool y añadir vdev resuelve cada disco a su ruta estable `/dev/disk/by-id/<id>` cuando existe (nombre base como fallback), igual que el flujo de replace (#65), y evita pools que dependen de letras `sdX` inestables entre reinicios. El cruce disco-pool y la unión de temperaturas ahora también casan por ByID, lo que arregla además la misma laguna en los replaces por by-id.
### v2.9.16

- **La actualización desde la app detecta units de reinicio ausentes (#66)**: `GET /api/update/status` ahora devuelve `restartConfigured`, y `GET /api/update/plan` incluye la comprobación `restart_ready`. Si el host se desplegó antes de que existieran las units systemd de auto-update, la UI deshabilita el botón Actualizar y muestra un aviso claro en vez de descargar el binario nuevo en silencio y quedarse bloqueada.
### v2.9.15

- **Toasts en todas las acciones mutantes restantes (#97)**: checkpoint/export/scrub/acciones vdev de pools, crear/editar/renombrar/cifrar/rewrite de datasets, crear/editar/ejecutar/cancelar tareas, jobs de replicación, crear/borrar usuarios, cambios de contraseña, backups, claves API, tests SMART y apagado de discos, y guardados de ajustes muestran ahora un toast de éxito o de error. Los interruptores solo muestran error; el propio control es el feedback de éxito.
- **Aceptar la ruta completa en la confirmación de borrar/rollback de snapshots (#99)**: los modales de confirmación muestran la ruta completa `dataset@snapshot`, así que copiar esa ruta en el campo de confirmación activa el botón en vez de dejarlo deshabilitado. El nombre corto (tras la `@`) sigue funcionando.
- **Error claro y refresco de caché cuando un snapshot ya no existe (#100)**: si un proceso externo (por ejemplo, una poda automática de snapshots) elimina un snapshot entre la actualización de la caché de la UI y el click de borrar/rollback, ZFS devuelve el críptico mensaje en inglés "could not find any snapshots to destroy". La UI ahora muestra "El snapshot no existe; refresca la lista" y refresca la caché de snapshots inmediatamente tras cualquier mutación, incluidos los borrados fallidos, para que las entradas obsoletas desaparezcan enseguida.

### v2.9.14

- **Avisos toast al completar acciones (#94)**: las acciones que modifican datos ahora se confirman con un pequeño aviso abajo a la derecha, por encima de cualquier modal abierto. Crear/borrar snapshots y datasets y el rollback muestran un aviso de éxito, y los fallos aparecen como aviso de error aunque ya hayas cambiado de vista. Cierre automático a los pocos segundos (los errores duran más), cierre manual, anuncio a lectores de pantalla y respeto del movimiento reducido. Sin dependencias nuevas. Portado del fork comunitario coruhoorhan/easyzfs-truenas (AGPL-3.0), gracias coruhoorhan.
- **Fix: las acciones destructivas no pasaban la confirmación (#95)**: borrar un snapshot, hacer rollback y borrar una tarea desde la UI siempre fallaban contra un backend real con 400 confirm_required, porque la UI mandaba el nombre corto (o el id del job) y el backend exige la ruta completa del snapshot (o el target del job). El mock de la demo aceptaba los valores cortos y escondía el bug. La UI ahora envía el valor que el backend espera.

### v2.9.13

- **Tendencias de capacidad a largo plazo (#85)**: nueva vista Tendencias en la navegación con selector de fuente (uso de pools en %, temperatura de discos), botones de rango de 7 días a 5 años y gráfica de área SVG sin dependencias. Las muestras crudas se agregan en resúmenes diarios (media/mín/máx por fuente y día) antes de salir de la retención, así los rangos largos siguen siendo rápidos sin guardar todo el detalle.
- **Canales de alerta ntfy, Gotify y syslog (#86)**: además de Web Push, email y webhook, las alertas pueden llegar a ntfy, Gotify y un syslog local. Cada canal es opcional e inerte salvo que se configure por entorno (`NTFY_URL`, `GOTIFY_URL`, `SYSLOG_HOST`…), siguiendo el mismo patrón que SMTP.
- **API keys de solo lectura (#87)**: los administradores pueden generar claves revocables para integraciones externas (monitorización, scripts) desde Ajustes. La clave se muestra una sola vez al crearla y se guarda con hash; autentica con `Authorization: Bearer ez_…` y solo puede leer (GET/HEAD), nunca mutar. Cualquier admin puede revocar una clave en cualquier momento.
- **Landing: detección SMART profunda (#88)**: la landing y la tabla comparativa destacan ahora que EasyZFS marca los discos desde contadores de sector (reasignados, pendientes, incorregibles) y el historial de errores CRC, no solo el autodiagnóstico del propio disco.

### v2.9.12

- **Verificación en dos pasos TOTP opcional (#84)**: cualquier cuenta puede activar el 2FA desde Ajustes → Mi perfil. La activación muestra un código QR y la clave secreta para cualquier app de autenticación (Google Authenticator, Aegis, 1Password…); al confirmar con un código válido se generan 10 códigos de recuperación de un solo uso (almacenados con hash, nunca en claro). Con el 2FA activo, el login pasa a ser de dos pasos: primero la contraseña y luego un código de 6 dígitos (o un código de recuperación). Los administradores pueden resetear el 2FA de otro usuario desde la gestión de usuarios, y el límite de intentos de login también aplica al segundo factor.

### v2.9.11

- **Demo pública en inglés por defecto (#73)**: la demo alojada resuelve ahora el idioma automático a inglés antes del primer render, así los visitantes ven la interfaz en inglés sea cual sea el idioma de su navegador. La elección explícita de idioma y las instalaciones normales mantienen su comportamiento.
- **Corregida una alerta de la demo que daba mal consejo ZFS (#74)**: el panel de la demo mostraba una alerta de ejemplo que decía que un 12% de fragmentación es alto y sugería un scrub. Un 12% de fragmentación del espacio libre es sano, y los scrubs verifican checksums sin reescribir datos, así que nunca reducen la fragmentación. La alerta pasa a ser el mensaje crítico "Pool tank DEGRADED" que la app emite de verdad, coherente con el estado real del pool de la demo.
- **CTA del hero de la landing renombrado (#75)**: el botón principal pasa de "Instalar en tu NAS" a "Instalar EasyZFS" en ambos idiomas, ya que la app funciona en cualquier host Linux.
- **Icono de idioma en Ajustes (#76)**: el selector de idioma de Ajustes lleva ahora el icono "languages" de lucide; sustituye al icono genérico de monitor en el disparador móvil y aparece junto al select en escritorio.

### v2.9.10

- **Sustitución de discos segura con rutas by-id estables (#65)**: el disco destino de un replace se resuelve ahora a su ruta estable `/dev/disk/by-id/` siempre que exista, ya que las letras sdX del kernel pueden cambiar entre arranques o movimientos de bahía. El diálogo de sustitución muestra un resumen de origen y destino con modelo y número de serie de ambos discos más la ruta estable que se usará, y avisa con fuerza cuando el origen elegido es un miembro ONLINE y sano, porque sustituirlo dispara un resiliver innecesario. Las guardas del servidor (mismo disco, disco ya presente en un pool, destino más pequeño) comparan el dispositivo resuelto y detectan también formas mezcladas base/by-id.


### v2.9.9

- **Transición de deslizamiento móvil entre vistas (#60)**: al cambiar de vista con la navegación inferior en móvil, el contenido se desliza en la dirección de avance (adelante/atrás) mientras la barra inferior permanece fija, mediante la View Transitions API con respaldo a la navegación normal donde no está disponible. Respeta `prefers-reduced-motion` y el ajuste de reducir animaciones.

### v2.9.8

- **Toggle binario de tema en móvil (#58)**: en pantallas de menos de 640px el control de tema del header pasa a ser un único botón sol/luna que alterna claro/oscuro, en sustitución de los tres botones con solo icono (sistema, claro, oscuro). En pantallas anchas se mantiene el selector de tres opciones con etiquetas.

### v2.9.7

- **Orientación PWA (#56, #57)**: el manifest declara `orientation: any`, así que la app rota con libertad en tablets.

### v2.9.6

- **Título de pestaña (#53)**: el título de la pestaña y el nombre de la PWA usan un guión simple en vez de una raya larga.

### v2.9.5

- **Enlaces en "Acerca de" (#50)**: los cuatro tiles enlazan ahora a su destino (GitHub, la web del proyecto, Ko-fi y el Club Cloudless) en vez de ser cajas estáticas.

### v2.9.4

- **Pull-to-refresh en móvil (#20)**: tira hacia abajo desde el top de cualquier vista para recargar la app y coger un despliegue nuevo sin cerrarla y reabrirla.

### v2.9.3

- **Página de Ajustes reconstruida (patrón Deltos, #44)**: tarjeta de perfil como barra horizontal compacta (avatar, nombre editable, email, idioma, contraseña, notificaciones), Apariencia con los tiles de tema ocupando media tarjeta más controles de acento/animaciones/densidad, barra de administración en una fila (comprobar actualizaciones, respaldos, usuarios, modo demo) y un selector de tema de 3 estados en la barra superior (sistema/claro/oscuro).
- **Pulido de Ajustes (#49)**: Datos y umbrales ahora muestran confirmación al guardar y resaltan en acento los campos modificados hasta guardar; el widget de comprobar actualizaciones ya no duplica su texto en reposo; el interruptor de demo pasa a «Activar modo demo»; y la tarjeta Acerca de sigue el diseño de Keynest (logo, descripción, tiles de enlaces bajos, versión/licencia/runtime en una línea, botones de acción).

### v2.9.2

- **Layout del shell**: contenido principal limitado a 1400px, bloque de usuario movido a la barra superior (avatar + nombre, solo avatar en móvil), botón de tema junto a la campana, pie del sidebar simplificado.

### v2.9.1

- **Updater: progreso en vivo**: la actualización desde la app ahora muestra el progreso de descarga/instalación/reinicio en tiempo real.

### v2.9.0

- **Updater: comprobaciones de preparación, historial y rollback**: el pipeline de actualización valida la preparación antes de aplicar, guarda un historial de actualizaciones y se niega a instalar un binario que no arranque. Al aplicar una actualización se guarda una copia del binario al que sustituye, así que se puede volver a la versión anterior desde Ajustes; la copia se consume al usarla.

### v2.8.7

- **Updater: comprobación semanal automática y aviso de confirmación**: comprobación semanal automática y un aviso que confirma la versión desplegada.

### v2.8.6

- **Tests SMART programados más robustos (#35)**: el scheduler ahora maneja fallos transitorios de `smartctl -t` comprobando la salida antes de declarar error (p. ej. exit code 4 = test ya en curso, que es benigno). También se saltan los discos sin soporte SMART en trabajos con target "all" como defensa en profundidad.

### v2.8.5

- **Resumen de novedades en el aviso de actualización**: cuando hay una versión nueva, el ribbon ahora muestra un resumen de lo que cambió (~600 caracteres del cuerpo de la release de GitHub) junto al número de versión y los botones de acción. La respuesta de `GET /api/update/status` también incluye `releaseNotes` y `releaseUrl`.

### v2.8.4

- **Gráficas históricas (U2)**: las tarjetas de pool ahora muestran una mini-gráfica de ocupación de los últimos 7 y 30 días bajo la barra de capacidad, y cada disco muestra una gráfica de temperatura de 24 h. Lo respalda un nuevo endpoint `GET /api/series` que lee la tabla `series` con downsampling LTTB en el servidor, para que los rangos largos se dibujen con fluidez sin enviar miles de puntos al navegador.

### v2.8.3

- **Canal de alertas por email (S5)**: las alertas ahora pueden llegar por correo, además del Web Push y el webhook saliente. El SMTP se configura con variables de entorno (`SMTP_HOST`, `SMTP_PORT`, `SMTP_USER`, `SMTP_PASS`, `SMTP_FROM`, `SMTP_ENCRYPTION`, `SMTP_TIMEOUT`, y opcional `SMTP_TEST_TO`). Los usuarios con email configurado y el tipo de alerta habilitado reciben el mensaje en su idioma (plantillas ES/EN, texto plano + HTML). El canal queda inerte hasta que el SMTP esté configurado.

### v2.8.2

- **Ayuda contextual de topologías (U4)**: una burbuja de ayuda junto al selector de topología en Crear pool y Añadir vdev explica el esquema seleccionado en lenguaje claro (mirror, raidz1, raidz2, stripe, qué tolera y cómo queda la capacidad útil). La tarjeta de pool muestra también esa explicación para su distribución.

### v2.8.1

- **Webhook saliente endurecido (issue #18)**: las alertas ahora se entregan mediante un worker con cola acotada (cap 64) en vez de lanzar una goroutine por alerta, así una ráfaga se encola en lugar de abrir N POST paralelos. Los eventos cuyos reintentos se agotan van a una nueva tabla dead-letter `webhook_events`, el payload lleva un `event_id` (el id de la alerta) para deduplicar en el receptor, y las respuestas se limitan a 64 KiB. El secreto de firma, el timeout y los reintentos se leen una vez de env al arrancar; la URL sigue en ajustes, así los cambios aplican sin reiniciar.
- **Búsqueda nueva en el store de replicación**: ahora obtiene un job por id con una consulta directa en vez de listar y filtrar (`O(1)` en vez de `O(n)`).
- **Más tests**: 7 tests de concurrencia del hub y 11 de auth (firmas, manipulación, expiración, roles y purga), todos bajo `go test -race`.
- **Pipeline de CI**: `go vet`, `go test -race`, staticcheck, comprobación de TypeScript y el build del frontend se ejecutan en cada push y PR.

### v2.8.0

- **Fix TOCTOU en replicación**: un slot atómico (`TryAcquire`/`Release`) evita la doble ejecución de jobs de replicación. Antes, un tick concurrente o un `RunNow` manual durante la ventana del snapshot podía lanzar un segundo pipeline `zfs send | zfs recv` contra el mismo destino.
- **Cancelar mata el pipeline completo**: la cancelación de replicación ahora mata el grupo de procesos entero (`Setpgid` + `Kill(-pgid)`), no solo el líder `bash`. Los hijos del pipeline (`zfs send`, `ssh`) ya no quedan huérfanos consumiendo I/O.
- **Option injection bloqueada**: los regex de pool, dataset, snapshot, dispositivo y host SSH ahora anclan a `^[a-zA-Z0-9]`. Los nombres que empiezan por `-` o `.` se rechazan, porque se interpretaban como flags de `zpool`/`zfs`/`ssh`. No explotable como inyección de shell, pero la whitelist era incorrecta.
- **Dos nuevos tests de concurrencia** en el paquete de replicación, ejecutados bajo `go test -race`.
- Auditoría externa de seguridad, 7-Ago-2026.

### v2.7.0

- **Release de auditoría de seguridad**: cabeceras de seguridad HTTP en todas
  las respuestas (`X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`,
  CSP con `default-src 'self'`, HSTS, Referrer-Policy, Permissions-Policy).
  La CSP sigue permitiendo el check de actualizaciones pasivo contra
  `api.github.com`.
- Roadmap: nueva fase P3 (auditoría de seguridad y robustez) en
  `docs/auditoria-2026-08-05-webzfs-zfdash.md`.

### v2.6.0

- **Stack actualizado**: deps Go al día (`modernc.org/sqlite` v1.56.0, `golang.org/x/crypto` v0.54.0) y toolchain del frontend (Vite 8, TypeScript 7, Tailwind 4). Sin cambios de API ni de comportamiento.

### v2.5.0

- **Detalle SMART**: clic en la fila de un disco abre su detalle SMART completo (tabla de atributos: id, valor, peor, umbral, raw, estado; historial de self-tests; log de errores), para ATA y NVMe. Los datos salen de la caché del colector, nunca `smartctl` bajo demanda.
- **Propiedades de dataset**: tabla completa de propiedades por dataset (`zfs get all`) con acciones editar y heredar. Whitelist estricta de propiedades y valores editables en el backend (`recordsize`, `atime`, `sync`, `quota`, `mountpoint`, etc.), solo las seguras y útiles: `dedup`/`encryption` quedan fuera.
- Endpoints nuevos: `GET /api/disks/{dev}/smart`, `GET /api/disks/{dev}/smart-log`, `GET /api/datasets/{name}/properties`, `PATCH /api/datasets/{name}/properties`, `POST /api/datasets/{name}/properties/{prop}/inherit`. Ver [Contrato API](docs/api-contract.md).

## Licencia

[AGPL-3.0](LICENSE)
