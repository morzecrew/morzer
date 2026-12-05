#!/usr/bin/env bash
# RFC 0075 S1: boot real systemd hosts in QEMU and measure boot steps.
#
#   [PLAN="..."] [PHASE=p1] [LIVE=0] run.sh ubuntu|fedora BASE_IMAGE WORKDIR
#
# BASE_IMAGE is the distribution's cloud image, checksum-verified (README).
# WORKDIR receives a qcow2 overlay, the cloud-init seed and one directory per
# boot: events.log (serial lines and mirrored frames on one host clock),
# boot.pcap (QEMU's filter-dump of the same netdev), collect.txt (what the
# guest recorded). Needs qemu-system-x86_64 with KVM, python3 and ssh. No
# root: the network is QEMU's user mode, the seed is served over HTTP to
# 10.0.2.2, and the guest is reached through a forwarded port.
#
# PLAN is a list of SCENARIO:COUNT (guest.sh scenario) and @SETUP (guest.sh
# setup, run once before the next scenario is rendered). Every boot starts
# with a preparation boot that provisions the guest the first time, copies
# guest/ into it, runs the setups before the first scenario and renders it.
# The first measured boot also runs guest/envfile.py and `guest.sh live`,
# unless LIVE=0.
set -euo pipefail

distro=$1 base=$2 work=$3
phase=${PHASE:-p1}
here=$(cd "$(dirname "$0")" && pwd)
case $distro in
ubuntu) ssh_port=2221 seed_port=8701 packages="[docker.io, nftables]" ;;
fedora) ssh_port=2222 seed_port=8702 packages="[moby-engine, nftables]" ;;
*) echo "usage: run.sh ubuntu|fedora BASE_IMAGE WORKDIR" >&2; exit 2 ;;
esac

default="shape:5 slow:2 chain:2 shutdown:2 killswitch:1 stopped:1 nowants-nocloud:1 wants-nocloud:1"
[ "$distro" = fedora ] && default="$default @initrd-net-on initrd:1"
read -r -a plan <<<"${PLAN:-$default}"

# One entry per boot: the scenario, and the setups to run before rendering it.
scen=() pre=() acc=""
for e in "${plan[@]}"; do
	case $e in
	@*) acc="$acc ${e#@}" ;;
	*) for _ in $(seq 1 "${e##*:}"); do
		scen+=("${e%%:*}") pre+=("$acc") acc=""
	done ;;
	esac
done

mkdir -p "$work/seed"
key=$work/id_ed25519
[ -f "$key" ] || ssh-keygen -q -t ed25519 -N '' -f "$key"
disk=$work/disk.qcow2
[ -f "$disk" ] || qemu-img create -q -f qcow2 -F qcow2 -b "$base" "$disk" 12G

cat >"$work/seed/meta-data" <<EOF
instance-id: s1-$distro
local-hostname: s1-$distro
EOF
cat >"$work/seed/user-data" <<EOF
#cloud-config
users:
  - name: s1
    sudo: ALL=(ALL) NOPASSWD:ALL
    shell: /bin/bash
    ssh_authorized_keys: [$(cat "$key.pub")]
package_update: true
packages: $packages
runcmd:
  - [systemctl, enable, --now, docker.service]
EOF

python3 -m http.server --bind 127.0.0.1 --directory "$work/seed" "$seed_port" \
	>"$work/seed.log" 2>&1 &
seed_pid=$!
qemu_pid=
cleanup() {
	kill "$seed_pid" 2>/dev/null || true
	[ -n "$qemu_pid" ] && kill "$qemu_pid" 2>/dev/null || true
	wait 2>/dev/null || true
}
trap cleanup EXIT

ssh_() {
	ssh -q -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null \
		-o ConnectTimeout=3 -i "$key" -p "$ssh_port" s1@127.0.0.1 "$@"
}

