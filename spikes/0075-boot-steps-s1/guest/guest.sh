#!/bin/sh
# Guest side of RFC 0075 S1. Run as root, from the directory it was copied to.
#
#   guest.sh install          put the probe where a release's hook would be
#   guest.sh setup NAME       change the host itself (initrd networking, ufw)
#   guest.sh scenario NAME    render and enable the units NAME measures
#   guest.sh collect          print what this boot (and the last) recorded
#   guest.sh live             stop, restart and remove steps on a running host
#   guest.sh initrd-facts     what puts networking into Ubuntu's initrd
#
# The renderer below is RFC 0075 §5.2 as written, for an installation named
# s1demo whose release 1.0.0 is applied. Knobs per step (environment):
#   WANTS_PRE=0   drop Wants=network-pre.target (the control)
#   SHUTDOWN=1    add Conflicts=shutdown.target and Before=shutdown.target
#   TIMEOUT=N     TimeoutStartSec= (default 10)
#
# A scenario is rendered during the boot before the one that measures it, and
# with --no-reload: the manager keeps this boot's definitions until it shuts
# down, so the shutdown at the end of a boot is that boot's scenario's.
set -eu

inst=s1demo
rel=/opt/$inst/releases/1.0.0
var=/var/lib/$inst
units=/etc/systemd/system

# render STEP STAGE PREV [ENV LINES...]
render() {
	name=$1 stage=$2 prev=$3
	shift 3
	unit=$inst.boot-$name.service
	after=${prev:+ $inst.boot-$prev.service}
	mkdir -p "$var/boot"
	{
		echo "S1_STEP=$name"
		for kv in "$@"; do echo "$kv"; done
	} >"$var/boot/$name.env"
	chmod 0600 "$var/boot/$name.env"
	{
		echo "[Unit]"
		echo "Description=$inst boot step $name (managed by morzer)"
		if [ "$stage" = before-network ]; then
			echo "DefaultDependencies=no"
			echo "After=local-fs.target$after"
			echo "Before=network-pre.target${SHUTDOWN:+ shutdown.target}"
			if [ "${WANTS_PRE:-1}" = 1 ]; then echo "Wants=network-pre.target"; fi
			if [ -n "${SHUTDOWN:-}" ]; then echo "Conflicts=shutdown.target"; fi
		else
			echo "After=network-online.target docker.service$after"
			echo "Wants=network-online.target"
			echo "Before=$inst.service"
		fi
		echo "ConditionPathExists=!$var/boot/stopped"
		echo
		echo "[Service]"
		echo "Type=oneshot"
		echo "RemainAfterExit=yes"
		echo "WorkingDirectory=$rel"
		echo "EnvironmentFile=$var/boot/$name.env"
		echo "ExecStart=$rel/hooks/boot-probe"
		echo "ExecStopPost=$rel/hooks/boot-probe undo"
		echo "SuccessExitStatus=2"
		echo "TimeoutStartSec=${TIMEOUT:-10}"
		echo "StandardOutput=journal"
		echo "StandardError=journal"
		echo
		echo "[Install]"
		if [ "$stage" = before-network ]; then
			echo "WantedBy=sysinit.target"
		else
			echo "WantedBy=multi-user.target"
		fi
	} >"$units/$unit"
	systemctl --no-reload enable "$unit" 2>/dev/null
}

# The boot job's stand-in: serviceTemplate's ordering (systemd.go:711-737),
# with the probe in place of `apply --startup`.
render_product() {
	cat >"$units/$inst.service" <<EOF
[Unit]
Description=$inst (stand-in for the boot job)
After=network-online.target docker.service
Wants=network-online.target
Requires=docker.service

[Service]
Type=oneshot
RemainAfterExit=yes
Environment=S1_STEP=product
ExecStart=$rel/hooks/boot-probe
StandardOutput=journal
StandardError=journal

[Install]
WantedBy=multi-user.target
EOF
	systemctl --no-reload enable "$inst.service" 2>/dev/null
}

clear_units() {
	# §5.8's order: stop first, so the undo still finds its environment file
	# (with the file gone, systemd spawns no undo at all).
	for f in "$units/$inst".*.service "$units/$inst.service"; do
		[ -e "$f" ] || continue
		systemctl stop "${f##*/}" 2>/dev/null || true
		systemctl --no-reload disable "${f##*/}" 2>/dev/null || true
		rm -f "$f"
	done
	rm -f "$var/boot/"*.env "$var/boot/stopped"
	rm -f /etc/cloud/cloud-init.disabled
}

killswitch_rules() {
	# dotdash's shape, reduced: nothing leaves but loopback and TCP to the
	# QEMU host, which stands in for the tunnel's endpoint (the harness's
	# ssh, and the cloud-init seed that sshd waits for). Counters show what
	# the rule saw; the capture shows what left anyway.
	cat >"$var/killswitch.nft" <<'EOF'
table inet s1ks {
	chain out {
		type filter hook output priority 0; policy drop;
		oif "lo" accept
		ip daddr 10.0.2.2 meta l4proto tcp accept
		meta l4proto udp udp dport 67 counter comment "dhcpv4"
		meta l4proto udp udp dport 547 counter comment "dhcpv6"
		meta l4proto udp udp dport 53 counter comment "dns"
		meta l4proto ipv6-icmp counter comment "icmpv6"
		counter comment "everything else dropped"
	}
}
EOF
}

