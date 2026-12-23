// Textos del registro de cambios interno (#435), en castellano y en inglés.
// Viven aparte del diccionario general (ui/i18n.ts) porque son largos y solo
// se necesitan al abrir el modal: así van en su propio chunk. El inglés está
// tipado contra el castellano, de modo que una versión, un cambio o una clave
// de demo que falte en uno de los dos idiomas no compila.

export interface Change { t: string; d: string }

const es = {
  '2.10.0': {
    summary: 'Una versión de mantenimiento a fondo: más de cien correcciones en alertas, réplicas, tareas programadas, lectura de discos y seguridad. Y la actualización automática pasa a venir activada, con vuelta atrás si algo sale mal.',
    headline: 'Actualización automática con vuelta atrás',
    changes: [
      { t: 'Actualización automática semanal, activa por defecto', d: 'Una vez por semana EasyZFS mira si hay versión nueva y la instala. Después comprueba que la app arranca y responde; si no lo hace, vuelve sola a la versión anterior y no reintenta esa versión hasta que salga otra. Se desactiva con un interruptor en Ajustes.' },
      { t: 'Alertas que antes no llegaban', d: 'Un pool en estado FAULTED no generaba ninguna alerta, los eventos de ZFS no producían avisos y una alerta que empeoraba o que se resolvía y volvía no se notificaba otra vez. Ahora todo eso avisa, y los errores de disco se alertan cuando están ocurriendo, no por el total acumulado.' },
      { t: 'Errores por disco en la topología del pool', d: 'Cada dispositivo muestra sus contadores de errores de lectura, escritura y checksum, así se ve qué disco está fallando sin abrir una terminal.' },
      { t: 'Snapshots y réplicas más fiables', d: 'La retención de snapshots es por tarea y la limpieza solo borra los snapshots que creó el propio programador, nunca los tuyos. Las réplicas ya no se quedan atascadas si falta el destino y solo rehacen la copia completa cuando de verdad hace falta.' },
      { t: 'Datos de disco que ahora cuadran', d: 'Se corrigen temperaturas atribuidas al disco equivocado, la fecha del último scrub (salía la hora de la consulta), el estado de TRIM, que nunca se veía, y discos montados que se ofrecían como libres y se podían apagar.' },
      { t: 'Seguridad del acceso', d: 'Desactivar o regenerar el 2FA pide el segundo factor, los códigos de recuperación se pueden usar en el paso de 2FA del inicio de sesión, el límite de intentos ya no se puede esquivar y cambiar la clave de un dataset cifrado comprueba antes la frase actual.' },
    ] as Change[],
    demo: {
      toggle: 'Actualización automática semanal',
      toggle_d: 'Una vez por semana, el lunes de madrugada',
      s_check: 'Buscar versión nueva',
      s_get: 'Descargar y comprobar el checksum',
      s_restart: 'Reiniciar el servicio',
      s_alive: 'Comprobar que responde',
      ok: 'Funcionando con v{v}',
      fail: 'v{n} no arrancó: vuelta a v{v}',
      skip: 'Esa versión se salta hasta que salga una más nueva.',
    },
  },
  '2.9.37': {
    summary: 'Versión de seguridad y robustez: el 2FA deja de aceptar un mismo código dos veces y se corrigen fallos que dejaban restos o estados equivocados en réplicas, pools recreados y copias de seguridad.',
    headline: 'Un código 2FA solo sirve una vez',
    changes: [
      { t: 'Los códigos 2FA no se pueden reutilizar', d: 'Un código de 6 dígitos vale 30 segundos, y en ese tiempo alguien que lo viera podía usarlo otra vez. Ahora cada cuenta recuerda el último código aceptado y lo rechaza hasta que cambia.' },
      { t: 'Abrir el panel de 2FA ya no invalida los códigos de recuperación', d: 'Consultar el estado regeneraba los códigos de recuperación sin avisar, y los que tenías guardados dejaban de valer.' },
      { t: 'Las réplicas fallidas no dejan snapshots huérfanos', d: 'Si una réplica fallaba después de crear su snapshot temporal, este se quedaba para siempre en el origen. Ahora se limpia.' },
      { t: 'Un pool recreado con el mismo nombre empieza limpio', d: 'Ya no hereda durante un rato el autotrim, el ratio de compresión o el estado de TRIM del pool destruido.' },
    ] as Change[],
    demo: {
      label: 'Código de verificación',
      ok: 'Código aceptado, sesión iniciada',
      again: 'Otro intento con el mismo código',
      rejected: 'Código ya usado. Espera al siguiente.',
    },
  },
  '2.9.35': {
    summary: 'EasyZFS se puede instalar como plugin integrado de ProxMenux: aparece dentro del Monitor, con su usuario y sus permisos, sin un segundo inicio de sesión.',
    headline: 'EasyZFS dentro de ProxMenux',
    changes: [
      { t: 'Plugin integrado de ProxMenux', d: 'Instalado desde el catálogo de ProxMenux, EasyZFS se sirve bajo /plugins/easyzfs/ dentro del Monitor y solo escucha en la dirección local que se le indica.' },
      { t: 'Un solo inicio de sesión', d: 'En modo plugin usa la identidad que firma ProxMenux en lugar de pedir otro usuario y contraseña.' },
      { t: 'Nuevo rol de solo lectura', d: 'Además de administrador y usuario, el rol "viewer" puede consultarlo todo pero no cambiar nada.' },
      { t: 'La instalación normal no cambia', d: 'Quien use EasyZFS por su cuenta no nota ninguna diferencia.' },
    ] as Change[],
    demo: {
      host: 'ProxMenux Monitor',
      nav_1: 'Resumen',
      nav_2: 'Almacenamiento',
      nav_3: 'Plugins',
      role: 'Solo lectura',
      action: 'Crear snapshot',
      denied: 'Tu rol no permite cambios',
    },
  },
  '2.9.33': {
    summary: 'La instalación con una sola línea vuelve a terminar, el instalador hace caso a tus respuestas y otras herramientas pueden saber qué versión tienes instalada sin iniciar sesión.',
    headline: 'Saber la versión instalada sin iniciar sesión',
    changes: [
      { t: 'La instalación nueva vuelve a llegar al final', d: 'Faltaba un fichero en el repositorio y "curl | bash" se paraba a mitad con un error 404.' },
      { t: 'Endpoint público de versión', d: 'GET /api/public/version responde sin sesión y solo devuelve el nombre y la versión, para que un panel externo pueda mostrar qué versión hay. El resto de datos del sistema sigue pidiendo sesión.' },
      { t: 'El instalador respeta tus respuestas', d: 'Las preguntas de sí o no se contestaban solas en algunos terminales, lo que desactivaba la actualización automática sin preguntar o podía arrancar el modo demo por error. Reinstalar ya no cambia tu elección ni borra las variables opcionales que tenías configuradas.' },
      { t: 'Integración en otros paneles', d: 'Con EASYZFS_EMBED_ORIGIN puedes mostrar la interfaz dentro de otra web de confianza. Por defecto sigue sin poder incrustarse.' },
    ] as Change[],
    demo: {
      public_note: 'Sin sesión: solo nombre y versión',
      private_note: 'El resto sigue pidiendo sesión',
    },
  },
  '2.9.32': {
    summary: 'Los datasets creados desde la interfaz aparecen montados en el host, se pueden preparar para compartir por red y las alertas de temperatura tienen límites distintos para discos duros, SSD y NVMe.',
    headline: 'Umbrales de temperatura por tipo de disco',
    changes: [
      { t: 'Umbrales de temperatura por tipo de disco', d: 'HDD, SSD y NVMe tienen su propio límite de aviso y crítico (60/65, 70/75 y 80/85 °C por defecto, editables en Ajustes). Un NVMe en pleno scrub ya no salta mientras un disco duro caliente pasa desapercibido.' },
      { t: 'Datasets montados en el host', d: 'Un dataset creado desde la interfaz solo se montaba dentro del servicio y en el host aparecía vacío. Ahora se monta donde tiene que estar.' },
      { t: 'Datasets preparados para compartir', d: 'Nueva opción al crear un dataset para usarlo con Samba, NFS o un contenedor sin errores de permisos y sin recurrir a chmod 777.' },
      { t: 'Idioma por defecto', d: 'Cualquier navegador que no esté en castellano recibe la interfaz en inglés.' },
    ] as Change[],
    demo: {
      scrub: 'Scrub en curso',
      warn: 'Aviso',
      crit: 'Crítico',
      ok: 'Normal',
      limits: 'aviso {w} · crítico {c} °C',
    },
  },
  '2.9.29': {
    summary: 'Se puede apagar un disco del pool desde la interfaz para cambiarlo en caliente, y la vista de discos se ordena mejor, sobre todo en el móvil.',
    headline: 'Apagar un disco para cambiarlo en caliente',
    changes: [
      { t: 'Apagar discos desde la interfaz', d: 'Cada disco tiene un botón de apagado. Si pertenece a un pool, hay que escribir su nombre para confirmar, porque el pool queda degradado mientras está apagado. Así se puede sustituir un disco sin abrir una terminal.' },
      { t: 'Errores CRC en el detalle del disco', d: 'Los errores de cable o conexión se ven destacados en la ficha del disco en lugar de mezclarse con la columna de salud.' },
      { t: 'Identificar el disco donde hace falta', d: 'La acción de encender el LED del disco está en su ficha y en el diálogo de sustitución.' },
      { t: 'Discos en el móvil sin scroll lateral', d: 'Las acciones se quedan en iconos y los datos se apilan en pantallas estrechas.' },
    ] as Change[],
    demo: {
      confirm: 'Escribe {d} para confirmar',
      power: 'Apagar',
      off: 'Apagado: ya puedes retirarlo',
    },
  },
  '2.9.28': {
    summary: 'La interfaz se renueva: panel principal más compacto, tipografía nueva y cada pool con un gráfico de uso de los últimos 30 días.',
    headline: 'Uso de cada pool en los últimos 30 días',
    changes: [
      { t: 'Panel principal compacto', d: 'Indicadores arriba, salud de discos y rendimiento lado a lado, pools en paralelo y alertas, temperaturas y eventos en una sola fila. Cabe más sin hacer scroll.' },
      { t: 'Gráfico de uso a 30 días por pool', d: 'Cada pool muestra cómo ha evolucionado su ocupación, el valor actual, cuánto ha subido o bajado y el rango del periodo. Sirve para ver venir que se llena.' },
      { t: 'Nueva tipografía e iconos', d: 'Archivo para la interfaz y JetBrains Mono para los datos. Los estados y alertas usan iconos de trazo.' },
      { t: 'Clásico, tema por defecto', d: 'Las instalaciones nuevas arrancan con el tema Clásico. Quien ya tuviera uno elegido lo conserva.' },
    ] as Change[],
    demo: {
      used: 'usado',
    },
  },
  '2.9.24': {
    summary: 'Si un pool conocido deja de estar importado, EasyZFS avisa, y se puede volver a importar desde la interfaz, sin terminal.',
    headline: 'Recuperar un pool que no se importó',
    changes: [
      { t: 'Aviso de pool desaparecido', d: 'EasyZFS recuerda los pools que ha visto. Si uno deja de aparecer durante más de 5 minutos lanza una alerta crítica y muestra un aviso en el panel. Nunca importa nada por su cuenta.' },
      { t: 'Importar un pool existente', d: 'Desde Pools o desde el propio aviso se ven los pools que se pueden importar. Eliges uno, escribes su nombre para confirmar y vuelve, por ejemplo después de un corte de luz.' },
      { t: 'Solo administradores', d: 'La importación está limitada a cuentas de administrador y muestra el error de ZFS si algo falla.' },
    ] as Change[],
    demo: {
      banner: 'El pool {p} no está importado',
      import: 'Importar',
      confirm: 'Escribe {p} para confirmar',
      done: 'Pool {p} importado',
    },
  },
  '2.9.23': {
    summary: 'Los canales de alertas se configuran desde Ajustes, sin tocar ficheros ni reiniciar, y Telegram se suma a la lista.',
    headline: 'Canales de alertas configurables desde Ajustes',
    changes: [
      { t: 'Canales configurables en la interfaz', d: 'Telegram, ntfy, Gotify, syslog, correo y webhook se activan en Ajustes, cada uno con su estado, su formulario y un botón de prueba. Los cambios se aplican al momento.' },
      { t: 'Telegram', d: 'Las alertas llegan a un chat de Telegram con el token del bot y el id del chat.' },
      { t: 'Secretos protegidos', d: 'El token, el topic de ntfy o la contraseña del correo se pueden escribir pero nunca se vuelven a mostrar, y no aparecen en los registros.' },
    ] as Change[],
    demo: {
      on: 'Activo',
      off: 'Sin configurar',
      test: 'Probar',
      sent: 'Enviado',
      msg: 'tank: capacidad al 85 %',
      email: 'Correo',
    },
  },
  '2.9.22': {
    summary: 'Llegan cuatro temas visuales para elegir el aspecto de la app, y el tema y el modo claro u oscuro pasan a elegirse por separado.',
    headline: 'Cuatro temas visuales',
    changes: [
      { t: 'Cuatro temas', d: 'Clásico, Moderno, Fósforo (estética de terminal) y Brutalista (papel crema y bordes gruesos). Se cambian en Ajustes, Apariencia.' },
      { t: 'Tema y modo por separado', d: 'Clásico y Moderno siguen el modo del sistema o el que elijas, claro u oscuro. Cada tema trae su paleta de acentos.' },
      { t: 'Nada se pierde', d: 'La densidad y el movimiento reducido se respetan con cualquier tema, y quien ya usaba el Clásico lo mantiene.' },
    ] as Change[],
    demo: {
      classic: 'Clásico',
      modern: 'Moderno',
      phosphor: 'Fósforo',
      brutalist: 'Brutalista',
      pool: 'Pool tank',
      healthy: 'En buen estado',
      scrub: 'Scrub',
    },
  },
};

