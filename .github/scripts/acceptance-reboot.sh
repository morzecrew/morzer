#!/usr/bin/env bash
# The acceptance run's second phase on a Mac, after a restart and a login.
#
# The first phase, acceptance.sh under `just acceptance-record`, left an
# installation whose jobs launchd runs, and a backup it made due. This checks
# what the restart did with them (RFC 0055 decision 9, .telltale/logs/macos-host.md):
#
#   the boot job ran during this boot and last exited 0
#   the journal holds an apply begun after the boot, which succeeded
#   the run directory the first phase removed, as a restart does, is back
#   the backup's stamp is newer than the boot, and so is a backup listed
#   the boot job's log names the job it caught up
#
# Then it removes the installation and its jobs, whether or not they did.
#
#   just acceptance-record --after-reboot V   # runs this under sudo
#   acceptance-reboot.sh --remove             # removes them, and checks nothing
#
set -euo pipefail

REBOOT_DIR="${ACCEPTANCE_REBOOT_DIR:-/private/var/morzer-acceptance-reboot}"
MORZER="${REBOOT_DIR}/bin/morzer"
# The Mac's own installation of demo, since a tree under --root gets no jobs
# (#821); the first phase refused a Mac that held one.
VAR_DIR=/var/lib/demo
BOOT_JOB=dev.morzer.demo
# The installation's own jobs, and no other product's that shares a prefix.
JOBS=("${BOOT_JOB}" "${BOOT_JOB}-backup" "${BOOT_JOB}-update" "${BOOT_JOB}-fleet"
	"${BOOT_JOB}-sync" "${BOOT_JOB}-doctor" "${BOOT_JOB}-metrics")

step() { printf '\n\033[1m== %s ==\033[0m\n' "$*"; }
info() { printf '   %s\n' "$*"; }
fail() {
	printf '\n\033[31mFAIL:\033[0m %s\n' "$*" >&2
	exit 1
}

[ "$(uname -s)" = Darwin ] || fail "this is the second phase of a run on a Mac"
[ "$(id -u)" = 0 ] || fail "run it with sudo, as the first phase was"
if [ "${1:-}" != --remove ]; then
	[ -x "${MORZER}" ] || fail "no installation from the first phase in ${REBOOT_DIR}"
fi

# remove takes the installation, its jobs and its directories away, as the end
# of the run, whether or not the checks passed: it is the one installation on
# this Mac whose jobs a test left in /Library/LaunchDaemons. Only the run's
# own: the Mac's installation of demo is the run's while the run's directory
# holds the mark the first phase left once it had found none, and while demo
# is the installation the first phase recorded. A first phase from before #821
# installed under a root of its own, in the run's directory, and that is what
# goes for it.
remove() {
	local status=$?
	step "removing the restart's installation and its jobs"
	local tree=() id="" recorded="" ours=""
	if [ -d "${REBOOT_DIR}/root" ]; then
		tree=(--root "${REBOOT_DIR}/root") ours=1
	elif [ -e "${REBOOT_DIR}/machine-tree" ]; then
		tree=(--product demo) ours=1
	fi
	[ -z "${ours}" ] || [ ! -x "${MORZER}" ] ||
		id=$("${MORZER}" "${tree[@]}" --json status 2>/dev/null | jq -r '.data.installation_id // empty' || true)
	[ ! -f "${REBOOT_DIR}/installation-id" ] || recorded=$(cat "${REBOOT_DIR}/installation-id")
	if [ -n "${ours}" ] && [ -n "${recorded}" ] && [ -n "${id}" ] && [ "${id}" != "${recorded}" ]; then
		info "demo is installation ${id}, not the run's ${recorded}, so it is left alone"
		ours=""
	fi
	if [ -n "${ours}" ]; then
		if [ -n "${id}" ]; then
			"${MORZER}" "${tree[@]}" installation remove --force --purge --confirm "${id}" >/dev/null 2>&1 ||
				info "installation remove failed; the jobs below are removed by hand"
		fi
		local label
		for label in "${JOBS[@]}"; do
			[ -e "/Library/LaunchDaemons/${label}.plist" ] || continue
			launchctl bootout "system/${label}" >/dev/null 2>&1 || true
			rm -f -- "/Library/LaunchDaemons/${label}.plist"
		done
		rm -f -- /etc/newsyslog.d/"${BOOT_JOB}".conf
		# What a purge keeps, the removal's own record, and whatever a
		# failed removal left.
		[ ! -e "${REBOOT_DIR}/machine-tree" ] || rm -rf -- /etc/demo /var/lib/demo /opt/demo /var/run/demo
	else
		info "no installation of demo is marked as this run's in ${REBOOT_DIR}, so none is removed"
	fi
	case "${REBOOT_DIR}" in
	/private/var/morzer-acceptance-reboot*) rm -rf -- "${REBOOT_DIR}" ;;
	*) info "left ${REBOOT_DIR}, which is not where the first phase installs" ;;
	esac
	return "${status}"
}
trap remove EXIT
[ "${1:-}" != --remove ] || exit 0
[ -e "${REBOOT_DIR}/machine-tree" ] ||
	fail "the first phase in ${REBOOT_DIR} installed no jobs on this Mac's own tree, as one from before #821 did under a root of its own: run both phases again"

