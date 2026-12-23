// cron.go — lectura de una línea de crontab. Vive en model porque hay DOS
// consumidores que tienen que entender exactamente lo mismo: el colector, que
// lista las tareas, y las acciones, que antes de reescribir una línea
// comprueban que sigue siendo la tarea que el usuario estaba mirando (#289).
// Si cada uno trajera su propia copia del parseo, la comprobación podría dar
// por buena una línea que el colector lee de otra manera, que es justo el fallo
// que se quiere evitar.
package model

import "strings"

// ParseCronLine — horario y comando de una línea de crontab.
//
// ok=false para lo que no es una tarea: líneas vacías, comentarios,
// asignaciones de entorno (VAR=valor) y líneas con menos campos de los que
// exige el formato.
//
// hasUser distingue los crontab de sistema (/etc/crontab, /etc/cron.d/*), que
// llevan un campo de usuario entre el horario y el comando, del crontab de un
// usuario, que no lo lleva. El usuario NO forma parte del comando devuelto.
func ParseCronLine(line string, hasUser bool) (schedule, command string, ok bool) {
	line = strings.TrimSpace(line)
	if line == "" || strings.HasPrefix(line, "#") {
		return "", "", false
	}
	fields := strings.Fields(line)
	// Forma especial: @daily [usuario] comando.
	if strings.HasPrefix(line, "@") {
		if len(fields) < 2 {
			return "", "", false
		}
		cmd := fields[1:]
		// Con un solo campo detrás del atajo no se puede saber si es el
		// usuario o el comando; se toma como comando, que es lo útil.
		if hasUser && len(cmd) > 1 {
			cmd = cmd[1:]
		}
		return fields[0], strings.Join(cmd, " "), true
	}
	need := 6 // 5 campos de horario + comando
	if hasUser {
		need = 7 // + campo de usuario
	}
	if len(fields) < need {
		return "", "", false
	}
	if strings.Contains(fields[0], "=") {
		return "", "", false // asignación de entorno
	}
	cmd := fields[5:]
	if hasUser {
		cmd = fields[6:]
	}
	return strings.Join(fields[:5], " "), strings.Join(cmd, " "), true
}