type Texts = {
  [V in keyof typeof es]: {
    summary: string;
    headline: string;
    changes: Change[];
    demo: { [K in keyof (typeof es)[V]['demo']]: string };
  };
};

const en: Texts = {
  '2.10.0': {
    summary: 'A deep maintenance release: more than a hundred fixes across alerts, replication, scheduled tasks, disk readings and security. Auto-update is now on by default, and it rolls back if something goes wrong.',
    headline: 'Auto-update with rollback',
    changes: [
      { t: 'Weekly auto-update, on by default', d: 'Once a week EasyZFS checks for a new release and installs it. It then checks that the app starts and answers; if it does not, it goes back to the previous version on its own and skips that release until a newer one is out. A switch in Settings turns it off.' },
      { t: 'Alerts that never arrived', d: 'A FAULTED pool raised no alert, ZFS events produced no notices, and an alert that got worse, or cleared and came back, was not sent again. All of that notifies now, and disk errors alert while they are happening, not on the running total.' },
      { t: 'Per-disk errors in the pool topology', d: 'Each device shows its read, write and checksum error counters, so you can tell which disk is failing without opening a shell.' },
      { t: 'More reliable snapshots and replication', d: 'Snapshot retention is per job, and pruning only deletes the snapshots the scheduler created, never yours. Replication no longer gets stuck when the destination is missing, and only redoes a full copy when it is really needed.' },
      { t: 'Disk readings that add up', d: 'Fixed temperatures reported for the wrong disk, the last scrub date (it showed the time of the poll), the TRIM state, which was never visible, and mounted disks offered as free and allowed to be powered off.' },
      { t: 'Sign-in security', d: 'Disabling or regenerating 2FA asks for the second factor, recovery codes work on the 2FA step of the sign-in, the attempt limit can no longer be bypassed, and changing the key of an encrypted dataset checks the current passphrase first.' },
    ],
    demo: {
      toggle: 'Weekly auto-update',
      toggle_d: 'Once a week, early on Monday',
      s_check: 'Look for a new release',
      s_get: 'Download and verify the checksum',
      s_restart: 'Restart the service',
      s_alive: 'Check that it answers',
      ok: 'Running v{v}',
      fail: 'v{n} did not start: back to v{v}',
      skip: 'That release is skipped until a newer one is out.',
    },
  },
  '2.9.37': {
    summary: 'A security and robustness release: 2FA stops accepting the same code twice, and several bugs that left leftovers or wrong state in replication, recreated pools and backups are fixed.',
    headline: 'A 2FA code works only once',
    changes: [
      { t: '2FA codes cannot be reused', d: 'A 6-digit code is valid for 30 seconds, and in that window anyone who saw it could use it again. Each account now remembers the last accepted code and refuses it until it changes.' },
      { t: 'Opening the 2FA panel no longer invalidates recovery codes', d: 'Checking the status silently regenerated the recovery codes, so the ones you had saved stopped working.' },
      { t: 'Failed replications leave no orphan snapshots', d: 'When a replication failed after taking its temporary snapshot, that snapshot stayed on the source forever. It is cleaned up now.' },
      { t: 'A pool recreated with the same name starts clean', d: 'It no longer shows, for a while, the autotrim, compression ratio or TRIM state of the destroyed pool.' },
    ],
    demo: {
      label: 'Verification code',
      ok: 'Code accepted, signed in',
      again: 'Another attempt with the same code',
      rejected: 'Code already used. Wait for the next one.',
    },
  },
  '2.9.35': {
    summary: 'EasyZFS can be installed as an integrated ProxMenux plugin: it shows up inside the Monitor, with its user and permissions, and no second sign-in.',
    headline: 'EasyZFS inside ProxMenux',
    changes: [
      { t: 'Integrated ProxMenux plugin', d: 'Installed from the ProxMenux catalog, EasyZFS is served under /plugins/easyzfs/ inside the Monitor and only listens on the local address it is given.' },
      { t: 'One sign-in', d: 'In plugin mode it uses the identity signed by ProxMenux instead of asking for another user and password.' },
      { t: 'New read-only role', d: 'Besides admin and user, the "viewer" role can look at everything but change nothing.' },
      { t: 'The regular install is unchanged', d: 'If you run EasyZFS on its own, nothing changes for you.' },
    ],
    demo: {
      host: 'ProxMenux Monitor',
      nav_1: 'Overview',
      nav_2: 'Storage',
      nav_3: 'Plugins',
      role: 'Read-only',
      action: 'Create snapshot',
      denied: 'Your role cannot make changes',
    },
  },
  '2.9.33': {
    summary: 'The one-line install reaches the end again, the installer follows your answers, and other tools can tell which version you run without signing in.',
    headline: 'See the installed version without signing in',
    changes: [
      { t: 'Fresh installs reach the end again', d: 'A file was missing from the repository, so "curl | bash" stopped halfway with a 404.' },
      { t: 'Public version endpoint', d: 'GET /api/public/version answers without a session and only returns the name and version, so an external panel can show which version is installed. Everything else about the system still needs a session.' },
      { t: 'The installer follows your answers', d: 'Yes/no questions answered themselves on some terminals, which turned auto-update off without asking or could start demo mode by accident. Reinstalling no longer changes your choice or drops the optional variables you had set.' },
      { t: 'Embedding in other panels', d: 'With EASYZFS_EMBED_ORIGIN the UI can be shown inside another trusted site. By default it still cannot be embedded.' },
    ],
    demo: {
      public_note: 'No session: name and version only',
      private_note: 'Everything else still needs a session',
    },
  },
  '2.9.32': {
    summary: 'Datasets created from the UI show up mounted on the host, can be prepared for network sharing, and temperature alerts have separate limits for hard drives, SSDs and NVMe.',
    headline: 'Temperature thresholds per disk type',
    changes: [
      { t: 'Temperature thresholds per disk type', d: 'HDD, SSD and NVMe each have their own warning and critical limit (60/65, 70/75 and 80/85 °C by default, editable in Settings). An NVMe in the middle of a scrub no longer alerts while a hot hard drive goes unnoticed.' },
      { t: 'Datasets mounted on the host', d: 'A dataset created from the UI was only mounted inside the service, and the host saw an empty folder. It is now mounted where it belongs.' },
      { t: 'Datasets ready for sharing', d: 'A new option when creating a dataset makes it work with Samba, NFS or a container without permission errors and without chmod 777.' },
      { t: 'Default language', d: 'Any browser that is not set to Spanish gets the English UI.' },
    ],
    demo: {
      scrub: 'Scrub running',
      warn: 'Warning',
      crit: 'Critical',
      ok: 'Normal',
      limits: 'warn {w} · crit {c} °C',
    },
  },
  '2.9.29': {
    summary: 'You can power off a pool disk from the UI to hot-swap it, and the disks view is tidier, especially on phones.',
    headline: 'Power off a disk to hot-swap it',
    changes: [
      { t: 'Power off disks from the UI', d: 'Every disk has a power-off button. If it belongs to a pool you type its name to confirm, because the pool runs degraded while it is off. That way a disk can be replaced without opening a shell.' },
      { t: 'CRC errors in the disk detail', d: 'Cable and connection errors are highlighted in the disk detail instead of being mixed into the health column.' },
      { t: 'Identify the disk where it helps', d: 'The action that lights the disk LED lives in its detail and in the replace dialog.' },
      { t: 'Disks on phones without sideways scrolling', d: 'Actions collapse to icons and the details stack on narrow screens.' },
    ],
    demo: {
      confirm: 'Type {d} to confirm',
      power: 'Power off',
      off: 'Powered off: you can remove it now',
    },
  },
  '2.9.28': {
    summary: 'A refreshed interface: a more compact dashboard, a new typeface, and a 30-day usage chart on every pool.',
    headline: '30-day usage for every pool',
    changes: [
      { t: 'Compact dashboard', d: 'Key figures at the top, disk health and performance side by side, pools in parallel, and alerts, temperatures and events in one row. More fits without scrolling.' },
      { t: '30-day usage chart per pool', d: 'Each pool shows how its usage has moved, the current value, how much it went up or down and the range for the period. It helps you see a pool filling up before it does.' },
      { t: 'New typeface and icons', d: 'Archivo for the interface and JetBrains Mono for data. States and alerts use stroke icons.' },
      { t: 'Classic is the default theme', d: 'New installs start with the Classic theme. Existing theme choices are kept.' },
    ],
    demo: {
      used: 'used',
    },
  },
  '2.9.24': {
    summary: 'If a known pool is no longer imported, EasyZFS tells you, and you can import it again from the UI, without a shell.',
    headline: 'Bring back a pool that was not imported',
    changes: [
      { t: 'Missing pool warning', d: 'EasyZFS remembers the pools it has seen. If one is gone for more than 5 minutes it raises a critical alert and shows a banner on the dashboard. It never imports anything on its own.' },
      { t: 'Import an existing pool', d: 'From Pools, or straight from the banner, you see the pools that can be imported. Pick one, type its name to confirm and it is back, for example after a power cut.' },
      { t: 'Admins only', d: 'Importing is limited to admin accounts and shows the ZFS error if something fails.' },
    ],
    demo: {
      banner: 'Pool {p} is not imported',
      import: 'Import',
      confirm: 'Type {p} to confirm',
      done: 'Pool {p} imported',
    },
  },
  '2.9.23': {
    summary: 'Alert channels are set up from Settings, with no files to edit and no restart, and Telegram joins the list.',
    headline: 'Alert channels set up from Settings',
    changes: [
      { t: 'Channels set up in the UI', d: 'Telegram, ntfy, Gotify, syslog, email and webhook are enabled in Settings, each with its status, its form and a test button. Changes apply right away.' },
      { t: 'Telegram', d: 'Alerts reach a Telegram chat with the bot token and the chat id.' },
      { t: 'Protected secrets', d: 'The bot token, the ntfy topic or the email password can be written but are never shown again, and they stay out of the logs.' },
    ],
    demo: {
      on: 'Active',
      off: 'Not set up',
      test: 'Test',
      sent: 'Sent',
      msg: 'tank: capacity at 85 %',
      email: 'Email',
    },
  },
  '2.9.22': {
    summary: 'Four visual themes arrive to choose the look of the app, and theme and light or dark mode are now picked separately.',
    headline: 'Four visual themes',
    changes: [
      { t: 'Four themes', d: 'Classic, Modern, Phosphor (a terminal look) and Brutalist (cream paper and thick borders). Switch them in Settings, Appearance.' },
      { t: 'Theme and mode apart', d: 'Classic and Modern follow the system mode or the one you pick, light or dark. Each theme brings its own accent palette.' },
      { t: 'Nothing lost', d: 'Density and reduced motion work with every theme, and Classic users keep their look.' },
    ],
    demo: {
      classic: 'Classic',
      modern: 'Modern',
      phosphor: 'Phosphor',
      brutalist: 'Brutalist',
      pool: 'Pool tank',
      healthy: 'Healthy',
      scrub: 'Scrub',
    },
  },
};

export type Version = keyof typeof es;
export const CHANGELOG_TEXTS: Record<'es' | 'en', Texts> = { es, en };