BOOT=$(sysctl -n kern.boottime | sed -E 's/^\{ sec = ([0-9]+),.*/\1/')
[ -n "${BOOT}" ] || fail "cannot read when this Mac booted"
info "booted at $(date -r "${BOOT}" -u +%FT%TZ)"

# print reads one of a job's own properties, the lines one tab in.
print() { launchctl print "system/$1" 2>/dev/null | sed -n "s/^	$2 = //p" | head -1; }

step "the boot job ran during this boot and last exited 0"
# launchd counts a job's runs from the boot, so one is a run since it. The boot
# job waits for each caught-up job before it exits, so it may still be running.
# A run before Docker Desktop answers exits 7, and launchd starts the job again
# after its ThrottleInterval, showing it as spawn scheduled until then
# (.telltale/logs/macos-host.md, decision 8, 2026-11-17T22:15:08Z).
for _ in $(seq 1 120); do
	case "$(print "${BOOT_JOB}" state)" in
	running | "spawn scheduled") sleep 5 ;;
	*) break ;;
	esac
done
runs=$(print "${BOOT_JOB}" runs)
code=$(print "${BOOT_JOB}" "last exit code")
info "runs = ${runs:-none}, last exit code = ${code:-none}, state = $(print "${BOOT_JOB}" state)"
[ "${runs:-0}" -ge 1 ] 2>/dev/null || fail "the boot job has not run since the boot"
[ "${code}" = 0 ] || fail "the boot job's last run exited ${code:-without a code}"

step "the journal holds an apply begun after the boot, which succeeded"
history=$("${MORZER}" --product demo --json history --limit 0)
applies=$(printf '%s' "${history}" | jq --argjson boot "${BOOT}" '[.data.operations[]
	| select(.type == "apply" and .status == "succeeded" and (.started_at | fromdateiso8601) > $boot)] | length')
[ "${applies}" -ge 1 ] ||
	fail "no apply begun after the boot succeeded: $(printf '%s' "${history}" | jq -c '[.data.operations[] | {type, status, started_at}]')"
info "${applies} apply(ies) since the boot"

step "the start at boot rendered the run directory again"
secrets=/var/run/demo/secrets
[ -d "${secrets}" ] || fail "${secrets} is missing: the start at boot did not render the secrets again"
[ "$(stat -f %m "${secrets}")" -gt "${BOOT}" ] ||
	fail "${secrets} is older than the boot, so it was not rendered by the start at boot"
info "${secrets} rendered at $(date -r "$(stat -f %m "${secrets}")" -u +%FT%TZ)"

step "the backup the restart missed was caught up"
stamp="${VAR_DIR}/manager/stamps/backup"
[ -f "${stamp}" ] || fail "the backup has no stamp: it never reached the engine"
[ "$(stat -f %m "${stamp}")" -gt "${BOOT}" ] ||
	fail "the backup's stamp, $(date -r "$(stat -f %m "${stamp}")" -u +%FT%TZ), is older than the boot"
# The first phase takes no backup, and the job logs carry no time to tell one
# boot from another, so the one backup there is has to be this boot's: two say
# the Mac restarted more than once, or its schedule came round as well.
backups=$("${MORZER}" --product demo --json backup list)
count=$(printf '%s' "${backups}" | jq '.data | length')
newer=$(printf '%s' "${backups}" | jq --argjson boot "${BOOT}" '[.data[] | select((.at | fromdateiso8601) > $boot)] | length')
[ "${count}" = 1 ] && [ "${newer}" = 1 ] ||
	fail "expected the one backup this boot's catch-up took; found ${count}, ${newer} since the boot: run both phases again"
info "one backup, taken since the boot"
log="${VAR_DIR}/logs/${BOOT_JOB}.log"
if ! grep 'caught up' "${log}" 2>/dev/null | grep -q "${BOOT_JOB}-backup"; then
	fail "the boot job's log does not name the backup as caught up: $(tail -5 "${log}" 2>/dev/null)"
fi
info "$(grep 'caught up' "${log}" | tail -1)"

printf '\n\033[32mthe restart converged and caught up the backup\033[0m\n'