case $1 in
setup)
	case $2 in
	initrd-net-off)
		# Ubuntu's own opt-out (dracut-core ships it, unlinked).
		ln -sf /usr/lib/dracut/dracut.conf.d/no-network/10-no-network.conf /etc/dracut.conf.d/
		dracut -q -f
		lsinitrd -m | tr '\n' ' ' | grep -o 'systemd-networkd\|network-manager\| network ' || echo "no network module in the initrd"
		;;
	initrd-net-on)
		# Fedora: NetworkManager in the initrd, configured from the command line.
		dnf -q -y install dracut-network
		dracut -q -f --add network-manager
		grubby --update-kernel=ALL --args="rd.neednet=1 ip=dhcp"
		lsinitrd -m | tr '\n' ' ' | grep -o 'network-manager' || true
		grubby --info=DEFAULT | grep ^args
		;;
	initrd-net-reset)
		grubby --update-kernel=ALL --remove-args="rd.neednet=1 ip=dhcp"
		dracut -q -f
		lsinitrd -m | tr '\n' ' ' | grep -o 'network-manager' || echo "no network-manager in the initrd"
		;;
	no-ufw)
		# The controls: nothing but the step may pull in network-pre.target.
		systemctl --no-reload disable ufw.service 2>&1 || true
		;;
	no-netgen)
		systemctl --no-reload mask systemd-network-generator.service 2>&1 || true
		;;
	*)
		echo "unknown setup $2" >&2
		exit 2
		;;
	esac
	;;
initrd-facts)
	# The stock configuration, built aside: /etc/dracut.conf.d holds the
	# opt-out once initrd-net-off has run, so read the distribution's alone.
	img=/run/s1-stock-initrd.img empty=$(mktemp -d)
	dracut -q -f --confdir "$empty" "$img" 2>&1 || true
	rmdir "$empty"
	echo "== modules in an initrd built from /usr/lib/dracut/dracut.conf.d alone"
	lsinitrd -m "$img" | grep -E 'network|netconf|iscsi|nbd|nfs' || true
	echo "== network units in it"
	lsinitrd "$img" | grep -E '\.network$' | awk '{print $NF}' || true
	echo "== usr/lib/dracut/dracut-default.network in it"
	lsinitrd -f usr/lib/dracut/dracut-default.network "$img" || true
	rm -f "$img"
	echo "== where it comes from"
	ls -d /usr/lib/dracut/modules.d/*netconf* /usr/lib/dracut/modules.d/*networkd* 2>&1
	grep -rn -E 'netconf|networkd|network' /usr/lib/dracut/dracut.conf.d/*.conf 2>/dev/null || true
	grep -rln 'dracut-default.network' /usr/lib/dracut/modules.d 2>/dev/null || true
	for f in $(dpkg -L dracut-core dracut 2>/dev/null | grep -E '\.network$|no-network/.*\.conf$' | sort -u); do
		echo "== $f ($(dpkg -S "$f" 2>/dev/null | cut -d: -f1))"
		cat "$f"
	done
	echo "== /etc/dracut.conf.d"
	ls -l /etc/dracut.conf.d
	;;
install)
	mkdir -p "$rel/hooks" "$var/boot"
	install -m 0755 boot-probe "$rel/hooks/boot-probe"
	mkdir -p /etc/systemd/system.conf.d
	printf '[Manager]\nShowStatus=yes\nStatusUnitFormat=combined\n' \
		>/etc/systemd/system.conf.d/s1-status.conf
	systemctl daemon-reexec
	;;
scenario)
	clear_units
	case $2 in
	shape)
		render probe before-network ""
		render prep before-services "" S1_DOCKER=1
		render_product
		;;
	slow)
		TIMEOUT=30 render probe before-network "" S1_SLEEP=15
		;;
	chain)
		render c1 before-network "" S1_EXIT=1
		TIMEOUT=5 render c2 before-network c1 S1_SLEEP=60
		render c3 before-network c2 S1_EXIT=2 S1_FD3=1
		;;
	shutdown)
		SHUTDOWN=1 render probe before-network ""
		render prep before-services "" S1_DOCKER=1
		render_product
		;;
	killswitch)
		killswitch_rules
		render probe before-network "" "S1_NFT=$var/killswitch.nft"
		;;
	stopped)
		render probe before-network ""
		touch "$var/boot/stopped"
		;;
	nowants-nocloud)
		WANTS_PRE=0 TIMEOUT=30 render probe before-network "" S1_SLEEP=15
		touch /etc/cloud/cloud-init.disabled
		;;
	wants-nocloud)
		TIMEOUT=30 render probe before-network "" S1_SLEEP=15
		touch /etc/cloud/cloud-init.disabled
		;;
	initrd)
		render probe before-network ""
		;;
	slowundo)
		render probe before-network "" S1_EXIT=1 S1_UNDO_SLEEP=20
		;;
	ignoreterm)
		TIMEOUT=5 render probe before-network "" S1_SLEEP=300 S1_IGNORE_TERM=1
		;;
	*)
		echo "unknown scenario $2" >&2
		exit 2
		;;
	esac
	echo "scenario $2:" "$units/$inst".*
	;;
collect)
	echo "== host"
	grep PRETTY_NAME /etc/os-release
	echo "kernel=$(uname -r) systemd=$(systemctl --version | head -1)"
	echo "boot_id=$(cat /proc/sys/kernel/random/boot_id)"
	echo "cmdline=$(cat /proc/cmdline)"
	echo "== units"
	for u in "$units/$inst".* network-pre.target network.target \
		network-online.target systemd-networkd.service NetworkManager.service \
		docker.service cloud-init-local.service systemd-networkd-wait-online.service \
		NetworkManager-wait-online.service; do
		systemctl show "${u##*/}" -p Id,LoadState,ActiveState,SubState,Result,ExecMainStatus \
			-p InactiveExitTimestampMonotonic,ActiveEnterTimestampMonotonic \
			-p ExecMainExitTimestampMonotonic,ConditionResult 2>/dev/null |
			tr '\n' ' '
		echo
	done
	echo "== wants network-pre.target"
	systemctl show network-pre.target -p WantedBy -p RequiredBy
	echo "== cloud-init"
	cloud-init status 2>&1 | head -2 || true
	echo "== nft"
	nft list table inet s1ks 2>&1 || true
	echo "== probe.log (this boot and the last)"
	tail -n 40 "$var/probe.log" 2>/dev/null || true
	echo "== journal this boot"
	journalctl -b 0 -o short-monotonic --no-pager
	echo "== journal last boot, its last 300 lines"
	journalctl -b -1 -o short-monotonic --no-pager 2>/dev/null | tail -n 300 || true
	;;
