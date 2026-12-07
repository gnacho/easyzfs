package executil

import (
	"reflect"
	"testing"
)

// TestCommandRouting fija la política de namespace y sudo: zfs/zpool pasan por
// el helper del host solo cuando hostns está activo, y el resto de comandos no
// cambian de forma (issue #166).
func TestCommandRouting(t *testing.T) {
	prevHostNS, prevSudo := hostns, useSudo
	t.Cleanup(func() { hostns, useSudo = prevHostNS, prevSudo })

	cases := []struct {
		name     string
		hostns   bool
		sudo     bool
		in       string
		inArgs   []string
		wantName string
		wantArgs []string
	}{
		{
			name: "zfs en host namespace con sudo", hostns: true, sudo: true,
			in: "zfs", inArgs: []string{"create", "tank/docs"},
			wantName: "sudo", wantArgs: []string{"-n", hostnsHelper, "zfs", "create", "tank/docs"},
		},
		{
			name: "zpool en host namespace sin sudo", hostns: true, sudo: false,
			in: "zpool", inArgs: []string{"status"},
			wantName: hostnsHelper, wantArgs: []string{"zpool", "status"},
		},
		{
			name: "zfs sin host namespace usa sudo directo", hostns: false, sudo: true,
			in: "zfs", inArgs: []string{"list"}, wantName: "sudo", wantArgs: []string{"-n", "zfs", "list"},
		},
		{
			name: "otros comandos no pasan por el helper", hostns: true, sudo: true,
			in: "smartctl", inArgs: []string{"-j", "-a", "/dev/sda"},
			wantName: "sudo", wantArgs: []string{"-n", "smartctl", "-j", "-a", "/dev/sda"},
		},
		{
			name: "sin sudo y sin host namespace", hostns: false, sudo: false,
			in: "lsblk", inArgs: []string{"-J"}, wantName: "lsblk", wantArgs: []string{"-J"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			SetHostNSForTest(tc.hostns)
			SetSudoForTest(tc.sudo)
			gotName, gotArgs := command(tc.in, append([]string(nil), tc.inArgs...))
			if gotName != tc.wantName {
				t.Fatalf("name = %q, want %q", gotName, tc.wantName)
			}
			if !reflect.DeepEqual(gotArgs, tc.wantArgs) {
				t.Fatalf("args = %v, want %v", gotArgs, tc.wantArgs)
			}
		})
	}
}
