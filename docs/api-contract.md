# EasyZFS — Contrato API (front ↔ back)

Base: `/api`. Auth: cookie de sesión HttpOnly (`easyzfs_session`), login devuelve el usuario.
Todas las respuestas de error: `{"error":"código","message":"texto legible"}` con HTTP 4xx/5xx. `message` va en castellano. Para mostrarlo en otro idioma, el cliente se basa en `error`. La UI lo traduce en `web/src/ui/apiErrors.ts`, y `internal/httpapi/apierrors_i18n_test.go` falla si un código o una frase nueva no está allí (#222).
Acciones destructivas exigen `{"confirm":"<nombre exacto del objetivo>"}` en el body → si falta o no coincide: 400 `confirm_required`.

**Modo demo**: es una sesión mock 100% en cliente (botón "Entrar en modo demo" en el login, sin llamada al backend). Las credenciales reales autenticadas muestran SIEMPRE datos reales: no existe fallback a mock. Opcionalmente, el backend acepta `DEMO=1` para desplegar una instancia pública de demostración completa (colectores mock + mutaciones 403 `{"error":"demo_mode"}`), pero es un modo de despliegue, no de sesión.
Números: bytes en enteros (el front formatea a TiB/GiB con coma es-ES). Fechas: RFC3339 UTC.

## Auth y sesión
- `POST /api/login` `{user, password}` → `{user:"admin", role:"admin"}` + cookie. 401 si credenciales mal. 429 `rate_limited` si se supera el límite (5 intentos/min por IP+usuario; bloqueo 15 min tras 10 fallos consecutivos).
- `POST /api/logout` → 204. Invalida la sesión.
- Rutas sin sesión (públicas): `POST /api/login`, `GET /api/public/demo` (→ `{demo_enabled, demo_server}`, lo consulta el login) y `GET /api/public/version` (→ `{name:"EasyZFS", version}`). Esta última la consultan paneles externos (p. ej. ProxMenux) para mostrar la versión instalada aunque la app se actualice sola, y devuelve solo esos dos campos: el resto de datos de `/api/version` (rutas, carga, memoria, build) sigue pidiendo sesión.
- `GET /api/me` → `{user, role}` o 401.
- Mutaciones (todo lo que no es GET/HEAD) con `Sec-Fetch-Site: same-site` o `cross-site` → **403** `csrf` (#388). `SameSite=Lax` no frena otro origen del mismo sitio (otro puerto, otro subdominio). La UI manda `same-origin`; los clientes sin esa cabecera (curl, scripts) no se ven afectados. No se aplica en modo integrado. `CSRF_CHECK=1` añade además la comparación Origin/Referer con Host, que solo mira el hostname.
- `POST /api/me/password` `{current, new}` → 204. Cierra el resto de sesiones del usuario.

## Usuarios (solo admin)
- `GET /api/users` → `[{user, role:"admin"|"user", last_login, sessions}]`
- `POST /api/users` `{user, password, role}` → 201. 409 si existe.
- `DELETE /api/users/{name}` `{confirm}` → 204. No puede borrarse a sí mismo ni al último admin.
- `POST /api/users/{name}/password` `{new, close_sessions?}` → 204 (admin). `close_sessions` por defecto `true` si no se envía.

## Sistema
- `GET /api/version` → `{name:"EasyZFS", version, build, go, os_arch, uptime_sec, rss_bytes, db_bytes, db_path, zfs_version, demo, capabilities:{rewrite, raidz_expansion, scrub_all, scrub_range, zarc_names, json_output, version}}`
  - Añade, cuando se pueden leer, las métricas del host: `load1`/`load5`/`load15`, `mem_total_bytes`/`mem_avail_bytes` y `arc_hit_pct`/`arc_size_bytes`/`arc_hit_since_boot`. Son best-effort: el campo se omite si no hay fuente y la UI oculta esa fila. El ARC se toma del colector `perf`, la misma fuente que `/api/performance`, para que los dos sitios de la UI que lo enseñan no puedan discrepar (#336).
  - `capabilities` — feature-gating derivado de la versión de OpenZFS del host (sondeo al arranque y cada hora): `rewrite` (zfs rewrite, Linux ≥ 2.3.4), `raidz_expansion` (≥ 2.3), `scrub_all`/`scrub_range` (scrub -a y -S/-E, ≥ 2.4), `zarc_names` (zarcsummary/zarcstat, ≥ 2.4; si no, arc_summary/arcstat), `json_output` (--json, ≥ 2.3).
- `GET /api/performance` → `{arc:{size_bytes, hit_pct, hit_since_boot?}|null, pools:[{name, read_bps, write_bps}]}`
  - Caché del colector `perf` (tick 60 s). ARC de `/proc/spl/kstat/zfs/arcstats` (respaldo: zarcsummary/arc_summary); `arc:null` = sin fuente en el sistema (la UI oculta la tarjeta). `read_bps`/`write_bps` = bytes/s de `zpool iostat -Hpy 1 1` (muestra de 1 s).
  - `hit_pct` es la tasa del **último intervalo de muestreo**, no el cociente de los contadores acumulados de `arcstats`. Esos contadores son de toda la vida del módulo y dejan de moverse: en un host con cinco semanas de uptime y 12.100 millones de aciertos, bajar el porcentaje un solo punto exige 128 millones de fallos más, o sea 19 horas **aunque el ARC fallase en el 100% de los accesos** (#336). `hit_since_boot:true` acompaña al valor mientras siga siendo el acumulado, que es el caso del primer tick tras arrancar y después de una recarga del módulo; la UI lo marca con un asterisco. Mismo criterio que `arcstat`, cuya primera línea también es la media desde el arranque.
  - Sin un solo acceso al ARC en el intervalo se mantiene la última tasa conocida en vez de publicar `0`, que se leería como "el ARC no acierta nada" cuando lo que pasa es que nadie le ha pedido nada.
- `GET /api/settings` (**admin**) → `{lang:"auto"|"es"|"en", cap_warn_pct, cap_crit_pct, disk_temp_{hdd,ssd,nvme}_{warn,crit}, webhook:"", webhook_set, notify_scrub_errors, notify_smart_change, demo_enabled, backup_enabled, backup_freq_hours, backup_retention_days}`. `demo_enabled` (botón "Entrar en modo demo" del login) es `false` por defecto y no tiene interruptor en la interfaz desde #514: se cambia solo con `PUT /api/settings`
  - Devuelve lo que el sistema va a usar: un valor fuera de los límites de hoy (fila de una versión anterior o editada a mano en la BD) se presenta ya con el de fábrica.
  - `webhook` sale **siempre vacío** y `webhook_set` dice si hay uno configurado. La URL es una credencial de portador - quien la tiene publica en ese canal - y antes la servía este endpoint, sin exigir admin, a cualquier sesión: rol `user`, rol `viewer` del modo integrado y **API key de solo lectura** incluidas (#341). Los tokens de los demás canales ya se redactaban así en `GET /api/channels`.
  - Se consulta por `GET /api/channels` (`channels.webhook.url`) y se edita por `PUT /api/channels/webhook`, los dos solo admin.
- `PUT /api/settings` (admin) mismo body **sin `webhook` ni `webhook_set`** → 204. El webhook almacenado no se toca: mandarlo aquí no hace nada y omitirlo tampoco lo borra. 400 `invalid_input`, con el nombre del campo en el mensaje, si: `cap_warn_pct`/`cap_crit_pct` fuera de 1-100 o `warn >= crit`; algún `disk_temp_*` fuera de 20-90 o con `warn >= crit`; `lang` distinto de `auto`/`es`/`en`; `backup_freq_hours` fuera de `{1,6,12,24,48,72}`; `backup_retention_days` fuera de 1-30.
  - Lo que se acepta se guarda **tal cual**. Los límites viven en un solo sitio (`settings.Validate`, con la normalización de `settings.Normalize` detrás): estaban repartidos entre el handler y el store, las dos listas se separaron, y los tres últimos campos solo estaban en el store, que corrige en silencio - pedir 60 días de retención contestaba 204 y guardaba 3 (#318).
- `PUT /api/channels/{name}` (admin, `name` = `ntfy`|`gotify`|`telegram`|`syslog`|`email`|`webhook`) → 200 `{ok, channel}`. Parche parcial: un campo **ausente** conserva el valor actual. Los secretos (`token`, `pass` y la URL de ntfy) son de solo escritura, y vacío también los conserva; se borran con `clear_token`/`clear_pass`.
  - `webhook`: `{url}`. Sin `url` no cambia nada, `""` lo borra y cualquier otro valor tiene que ser `http(s)://`. Antes un cuerpo sin `url` lo borraba con un 200 (#361).
  - 400 con el código de la validación del canal (`invalid_url`, `invalid_port`, `invalid_token`…), 404 `unknown_channel`.
- `DELETE /api/channels/{name}` (admin) → 200: deja el canal sin configurar.
  - Las escrituras de canales y la de `PUT /api/settings` van en serie (un candado del servidor). Cada una guarda el objeto entero, y en paralelo se pisaban: dos canales a la vez perdían uno, y guardar ajustes mientras se cambiaba el webhook lo devolvía al valor anterior (#361).
- `GET /api/alerts` → `[{id, ts, level:"info"|"warn"|"crit", source, target, message, acked}]`
  - `target` — destino navegable en la UI según la fuente de la alerta: `"pools:<pool>"` (capacidad, DEGRADED/FAULTED, scrub con errores), `"disks:<dev>"` (temperatura, SMART), `"tasks"`, `"settings"`; `""` = sin destino.
- `POST /api/alerts/{id}/ack` → 204. Reconocer una alerta de una condición que se despeja sola (`pool_status`, `pool_capacity`, `pool_missing`, `disk_temp`, `smart_status`, `vdev_state`, `job_failed`) la silencia mientras la condición siga activa: no se crea otra ni se vuelve a notificar. Avisa de nuevo si escala (sube de nivel, o el pool cambia de estado) o si la condición se despeja y vuelve. Los sucesos sueltos (errores nuevos de vdev, scrub con errores, eventos de ZED) no se silencian: el siguiente abre alerta nueva (#368).
  - **Recaídas (#398)**: una alerta activa se marca internamente como despejada cuando su condición desaparece (pool ONLINE, pool no importado que vuelve a verse, SMART ok, capacidad o temperatura 5 puntos/°C por debajo del umbral de aviso). Si la condición vuelve con la alerta aún sin reconocer, es un episodio nuevo: se notifica otra vez por todos los canales y toma el nivel actual. La fila es la misma y la API no cambia. Entre los eventos ZFS, `vdev_state` se despeja cuando el disco vuelve a ONLINE, y los sucesos sueltos (`scrub_finish`, `resilver_start`, `resilver_finish`) se despejan antes de levantarse, así que avisan cada vez (#456). Los contadores (`vdev_errors`, `scrub_errors`) y los errores de E/S, checksum, datos y delay no se despejan.

### Copia de seguridad de la BD (solo admin; `internal/backup`)
- `GET /api/backup/status` → estado de las copias automáticas. `POST /api/backup/run` → 201 + fichero ("forzar ahora"). `GET /api/backup/download` → `.db` servido desde un `VACUUM INTO` a un temporal.
- `POST /api/backup/import` con el `.db` en el body (máx. 4 GiB) → **202** y el servicio **se reinicia solo**. Se comprueba que es SQLite (magic + `quick_check`) y que es una base de EasyZFS con la que el servicio arrancaría (tabla `migrations` con versión entre 1 y la de este binario, y tabla `users`; si no, **400** `invalid_backup` con el motivo, #384) antes de tocar nada; la BD anterior queda en `<db>.pre-import` y los `-wal`/`-shm` viejos se borran (son del fichero anterior).
  - El proceso sale con **código distinto de 0 a propósito**: la unidad instalada es `Restart=on-failure`, así que una salida limpia la dejaría **parada** y EasyZFS no volvería justo después de restaurar una copia (#312). No se arregla cambiando la unidad porque un host ya instalado conserva la suya (#290); lo que se actualiza solo es el binario.

## Actualizaciones (solo admin; `internal/updater`)
- `GET /api/update/status` → `{current, latest, available, inProgress?, progress?, releaseNotes?, releaseUrl?, restartConfigured, devBuild?, rollbackVersion?, autoUpdate?, updateFailed?}`
  - Local y cacheado (el sondeo a GitHub lo hace `Check()` una vez al día): se puede consultar al montar la vista sin salir a la red.
  - `devBuild` — el binario en ejecución no es una release (prerelease semver o versión no semver): la UI dice "build de desarrollo" en vez de "estás al día" (#155).
  - `rollbackVersion` — versión a la que volvería `POST /api/update/rollback`; **ausente mientras no haya copia del binario anterior**, que es el estado normal hasta que la unit aplica su primera actualización, y también en hosts cuyas units son anteriores a la copia (hay que reinstalar). La UI no debe ofrecer el rollback sin este campo (#229). Vale `"unknown"` si la copia existe pero el binario al que sustituyó no sabía decir su versión (anterior a la opción `-version`): el rollback es válido, pero los textos no pueden llevar número.
  - `autoUpdate` — `{enabled, installed, last?:{at, result, version?, detail?}}` (#434). `enabled` es el interruptor de Ajustes (marca `$DATA_DIR/update/.auto-update-off`); `installed` dice si el timer semanal existe en el host (sin él el interruptor no tiene efecto); `last` es la última pasada del script semanal (`auto-update.status`), con `result` ∈ `uptodate`, `updated`, `failed`, `disabled`, `skipped`, `error`. Ausente sin `DATA_DIR`.
  - `updateFailed` — `{version, from?, at?}`: última versión que `easyzfs-apply.sh` instaló, no llegó a escuchar (no escribió `.alive`) y retiró reinstalando la anterior (failback, #434). El script semanal no la reintenta hasta que salga otra. Ausente si no hay fallo o si la versión en marcha es justo esa.
- `PUT /api/update/auto` (admin, auditado `update.auto`) `{enabled}` → 200 con el objeto `autoUpdate`. Solo escribe o borra la marca; 400 `bad_request` sin `enabled`, 500 `update_auto_failed` si no puede escribir.
- `POST /api/update/check` → mismo objeto, forzando el sondeo a GitHub.
- `GET /api/update/plan` → `{canApply, checks:[{id, status:"pass"|"warn"|"fail", title, summary}]}`
  - Checks: `disk_space`, `write_perms`, `no_concurrent`, `restart_ready` y `helpers`. Solo `fail` pone `canApply:false`.
  - `helpers` compara los helpers root en disco con los que lleva empotrados el binario en marcha y es `warn` cuando alguno no es el de esta versión o no está instalado; el resumen dice cuáles y trae el comando del instalador. Es aviso y no bloqueo porque actualizar es parte del arreglo, no el problema. Hace falta porque en un host anterior a #290 la sincronización automática **no puede arrancar sola**: quien aplica la actualización es el `easyzfs-apply.sh` ya instalado, y el viejo no sincroniza nada, ni siquiera a sí mismo, así que el binario se actualiza y los helpers se quedan. La salida es volver a pasar el instalador una vez.
  - La interfaz pinta el plan entero cuando hay versión nueva y, el resto del tiempo, solo los checks que no están en `pass`: el caso que importa es el host **al día** con un helper viejo.
  - `id` ∈ `disk_space`, `write_perms`, `no_concurrent`, `restart_ready`.
- `POST /api/update/apply` → 202. Descarga y valida por checksum el binario en `$DATA_DIR/update/easyzfs.new` y toca `.restart-me`; `easyzfs-update.path` lanza `deploy/easyzfs-apply.sh`, que guarda el binario en marcha como `easyzfs.prev` (+`.version`), comprueba que el nuevo ejecuta `-version` e instala y reinicia. 409 `update_*` si no procede.
  - Tras instalar el binario, `easyzfs-apply.sh` **sincroniza los helpers privilegiados** con el que acaba de poner: el binario los lleva empotrados (`easyzfs -helpers` lista nombre, modo, ruta y sha256; `easyzfs -write-helper <nombre>` vuelca uno). Solo se reescribe lo que ya está instalado en la ruta del catálogo y solo si el hash difiere y lo extraído cuadra con el suyo; si el binario no conoce la opción (versión anterior) no se toca nada. Antes el updater reemplazaba el binario y nada más, así que `easyzfs-sysd` se quedaba en la versión del día de la instalación y sus arreglos no llegaban nunca a un host en marcha (#290). `install.sh` prefiere por el mismo motivo el helper del binario instalado antes que el de la rama `main`.
- `POST /api/update/rollback` (admin) → 202 `{ok:true, restarting:true}`. Valida la copia (existe, no vacía, ejecutable, `-version` responde) y toca `.rollback-me`; la misma unit instala `easyzfs.prev` y la **consume**, así que después ya no hay rollback disponible. 409 `update_rollback_failed` sin copia utilizable o sin las units de reinicio, 503 `update_unavailable` sin `DATA_DIR`.
- `GET /api/update/stream` → SSE con el progreso del apply.
- `GET /api/updates/history` → historial de actualizaciones aplicadas.

## Tareas del sistema (cron + systemd timers, solo lectura)
- `GET /api/system-timers` → `{timers:[{source:"systemd"|"cron", name, schedule, next_run, last_run, command, origin}], systemd_available:bool}`
  - `next_run` y `last_run` van en **RFC3339 UTC** como el resto de timestamps del API, o `""` si no se conocen (los de cron siempre, y los de systemd que nunca se han disparado). Salen de los µs epoch de `systemctl list-timers --output=json`; antes se emitían en hora local del servidor y sin offset, y el navegador los reanclaba a su propia zona (#286).
  - Lo que YA existe en el sistema (colector `schedsys`, refresco 5 min; sin systemd/cron devuelve `[]`, nunca error). `systemd_available` = systemctl en PATH + `/run/systemd/system` (la UI oculta el cambio cron→systemd si es false; `POST /api/system-timers/migrate` responde 400 `systemd_unavailable`).
  - systemd: `name` = unidad `.timer`, `command` = unidad activada, `next_run`/`last_run` del JSON de `systemctl list-timers`, convertidos a RFC3339 UTC, `schedule` = `""` (list-timers no expone OnCalendar), `origin` = `"systemctl list-timers"`.
  - cron: `schedule` = expresión cron (`"30 3 * * *"`) o `"@daily"`/`"@hourly"`/… (entradas de `/etc/cron.{hourly,daily,…}`), `command` = comando, `next_run`/`last_run` = `""`, `origin` = `"crontab"`, `"crontab (root)"`, `"/etc/crontab"`, `"/etc/cron.d/<fichero>"`, `"/etc/cron.daily"`…
  - `POST /api/system-timers/schedule` y `/migrate` (admin): el objetivo se identifica por `source+name+origin+line` contra la caché del colector, así que el cliente no puede inventárselo. Antes de escribir se **relee el fichero** y se comprueba que esa línea sigue siendo esa tarea (mismo comando); si no, 409 `stale` y la UI pide recargar: la caché tiene hasta 5 minutos y una línea insertada por encima haría que se reescribiera el horario de otro trabajo (#289). Un fichero ilegible cuenta como `stale`, no como permiso para escribir.
  - El horario de cron se valida contra lo que cron acepta de verdad, no contra los caracteres que lo componen: rangos por campo (minuto 0-59, hora 0-23, día del mes 1-31, mes 1-12 o `jan`-`dec`, día de la semana 0-7 o `sun`-`sat`), nombres de exactamente tres letras, paso solo detrás de `*` o de un rango y mayor que cero, y sin rangos invertidos. Fuera de eso, 400 `invalid_input` con el campo que falla en el mensaje. Antes bastaba con que los caracteres encajaran, así que `0 25 * * *` se escribía en el crontab, cron descartaba esa entrada y seguía con el resto del fichero, y la tarea recién editada dejaba de ejecutarse sin que nada lo dijera (#305).
  - Un rango invertido (`sat-sun`, `5-1`) se rechaza aunque cronie lo acepte en el día de la semana dando la vuelta a la semana: el cron de Debian no da error pero no marca ningún valor, y la tarea no se ejecuta nunca. Para "sábado y domingo" se escribe `sat,sun`.
  - Un paso mayor que el rango (`*/60` en el minuto) **sí** se acepta: cron solo avisa y dispara una vez al principio del rango, que es lo que pedía quien lo escribió.
  - OnCalendar (systemd) lo valida `systemd-analyze calendar` en el helper, y la migración cron→timer muere con error si la traducción no sale válida.
  - `POST /api/system-timers/migrate` traduce el horario de cron a `OnCalendar`. Cuando el día del mes y el día de la semana están **los dos** restringidos, el timer sale con **dos** líneas `OnCalendar=`: cron une esos dos campos y una sola expresión los cruzaría, convirtiendo "el día 1 o los lunes" en "los días 1 que caen en lunes" (#292). El día de la semana se expande a días sueltos, porque `0` y `7` son los dos domingo y copiar el rango `0-7` daba `Sun..Sun`, o sea semanal en vez de diario. Un rango al revés (`5-1`) se rechaza, como hace cron.
  - Traducción de los atajos: `@weekly` sale como `Sun *-*-* 00:00:00`, **no** como el atajo `weekly` de systemd, que es lunes (la semana de cron empieza en domingo: `man 5 crontab` dice `0 0 * * 0`). Los pasos `*/N` se cuentan desde el primer valor del campo, 0 en minuto y hora y **1** en día del mes y mes, y cada campo se traduce elemento a elemento porque es una lista (`1-5,10-15`). Antes, esas tres cosas daban expresiones que systemd rechaza y la migración moría con "OnCalendar inválido" (#294).
  - El modo y el propietario del fichero editado se conservan; solo las unidades creadas de cero salen a 0644 (#295).
  - El helper solo escribe en `/etc/crontab` y en ficheros **directamente** dentro de `/etc/cron.d`: comprueba el directorio de la ruta, no su prefijo, porque `/etc/cron.d/../passwd` empieza por `/etc/cron.d/` y su basename es un nombre perfectamente válido (#298). El temporal de la escritura atómica va oculto (`.easyzfs.XXXXXX`) en ese mismo directorio: con el nombre anterior, `<fichero>.XXXXXX`, durante la escritura había un segundo crontab publicado donde cron lo habría leído (#299).
  - Al migrar, el comando de cron **no** va en `ExecStart=`: se guarda en `/var/lib/easyzfs/cron-migrated/easyzfs-<nombre>.sh` (0700) y la unidad lo ejecuta con `ExecStart=/bin/sh <script>`. cron corre el comando con shell y `ExecStart` no, así que un `backup.sh > /var/log/b.log 2>&1` copiado tal cual le pasaba a `backup.sh` dos argumentos (`>` y la ruta) sin redirigir nada (#301). Lo mismo con `|`, `&&`, `;`, globs y `$(…)`. El script no lleva bit de ejecución (se invoca como `sh <script>`, que además funciona con `/var/lib` montado `noexec`) y su modo depende de quién ejecuta: 0600 cuando el servicio corre como root, 0644 cuando la línea de cron traía otro usuario y la unidad lleva `User=`, porque entonces systemd lee el script **como ese usuario**. El `\%` de cron se desescapa a `%`; un `%` **sin** escapar hace que la migración se rechace, porque en cron el resto de la línea es entrada estándar y eso no tiene equivalente.
  - La escritura la hace el helper root confinado `easyzfs-sysd` (whitelist `/etc/crontab` y `/etc/cron.d/*`, escritura atómica). El respaldo del fichero original va a `/var/lib/easyzfs/cron-backups/<fichero>.<fecha>`, **nunca** junto al original: una copia dentro de `/etc/cron.d` es un crontab válido que cronie vuelve a ejecutar (#288).

## Overview (dashboard)
- `GET /api/overview` → `{pools_total, pools_online, cap_used_bytes, cap_total_bytes, snapshots_total, jobs_active, last_scrub:{pool, ts, errors}, alerts:[…últimas 3], activity:[{ts, text, detail}…últimas 10]}`
  - `cap_warn_pct`, `cap_crit_pct` - umbrales de capacidad de Ajustes, visibles para cualquier rol, para colorear la barra de uso donde saltan las alertas (#453). Se omiten si no se pueden leer los ajustes (la vista usa 80/90).

## Pools
- `GET /api/pools` → `[{name, status, topo:"stripe"|"mirror"|"raidz1".."raidz3"|"draid1".."draid3", used_bytes, total_bytes, frag_pct, comp_ratio, autotrim, checkpoint, scrub:{state:"none"|"running"|"done", kind:"scrub"|"resilver"|"trim", pct, eta_sec, ts, errors, bytes_done?, bytes_total?}, vdevs:[{dev, role, status, temp_c, read_errors?, write_errors?, cksum_errors?, read_recent?, write_recent?, cksum_recent?}]}]`
  - Cada pool lleva también `cap_warn_pct` y `cap_crit_pct` (mismos umbrales que en `/api/overview`, #453).
  - `scrub` (lote B) unifica scrub/resilver/**trim**: el progreso de trim se obtiene con `zpool status -t` (un scrub/resilver en curso tiene prioridad en la representación unificada). `bytes_done`/`bytes_total` son mejor esfuerzo (`scan_stats.examined/to_examine` en `--json`; `scanned`/`issued` en texto). Cadencia = tick del colector (~30 s): la barra de progreso de la UI salta en cada tick (aceptable, documentado).
  - Con `kind:"trim"`, `pct` es el **mínimo** de los vdev hoja que siguen trimando (el trim va por dispositivo y cada disco acaba por su lado; el pool no ha terminado hasta el último), y `bytes_done`/`bytes_total`/`eta_sec` valen **0**: `zpool status -t` no publica ni bytes ni estimación para el trim. Un trim **terminado** no se publica como `kind:"trim"`: su marca se queda en la columna del vdev para siempre y taparía el último scrub, así que `scrub` vuelve a describir el scan de datos en cuanto el trim acaba.
  - `status` es el estado CRUDO de zpool, no un enum de tres valores: `ONLINE`, `DEGRADED`, `FAULTED`, `OFFLINE`, `REMOVED`, `UNAVAIL`, `SPLIT` o `SUSPENDED` (`zpool_get_state_str` y `zpool_state_to_name` en libzfs). Lo mismo en `vdevs[].status`. Todo lo que no sea `ONLINE` se considera no sano (`model.StatusLevel`), y un estado desconocido se trata como aviso, no como sano.
  - `topo` describe SOLO los vdevs de datos. Los auxiliares (`log`, `cache`, `spare`, `special`, `dedup`) aparecen en `vdevs[].role` pero no cuentan para la topología: un SLOG en espejo no da redundancia a los datos. `draid*` se reporta para pools dRAID importados; la app no sabe crearlos.
  - `read_errors`/`write_errors`/`cksum_errors` — contadores de `zpool status` del dispositivo, acumulativos desde el último `zpool clear`. Se omiten cuando valen cero. **No son redundantes con `status`**: ZFS solo degrada un dispositivo cuando los errores superan su umbral interno (`man zpoolconcepts`), así que un disco puede seguir `ONLINE` con el contador a miles. Ojo al parsearlos desde zpool: salen por `zfs_nicenum` en base 1024 salvo con `-p`, o sea abreviados (`"1.02K"`), tanto en la columna de texto como en `--json`.
  - `read_recent`/`write_recent`/`cksum_recent` — cuánto ha subido cada contador desde la recolecta anterior, es decir errores que están ocurriendo AHORA. Se omiten cuando valen cero, y valen cero en la primera pasada tras arrancar (el acumulado que se ve al empezar es histórico, no crecimiento). Un `zpool clear` baja el contador y eso no cuenta como crecimiento. Son la base de la alerta `vdev_errors`: un umbral sobre el acumulado dejaría una alerta encendida para siempre por un incidente ya resuelto. Granularidad: el valor viene abreviado en base 1024, exacto por debajo de 1024 y redondeado a tres cifras por encima, así que el delta es fiable justo en la banda del aviso temprano.
  - `autotrim` — propiedad autotrim del pool (TRIM continuo en SSD). `checkpoint` — el pool tiene un checkpoint activo.
- `POST /api/pools` `{name, topo:"stripe"|"mirror"|"raidz1"|"raidz2"|"raidz3", disks:[…], confirm}` → 202 (job). `confirm` = nombre del pool.
- `POST /api/pools/import` `{name?}` → lista importables si sin name; con name importa.
- `POST /api/pools/{name}/scrub` `{action:"start"|"pause"|"stop"}` → 202
- `POST /api/pools/{name}/export` `{confirm, force, destroy}` → 202
- `POST /api/pools/{name}/vdev` `{topo, disks:[…], confirm}` → 202 (añadir vdev). `confirm` = nombre del pool.
- `POST /api/pools/{name}/replace` `{old_dev, new_dev, confirm}` → 202. `confirm` = nombre del pool.
- `POST /api/pools/{name}/autotrim` (admin) `{enabled:bool}` → 204 (`zpool set autotrim=on|off`).
- `POST /api/pools/{name}/checkpoint` (admin) `{action:"create"|"discard", confirm}` → 202. `confirm` = nombre del pool (operación delicada: el checkpoint bloquea remove/attach/detach y retiene espacio; revertir con `zpool import --rewind-to-checkpoint`).
- `GET /api/pools/{name}/history` → `[{ts, command, duration_sec?}]` más reciente primero (últimas ~100 líneas de `zpool history -i`, cacheadas por el colector zpool).
- `POST /api/pools/{name}/expand` (admin) `{vdev:"raidz2-0", disk:"sdX", confirm:"<pool>"}` → 202. **RAID-Z expansion** (lote D; `zpool attach <pool> <vdev> <disco>`, OpenZFS ≥ 2.3): añade UN disco a un vdev raidz. Errores: 400 `not_supported` (sin capability `raidz_expansion`), 400 `confirm_required`, 400 `invalid_input` (vdev no raidz del pool), 404 `not_found` (pool), 409 `dev_in_use` (disco no libre o ya en un pool). Audit `pool.expand`.
  - `pools[].raidz_vdevs` (`["raidz2-0"…]`) — vdevs raidz detectados en `zpool status`; objetivo válido del endpoint. El progreso de la expansión aparece en `pools[].scrub` con `kind:"expand"` (pct/eta_sec/bytes_done) y en el SSE `scrub.progress {kind:"expand"}`.

## Datasets
- `GET /api/datasets` → `[{name, type:"fs"|"volume", compression, used_bytes, avail_bytes, quota_bytes, mountpoint, encryption, keystatus, mounted, origin}]`
  - `mounted` - `"yes"` | `"no"` | `"-"` (volúmenes). `origin` - snapshot del que el dataset es clon, `""` si no lo es. La vista solo ofrece Montar/Desmontar/Promover cuando aplican, y nunca Borrar/Renombrar sobre el dataset raíz de un pool (#490).
  - `encryption` (lote D) — valor efectivo de la propiedad (`"off"` sin cifrado; `"aes-256-gcm"`… cifrado, propio o heredado). `keystatus` — `"available"` (clave cargada, desbloqueado) | `"unavailable"` (bloqueado) | `"-"` (sin cifrado).
- `POST /api/datasets` `{pool, name, type:"fs"|"volume", compression:"lz4"|"zstd"|"off", quota_bytes, volsize_bytes?, encryption?, passphrase?}` → 201. Con `encryption:true` crea con cifrado nativo AES-256-GCM (`-o encryption=aes-256-gcm -o keyformat=passphrase -o keylocation=prompt`); la passphrase (mín. 8) viaja SOLO en el body y se pasa a zfs por stdin — jamás en URL, argv, logs ni audit_log.
- `PATCH /api/datasets/{name}` `{quota_bytes?, compression?}` → 204
- **Propiedades (U3, fase P1)**: tabla completa + edición con whitelist estricta.
  - `GET /api/datasets/{name}/properties` → `{name, properties:[{name, value, source}]}` (admin y viewer).
    - `source` ∈ `local`/`default`/`inherited`/`received`/`temporary`/`-`. Lista TODAS (nativas + user props); el front agrupa por editabilidad.
    - Lectura bajo demanda con caché TTL 30 s por dataset (excepción puntual a la caché de collectors, documentada en `docs/specs-p1-v2.5.md`). 404 `not_found`.
  - `PATCH /api/datasets/{name}/properties` (admin) `{property, value}` → 204.
    - Whitelist estricta en `internal/actions/props.go` (compression, recordsize, atime, relatime, sync, checksum, copies, xattr, acltype, aclinherit, primarycache, secondarycache, logbias, canmount, mountpoint, exec, setuid, devices, readonly, snapdir, quota, reservation, volsize, volblocksize). 400 `invalid_property` / 400 `invalid_value` (nunca llega a zfs). Propiedades no aplicables al tipo (mountpoint en volume…) → 400.
  - `POST /api/datasets/{name}/properties/{prop}/inherit` (admin) → 204. Solo propiedades de la whitelist con `source == "local"`; 400 `invalid_property`, 409 `not_local`. Audit `dataset.setprop`/`dataset.inherit`.
- `DELETE /api/datasets/{name}` `{confirm, recursive}` → 202
- **Cifrado nativo** (lote D; admin; audit sin claves NUNCA):
  - `POST /api/datasets/{name}/unlock` `{key}` → 204 (`zfs load-key`, clave por stdin; monta). 400 `invalid_input` (sin clave o dataset sin cifrar), 404 `not_found`.
  - `POST /api/datasets/{name}/lock` → 204 (`zfs unload-key`, sin `-f`: si el dataset está ocupado se devuelve el error legible de zfs).
  - `POST /api/datasets/{name}/change-key` `{current_key, new_key}` → 204 (`zfs change-key -o keyformat=passphrase`; la nueva va por stdin dos veces). `current_key` se comprueba antes con `zfs load-key -n -L prompt <encryptionroot>` (dry-run, válido con la clave ya cargada; #417): incorrecta → 400 `wrong_key` y no se cambia nada. Ninguna passphrase va en argv ni en el audit log.

## Snapshots
- `GET /api/snapshots?dataset=` → agrupado: `[{dataset, snaps:[{name, full, ts, used_bytes, kind:"auto"|"manual"}]}]`
- `POST /api/snapshots` `{dataset, name, recursive}` → 201
- `DELETE /api/snapshots/{full}` `{confirm}` → 204 (`full` = `tank/docs@snap`, URL-encoded)
- `POST /api/snapshots/{full}/rollback` `{confirm}` → 202
- `POST /api/snapshots/{full}/clone` `{target, mountpoint?}` → 201
- `GET /api/snapshots/diff?from=<full>&to=<full>` → `[{type, file_type?, path, new_path?}]`, un elemento por cambio entre los dos snapshots. Como mucho 10.000 elementos: si había más, la respuesta lleva la cabecera `X-Diff-Truncated: true` y el cuerpo sigue siendo el array con los primeros (#375). Sin cambios, `[]`.
  - `type` — `+` creado, `-` borrado, `M` modificado, `R` renombrado.
  - `file_type` — qué era el objeto: `F` fichero, `/` directorio, `@` enlace simbólico, `|` FIFO, `=` socket, `B` bloque, `C` carácter, `>` puerta, `P` puerto, `?` desconocido.
  - `new_path` — solo en los `R`, con la ruta nueva.
  - Las rutas son absolutas, con el punto de montaje del dataset delante. `zfs` escapa los caracteres de control, así que una ruta nunca trae tabuladores ni saltos de línea.

## Jobs (tareas programadas)
- `GET /api/jobs` → `[{id, tipo:"snapshot"|"scrub"|"trim"|"smart_short"|"smart_long", target, schedule, retention, enabled, last_run, last_result, next_run}]`
  - `schedule` formato propio: `hourly@:15`, `daily@06:00`, `weekly:sun@03:00`, `monthly:1@02:00`
- `POST /api/jobs` `{tipo, target, schedule, retention?}` → 201
  - `retention` (solo `snapshot`): `<n><unidad>` con unidad `d` (días), `w` (semanas), `m` (30 días) o `y` (365 días); máximo 36500 días. Fuera de rango → 400 `invalid_retention`. La poda solo borra los snapshots que ha creado el propio scheduler, en el dataset y su árbol: el nombre tiene que ser exactamente `easyzfs-auto-AAAAMMDD-HHMM-j<id>` con una fecha válida. **Retención por tarea (#395)**: cada tarea poda solo los snapshots con su propio `-j<id>`, así que una tarea horaria con `1d` y otra diaria con `1m` sobre el mismo dataset conviven, y dos tareas en el mismo minuto no chocan. Los nombres sin sufijo (`easyzfs-auto-AAAAMMDD-HHMM`, anteriores a #395) los sigue podando cualquier tarea del árbol, como antes. Borrar una tarea no borra sus snapshots: quedan como estaban. Un snapshot que lleve el prefijo pero otro nombre (`easyzfs-auto-antes-de-migrar`) se considera manual y no se toca. Una fila cuya fecha de creación no se pueda leer tampoco se borra.
- `PATCH /api/jobs/{id}` `{enabled?, schedule?, retention?}` → 204
- `DELETE /api/jobs/{id}` `{confirm}` → 204
- `POST /api/jobs/{id}/run` → 202 · 404 `not_found` · 409 `already_running` (una ejecución por tarea; el tick programado también la salta mientras corre)
- `GET /api/jobs/history` → `[{ts, tipo, target, ok, detail}]`

## Discos
- `GET /api/disks` → `[{dev, model, serial, size_bytes, temp_c:number|null, smart:"ok"|"warn"|"crit"|"unknown", smart_detail, pool, hours, by_id?, in_use?}]`
  - `in_use` — el disco tiene algo montado o swap activo, así que **no es elegible como libre** (crear pool, añadir vdev, sustituir). Se resuelve en el kernel, no con `lsblk`: el `major:minor` de cada línea de `/proc/self/mountinfo` más los dispositivos de `/proc/swaps`, bajando por `/sys/class/block/<dev>/slaves` hasta el disco físico. Así cuentan también LVM, LUKS y md, donde lo que está montado es el dispositivo mapeado (`pve-root`) y no el disco (#284). Btrfs pone un `0:NN` anónimo en el `major:minor`, así que además se usa la fuente del montaje cuando es `/dev/...` y los miembros de `/sys/fs/btrfs/<uuid>/devices` (btrfs multidispositivo) (#391).
  - Solo dispositivos físicos: whitelist `sd[a-z]+`, `hd[a-z]+`, `vd[a-z]+`, `xvd[a-z]+`, `nvmeNnM`, `mmcblkN`. Excluidos siempre: `zd*` (zvols), `loop*`, `ram*`, `dm-*`, `sr*`, `fd*`, `mmcblk*boot*`, `mmcblk*rpmb`.
  - `temp_c: null` = sin lectura (eMMC, USB sin SAT, smartctl no disponible); `null` no es lo mismo que `0`. El front muestra "—".
  - `smart:"unknown"` + `smart_detail:"no disponible"` cuando el disco no habla smartctl: no es un error.
- `POST /api/disks/{dev}/smart-test` `{type:"short"|"long"}` → 202
- `POST /api/disks/{dev}/poweroff` (admin) `{confirm?}` → 202. Apaga el disco para extraerlo (`udisksctl power-off`, con `hdparm -y` de respaldo). Guardas: un **miembro de pool** exige `confirm` con el nombre del dispositivo (el pool quedará DEGRADED) → 400 `confirm_required`; un disco con **montajes o swap activo** se rechaza siempre → 409 `dev_mounted`. Si la tabla de montajes no se puede leer, se exige la confirmación escrita en vez de dejar pasar: una guarda que no puede consultar su entrada no debe aprobar la operación (#284). `{dev}` tiene que ser un disco entero de `GET /api/disks` (campo `dev`); una partición, un `dm-N` o un nombre by-id → 404 `not_found` (#376).
- **SMART drill-down (U1, fase P1)** — datos de la caché del colector (hasta 10 min de antigüedad; NUNCA smartctl bajo demanda).
  - `GET /api/disks/{dev}/smart` → `{dev, model, serial, smart, smart_detail, hours, attributes:[{id, name, value, worst, thresh, raw, when_failed}]}` (admin y viewer). 404 `not_found`. Discos `unknown` (sin smartctl: eMMC, USB sin SAT) → 200 con `attributes:[]`.
  - `GET /api/disks/{dev}/smart-log` → `{dev, selftests:[{type, status, lifetime_hours, percent?}], error_log:{count, entries:[{error_number, lifetime_hours, detail}]}}`. Listas vacías si el disco no expone logs. `percent` es el progreso **hecho** y falta en NVMe, cuyo log no lo trae por entrada. `error_log.count` son los errores de por vida del disco; `entries` solo los **últimos 5**, que es lo que smartctl incluye en el resumen.
  - El detalle se parsea en la pasada de 10 min del colector del mismo `smartctl -j -a`; protocolo ATA/NVMe detectado automáticamente.

## Notificaciones push (Web Push)
Los endpoints de suscripción devuelven 503 `push_not_configured` si el servidor no tiene claves VAPID. El texto de las notificaciones se compone server-side (ES/EN) según el `lang` guardado en la suscripción.
- `GET /api/push/vapid-public-key` → `{publicKey}` para `pushManager.subscribe()`.
- `POST /api/push/subscribe` `{endpoint, keys:{p256dh, auth}, lang?, origin?}` → 204. Upsert por `endpoint` (re-suscripciones y rotaciones actualizan la fila y reasignan `user_id`).
  - `lang` — `"es"|"en"`; ausente/desconocido no pisa el guardado.
  - `origin` — `window.location.origin` del navegador (p. ej. `https://zfs.example.com`). El servidor compone con él `url` y `notification.navigate` ABSOLUTAS en el payload (Declarative Web Push las exige); vacío = fallback a relativa. El upsert lo actualiza.
  - 400 `invalid_endpoint` (no https://), 400 `invalid_keys` (p256dh debe ser base64url de 65 bytes y auth base64url de 16 bytes), 400 `invalid_origin` (no http(s)://).
- `DELETE /api/push/unsubscribe` `{endpoint}` → 204. Solo borra suscripciones del propio usuario.
- `GET /api/push/preferences` → `{preferences:[{tipo, enabled}]}`. Un elemento por tipo del catálogo (`push.Tipos`: `pool_capacity`, `pool_status`, `pool_missing`, `scrub_errors`, `disk_temp`, `smart_status`, `vdev_errors`, `zfs_errors`, `zfs_io_delay`, `zfs_progress`, `job_failed`), siempre presentes; `enabled` por defecto `true` si no hay fila guardada. Los tres `zfs_*` son grupos que gobiernan los kinds de los eventos ZFS en tiempo real (#454): `zfs_errors` = `zfs_io_error`, `zfs_checksum_error`, `zfs_data_error`, `zfs_deadman`, `vdev_state`; `zfs_io_delay` = `zfs_io_delay`; `zfs_progress` = `resilver_start`, `resilver_finish`, `scrub_finish`. Se aplican al push y al email; en el push las alertas `crit` los atraviesan siempre. `job_failed` (#472, warn, target `tasks`) avisa cuando falla un job programado (source `job:<id>`) o una replicación (`repl:<id>`) y se despeja cuando ese job vuelve a ir bien.
- `PUT /api/push/preferences` `{tipo, enabled}` → 204. Upsert por `(usuario, tipo)`. 400 `invalid_tipo` si el tipo es desconocido.
- `GET /api/push/quiet-hours` → `{enabled, start, end, tz}`. `start`/`end` son `null` cuando `enabled:false`. `tz` fija de momento: `Europe/Madrid`.
- `PUT /api/push/quiet-hours` `{enabled, start, end}` → 204. `start`/`end`: hora local 0-23; la ventana puede cruzar medianoche (22 → 8). 400 `invalid_hours` si fuera de 0-23 o `start == end`.
  - Efecto en el envío: las críticas atraviesan el horario silencioso SIEMPRE; warn/info dentro de la ventana se encolan (`notification_queue`) y se entregan al terminar (ticker de 60 s).

## SSE (tiempo real)
- `GET /api/events` — stream `text/event-stream`, heartbeat `:ping` cada 25 s, cabecera `X-Accel-Buffering: no`.
  Eventos (`event:` / `data:` JSON):
  - `pool.status` `{name, status}` · `scrub.progress` `{pool, pct, eta_sec}`
  - `disk.temp` `{dev, temp_c}` · `alert.new` `{alert}` · `job.finished` `{id, ok, detail}`
  - `longop.update` `{op}` (lote B: ciclo de vida de operaciones largas)
  - `replication.finished` `{id, ok, detail}` (lote C: fin de una replicación)
  - `alert.new` sale al crear una alerta y **también cuando una alerta activa empeora**, con el **mismo id**: sube de nivel (`warn` → `crit`) o, en `pool_status`, el pool cambia de estado (DEGRADED → SUSPENDED). Lo mismo vale para webhook, email, canales y push. Un refresco con el mismo nivel no emite nada, y el nivel de una alerta activa no baja hasta que se reconoce: guarda su pico, para que un valor oscilando en el umbral no avise en cada cruce (#364).
  - `overview` (cambios agregados para refrescar KPIs)

## Operaciones largas (lote B; runner `internal/longops`)
Procesos desacoplados monitorizados (hoy `zfs rewrite`; el runner es genérico
para reusarlo en la replicación del lote C: `Start(tipo, target, cmd, args…)`
con contexto propio, NO el de la request). El registro es **solo memoria**
(decisión deliberada): si el daemon reinicia, las ops en curso quedan
huérfanas (el proceso sigue en el SO pero EasyZFS ya no las ve). Las
terminadas se conservan 1 h (TTL). Cada cambio de estado publica
`longop.update` `{op}` por SSE.

`LongOp = { id, type ("rewrite"|"replication"), target, pid, started, ended?, status ("running"|"done"|"error"|"canceled"), error?, lines[] }` — `lines` es un anillo con las últimas 50 líneas de salida combinada.

- `GET /api/longops` → `[LongOp]` (más reciente primero).
- `POST /api/longops/{id}/cancel` (admin) → 204 · 404 `not_found` · 409 `not_running`.
- `POST /api/datasets/{name}/rewrite` (admin) `{confirm:"<dataset>"}` → 202 `{op_id}`. Errores: 400 `not_supported` (sin capability `rewrite`, OpenZFS ≥ 2.3.4), 400 `confirm_required`, 400 `invalid_input` (dataset inexistente, no filesystem o no montado), 409 `already_running`. Lanza `zfs rewrite -r -x <mountpoint>` y registra `dataset.rewrite` en audit_log.

## Replicación ZFS send/recv (lote C; `internal/replication`)
Copia incremental de datasets, local o vía SSH. Tabla propia
`replication_jobs` (migración v12). Modelo: cada ejecución crea un snapshot
`ezrepl-YYYYMMDD-HHMMSS-j<id>` en el origen; la primera vez envía completo y
las siguientes `zfs send -i <origen>#ezrepl-last-j<id>`; tras el éxito el
bookmark `ezrepl-last-j<id>` pasa al snapshot nuevo y se podan los snapshots
`ezrepl-*` (se conservan los 2 últimos). Los nombres llevan el id del job
porque dos jobs pueden replicar el mismo origen a destinos distintos: con un
nombre por origen cada uno repuntaba la base del incremental del otro y el
destino lo rechazaba (#227). Los jobs anteriores a ese cambio siguen aceptando
el bookmark heredado `ezrepl-last` como base mientras no exista el suyo.
Si el incremental falla, se mira por qué (#406), sobre toda la salida del
pipeline y con los mensajes de libzfs. **Divergencia** (`incremental source …
does not exist`/`no longer exists`, `does not match incremental source`,
`has been modified since most recent snapshot`): con `force_full` se destruye
el destino y se reintenta completo UNA vez; sin él, `last_error` lo explica y
no se toca el destino. **Recepción a medias** (`partially-complete state`, tras
un corte con `recv -s`): se descarta con `zfs recv -A <destino>` (local o por
SSH), que no toca los snapshots ya recibidos, y se reintenta el incremental UNA
vez, con o sin `force_full`. **Destino inexistente** (`destination '<destino>'
does not exist`, p. ej. borrado a mano, #408): con `force_full` se recrea con un
envío completo sin pasar por `zfs destroy`; sin él, `last_error` dice que falta
el destino y que `force_full` lo recrea. **Cualquier otro fallo** (sin espacio, SSH
cortado, timeout): el job falla con el error y el destino no se toca nunca,
aunque tenga `force_full`. La ejecución va por el runner
longops (`type:"replication"`, pipeline `bash -c 'set -o pipefail; zfs send -v
… | [ssh …] zfs recv -s …'`) y el resultado queda en el job (`last_run`,
`last_ok`, `last_error`, `last_bookmark`) y en `job_history` (tipo
`replication`). Planificación con el mismo formato `schedule` y tick de 30 s
que los jobs. **Todo** lo interpolado en el pipeline pasa whitelists estrictas
(dataset `[a-zA-Z0-9_.\-/]+`, usuario `[a-z_][a-z0-9_-]*`, host
`[a-zA-Z0-9.\-]+`, puerto 1-65535).

`ReplicationJob = { id, source, dest_type ("local"|"ssh"), dest_dataset, host, user, port, raw, force_full, schedule, enabled, last_bookmark, last_run, last_ok, last_error, next_run? }`

- `GET /api/replication` → `[ReplicationJob]` (con `next_run` calculado).
- `POST /api/replication` (admin) `{source, dest_type, dest_dataset, host?, user?, port?, raw?, force_full?, schedule, retention?}` → 201 `{id}` (`retention` = edad máxima de los snapshots `ezrepl-*-j<id>` en el destino, formato de tareas `1w|1m|3m|1y`, por defecto `1m`; el más reciente se conserva siempre) · 400 `invalid_input` / `invalid_schedule`.
- `PATCH /api/replication/{id}` (admin) `{enabled?, schedule?, force_full?, raw?, retention?}` → 204 · 404 `not_found`.
- `DELETE /api/replication/{id}` (admin) `{confirm:"<source>"}` → 204 (solo la definición: no toca snapshots, bookmark ni destino).
- `POST /api/replication/{id}/run` (admin) → 202 · 404 `not_found` · 409 `already_running` (una ejecución por job).
- `GET /api/replication/sshkey` → `{public_key, instructions}`: clave pública ed25519 del daemon (se genera al primer uso en `<datadir>/ssh/id_ed25519`, 0600; la privada jamás sale del servidor). Las conexiones usan `BatchMode=yes`, `StrictHostKeyChecking=accept-new` y `UserKnownHostsFile=<datadir>/ssh/known_hosts`.
- `POST /api/replication/test` (admin) `{host, user, port}` → 200 `{ok:true, remote_version}` (salida de `zfs version` remoto) o 200 `{ok:false, error}` con mensaje legible clasificado (autenticación / red / zfs ausente).

Evento SSE nuevo: `replication.finished` `{id, ok, detail}` (además de
`job.finished` para refrescar el historial). En MOCK=1: los jobs locales
completan con progreso simulado y los SSH fallan con error de autenticación
legible.

## Alertas en tiempo real (eventos ZFS; lote B)
Colector `events`: proceso persistente `zpool events -v -f` (sin timeout;
reconexión con backoff 5 s→2 min; si no está disponible por permisos o porque
no hay zfs, se desactiva solo tras log y el polling queda como red de
seguridad). El `-v` no es opcional: sin él `zpool events` imprime una línea por
evento, sin pares clave=valor y sin la línea en blanco que separa los bloques.

Del bloque se descarta el nvlist `detector`, que repite `pool` y `vdev` como
GUID numérico; el dispositivo se lee de `vdev_path` y el estado de
`vdev_state`, que llega como `"FAULTED" (0x7)`.

Al arrancar, `zpool events -f` reproduce el búfer de eventos del kernel entero
antes de ponerse a seguir, así que se descarta todo lo anterior al arranque del
colector (campo `time`) y, tras una reconexión, lo que ya se procesó (`eid`,
monótono). La frontera se fija una vez: lo ocurrido mientras el proceso estaba
caído sí avisa.

Mapea bloques a alertas con `source = "zed.<class>.<pool>.<disco>"` en los
eventos de disco y `"zed.<class>.<pool>"` en los de pool (resilver, fin de
scrub). El prefijo `zed.` lo separa del polling; el sujeto, de los demás
discos y pools: con solo `zed.<class>`, el dedupe por `(source, kind)` metía
en una alerta los fallos de discos distintos, el segundo no notificaba y
reescribía el mensaje del primero (#365). Las repeticiones del MISMO disco
siguen deduplicándose.

- `ereport.fs.zfs.io|checksum|data` → **crit**, target `disks:<dev>` (o `pools:<pool>`)
- `ereport.fs.zfs.deadman|delay` → **warn**
- `sysevent.fs.zfs.resilver_start|resilver_finish` → **info**
- `sysevent.fs.zfs.scrub_finish` → **info** (el evento no trae recuento de
  errores: lo emite con el nvlist auxiliar a NULL. De los errores tras un
  scrub avisa el polling, que los lee de `zpool status`)
- `sysevent.fs.zfs.vdev_statechange` → nivel según `model.StatusLevel`:
  **crit** en DEGRADED/FAULTED/UNAVAIL/SUSPENDED/REMOVED, **warn** en
  OFFLINE/SPLIT, sin alerta en ONLINE
- `config_sync`, `trim_start/finish`, `scrub_start` → sin alerta (solo log debug)

Kinds nuevos en el catálogo push (ES/EN): `zfs_io_error`, `zfs_checksum_error`,
`zfs_data_error`, `zfs_deadman`, `zfs_io_delay`, `vdev_state`,
`resilver_start`, `resilver_finish`.