live)
	# RemoveUnits' path (systemd.go:252-266): stop, which runs the undo.
	u=$inst.boot-probe.service
	echo "== stop an active step ($u)"
	systemctl is-active "$u" || true
	systemctl stop "$u"
	systemctl show "$u" -p ActiveState,Result
	echo "== start it again, then restart (the hold remedy)"
	systemctl start "$u"
	systemctl restart "$u"
	journalctl -u "$u" -o short-monotonic --no-pager -n 12 | grep -E 'S1|Stopp|Start|Finish' || true
	echo "== stop while activating (decision 10)"
	TIMEOUT=60 render live before-network "" S1_SLEEP=20
	systemctl daemon-reload
	systemctl start --no-block "$inst.boot-live.service"
	sleep 3
	echo "state before stop: $(systemctl show -p ActiveState --value "$inst.boot-live.service")"
	t0=$(date +%s%N)
	systemctl stop "$inst.boot-live.service"
	echo "stop took $((($(date +%s%N) - t0) / 1000000)) ms"
	systemctl show "$inst.boot-live.service" -p ActiveState,Result
	echo "== wait for the run to end, then stop"
	systemctl start --no-block "$inst.boot-live.service"
	sleep 3
	while [ "$(systemctl show -p ActiveState --value "$inst.boot-live.service")" = activating ]; do
		sleep 1
	done
	systemctl stop "$inst.boot-live.service"
	systemctl show "$inst.boot-live.service" -p ActiveState,Result
	journalctl -u "$inst.boot-live.service" -o short-monotonic --no-pager |
		grep -E 'S1|Stopp|Start|Finish|Fail|Deactiv|signal|Main process' || true
	systemctl disable "$inst.boot-live.service" 2>/dev/null
	rm -f "$units/$inst.boot-live.service" "$var/boot/live.env"
	systemctl daemon-reload
	echo "== the stop marker on a running host (decision 12)"
	touch "$var/boot/stopped"
	systemctl stop "$u"
	systemctl start "$u" || true
	systemctl show "$u" -p ActiveState,Result,ConditionResult
	echo "is-failed: $(systemctl is-failed "$u" || true)"
	rm -f "$var/boot/stopped"
	systemctl start "$u"
	echo "== who can read the environment (decision 8), as an unprivileged user"
	runuser -u nobody -- systemctl show "$u" -p EnvironmentFiles -p Environment
	ls -l "$var/boot/probe.env"
	echo "== the environment file removed before the stop (RemoveUnits' order)"
	cp "$var/boot/probe.env" "$var/probe.env.keep"
	rm "$var/boot/probe.env"
	systemctl stop "$u"
	systemctl show "$u" -p ActiveState,Result
	journalctl -u "$u" -o short-monotonic --no-pager -n 6 | grep -v 'S1 probe start\|S1 probe done' || true
	mv "$var/probe.env.keep" "$var/boot/probe.env"
	systemctl start "$u"
	;;
esac
