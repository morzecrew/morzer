package systemd_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/morzecrew/morzer/internal/adapters/supervisor/systemd"
	"github.com/morzecrew/morzer/internal/infra/exec"
	"github.com/morzecrew/morzer/test/fakes"
)

// lsinitrdUbuntu is `lsinitrd -m` on Ubuntu 26.04's cloud image, as spike S1
// read it, cut to the lines that matter.
const lsinitrdUbuntu = `Image: /boot/initrd.img-6.17.0-5-generic: 71M
========================================================================
Version: dracut-108

dracut modules:
systemd
systemd-networkd
dyn-netconf
kernel-modules
========================================================================
`

// doctor's sign that the initrd brings up the network (decision 9, as
// .telltale/specs/0075-boot-steps-a-release-declares-run-at-a-named-stage-of-host-boot/logs/rfc-0075.md resolves it): a network module in `lsinitrd -m`, or
// rd.neednet or an ip= other than off or none on the kernel command line.
// Neither, or nothing readable, is no warning.
func TestInitrdNetworkReadsTheModulesAndTheCommandLine(t *testing.T) {
	for name, tc := range map[string]struct {
		cmdline  string
		lsinitrd string
		missing  bool
		partial  bool
		want     string
	}{
		"ubuntu's default": {cmdline: "BOOT_IMAGE=/vmlinuz root=LABEL=cloudimg-rootfs ro", lsinitrd: lsinitrdUbuntu,
			want: "the initrd carries dracut's systemd-networkd module"},
		"rd.neednet": {cmdline: "root=/dev/vda1 rd.neednet=1 quiet",
			want: "the kernel command line sets rd.neednet=1"},
		"rd.neednet bare": {cmdline: "root=/dev/vda1 rd.neednet",
			want: "the kernel command line sets rd.neednet"},
		"ip=dhcp":           {cmdline: "root=/dev/vda1 ip=dhcp", want: "the kernel command line sets ip=dhcp"},
		"ip=off":            {cmdline: "root=/dev/vda1 ip=off rd.neednet=0"},
		"ip=none":           {cmdline: "root=/dev/vda1 ip=none"},
		"no network module": {cmdline: "root=/dev/vda1", lsinitrd: "dracut modules:\nsystemd\nnetwork-legacy-not\n"},
		"the command line goes first": {cmdline: "ip=dhcp", lsinitrd: lsinitrdUbuntu,
			want: "the kernel command line sets ip=dhcp"},
		"no lsinitrd": {cmdline: "root=/dev/vda1", lsinitrd: lsinitrdUbuntu, missing: true},
		// Not root, say: what it printed before it failed is not the list.
		"lsinitrd failed": {cmdline: "root=/dev/vda1", lsinitrd: lsinitrdUbuntu, partial: true},
	} {
		t.Run(name, func(t *testing.T) {
			cmdline := filepath.Join(t.TempDir(), "cmdline")
			if err := os.WriteFile(cmdline, []byte(tc.cmdline+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			runner := fakes.NewScripted()
			if tc.missing {
				runner.OnError("lsinitrd -m", errors.New("lsinitrd not found"))
			}
			if tc.partial {
				runner.OnPartial("lsinitrd -m", 1, tc.lsinitrd, "cannot read the image")
			}
			runner.On("lsinitrd -m", exec.Result{Stdout: tc.lsinitrd})
			if got := systemd.InitrdNetwork(runner, cmdline)(context.Background()); got != tc.want {
				t.Errorf("InitrdNetwork = %q; want %q", got, tc.want)
			}
		})
	}
	// No command line to read: the modules alone.
	runner := fakes.NewScripted().On("lsinitrd -m", exec.Result{Stdout: lsinitrdUbuntu})
	missing := filepath.Join(t.TempDir(), "absent")
	if got := systemd.InitrdNetwork(runner, missing)(context.Background()); got != "the initrd carries dracut's systemd-networkd module" {
		t.Errorf("with no command line, InitrdNetwork = %q", got)
	}
}

// Through the real runner, which keeps a command's output only when asked: the
// scripted one above hands back what it was given either way.
func TestInitrdNetworkReadsWhatTheRealLsinitrdPrints(t *testing.T) {
	bin := t.TempDir()
	script := "#!/bin/sh\nprintf 'dracut modules:\\nsystemd\\nsystemd-networkd\\n'\n"
	if err := os.WriteFile(filepath.Join(bin, "lsinitrd"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	missing := filepath.Join(t.TempDir(), "absent")
	if got := systemd.InitrdNetwork(exec.New(), missing)(context.Background()); got != "the initrd carries dracut's systemd-networkd module" {
		t.Errorf("InitrdNetwork = %q; want the module lsinitrd printed", got)
	}
}