# boot DIR TIMEOUT [noseed]: start one boot in the background; it ends when
# the guest resets or powers off (-no-reboot). Without the seed, cloud-init
# finds no datasource and stays off for that boot, so sshd does not wait on
# it: the preparation boot must get in whatever the last scenario left.
boot() {
	local out=$1 seed=(-smbios "type=1,serial=ds=nocloud;s=http://10.0.2.2:$seed_port/")
	[ "${3:-}" = noseed ] && seed=()
	mkdir -p "$out"
	python3 -I "$here/harness.py" "$out" "$2" -- \
		qemu-system-x86_64 -accel kvm -cpu host -machine q35 -smp 2 -m 2048 \
		-display none -no-reboot \
		-drive "file=$disk,if=virtio,format=qcow2" \
		-netdev "user,id=n0,hostfwd=tcp:127.0.0.1:$ssh_port-:22" \
		-device virtio-net-pci,netdev=n0,mac=52:54:00:12:34:56,romfile= \
		-object "filter-dump,id=d0,netdev=n0,file=$out/boot.pcap" \
		-chardev "socket,id=mir0,host=127.0.0.1,port={mirror}" \
		-object filter-mirror,id=m0,netdev=n0,queue=all,outdev=mir0 \
		-chardev "socket,id=ser0,host=127.0.0.1,port={serial}" -serial chardev:ser0 \
		"${seed[@]}" &
	qemu_pid=$!
}

wait_ssh() {
	for _ in $(seq 1 120); do
		ssh_ true 2>/dev/null && return 0
		sleep 2
	done
	echo "ssh never answered" >&2
	return 1
}

# reboot: trigger it, then wait for the harness (and QEMU) to exit.
reboot_() {
	ssh_ sudo systemctl "${1:-reboot}" || true
	wait "$qemu_pid" || true
	qemu_pid=
}

# next K: run the setups before boot K and render its scenario.
next() {
	local s
	for s in ${pre[$1]}; do
		echo "   setup $s"
		ssh_ "cd s1 && sudo sh guest.sh setup $s" >>"$work/$phase-setup.txt" 2>&1
	done
	ssh_ "cd s1 && sudo sh guest.sh scenario ${scen[$1]}"
}

echo "== $phase: preparation boot"
if [ -f "$work/provisioned" ]; then
	boot "$work/$phase-boot-00-prep" 1800 noseed
else
	boot "$work/$phase-boot-00-prep" 1800
fi
wait_ssh
if [ ! -f "$work/provisioned" ]; then
	ssh_ sudo cloud-init status --wait >/dev/null || true
fi
ssh_ mkdir -p s1
scp -q -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -i "$key" \
	-P "$ssh_port" "$here"/guest/* s1@127.0.0.1:s1/
# Every time: the probe the units run is the copy install puts in the release.
ssh_ 'cd s1 && sudo sh guest.sh install'
if [ ! -f "$work/provisioned" ]; then
	ssh_ sudo docker version --format '{{.Server.Version}}'
	touch "$work/provisioned"
fi
next 0
reboot_

last=$((${#scen[@]} - 1))
for k in $(seq 0 "$last"); do
	out=$(printf '%s/%s-boot-%02d-%s' "$work" "$phase" "$((k + 1))" "${scen[$k]}")
	echo "== $phase boot $((k + 1)): ${scen[$k]}"
	boot "$out" 600
	wait_ssh
	# Let the boot finish (the slow and chain scenarios hold it).
	ssh_ 'systemctl is-system-running --wait >/dev/null 2>&1; true'
	ssh_ 'cd s1 && sudo sh guest.sh collect' >"$out/collect.txt"
	if [ "$k" = 0 ] && [ "${LIVE:-1}" = 1 ]; then
		ssh_ 'cd s1 && sudo python3 -I envfile.py' >"$work/$phase-envfile.txt" 2>&1 || true
		ssh_ 'cd s1 && sudo sh guest.sh live' >"$work/$phase-live.txt" 2>&1 || true
	fi
	if [ "$k" = "$last" ]; then
		reboot_ poweroff
	else
		next $((k + 1))
		reboot_
	fi
done
echo "== done: $work"
