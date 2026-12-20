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
# The id of the installation the first phase made, which it recorded once init
# had made it on a Mac that held none: what makes the Mac's demo the run's.
RECORDED=""
[ ! -f "${REBOOT_DIR}/installation-id" ] || RECORDED=$(cat "${REBOOT_DIR}/installation-id")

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

# installed prints the id of the installation the arguments name, or nothing
# where there is none or it cannot be read.
installed() { "${MORZER}" "$@" --json status 2>/dev/null | jq -r '.data.installation_id // empty' || true; }

# remove_record deletes what a purge keeps of the removal whose journal is $1,
# file by file, then the directories that held them: the journal, its
# statement, and the empty lock files the removal held. Only while VAR_DIR
# holds nothing else, which an installation made since the removal would have
# written, and each directory only once it is empty, so what is written
# meanwhile stays.
remove_record() {
	local name op f rel files=()
	name=$(basename "${1%.zst}" 2>/dev/null)
	op=${name#operations-removed-}
	op=${op%.jsonl}
	while IFS= read -r -d '' f; do
		rel=${f#"${VAR_DIR}"}
		rel=${rel#/}
		case "${rel}" in
		"" | attestations | manager | manager/locks) ;;
		"manager/${name}" | "manager/${name}.zst" | "attestations/${op}."*) files+=("${f}") ;;
		manager/locks/*.lock)
			[ -f "${f}" ] && [ ! -s "${f}" ] || return 1
			files+=("${f}")
			;;
		*) return 1 ;;
		esac
	done < <(find "${VAR_DIR}" -print0)
	[ "${#files[@]}" = 0 ] || rm -f -- "${files[@]}" || return 1
	for f in "${VAR_DIR}/manager/locks" "${VAR_DIR}/manager" "${VAR_DIR}/attestations" "${VAR_DIR}"; do
		[ ! -d "${f}" ] || rmdir -- "${f}" 2>/dev/null || return 1
	done
}

# remove takes the run's installation away, as the end of the run, whether or
# not the checks passed: it is the one installation on this Mac whose jobs a
# test left in /Library/LaunchDaemons. Only the run's, and only by morzer: the
# Mac's demo is the run's while it is the installation the first phase
# recorded, and `installation remove --confirm` checks that again under its own
# lock, jobs included. Anything else is left as it is, one that cannot be read
# included. So is the run's directory while the installation the run recorded
# may still be there, so this can be run again to remove it; with none
# recorded, a second run could remove nothing, and what a failed init left is
# named for removal by hand. A first phase from before #821 installed under a
# root of its own, in the run's directory, and that is what goes for it.
remove() {
	local status=$?
	step "removing the restart's installation and its jobs"
	local tree=() id="" keep=""
	if [ -d "${REBOOT_DIR}/root" ]; then
		tree=(--root "${REBOOT_DIR}/root")
		id=$(installed "${tree[@]}")
	elif [ -n "${RECORDED}" ]; then
		tree=(--product demo)
		id=$(installed "${tree[@]}")
		if [ "${id}" != "${RECORDED}" ]; then
			info "this Mac's demo is ${id:-an installation that cannot be read}, not the run's ${RECORDED}, so it is left as it is"
			id="" keep=1
		fi
	else
		info "the first phase recorded no installation in ${REBOOT_DIR}, so none is removed;" \
			"one an init left part way goes with: sudo morzer --product demo installation remove --force --purge"
	fi
	if [ -n "${id}" ]; then
		local report
		if ! report=$("${MORZER}" "${tree[@]}" --json installation remove --force --purge --confirm "${id}" 2>/dev/null); then
			info "installation remove ${id} failed, so what is left of it is left as it is"
			keep=1
		elif [ "${tree[0]}" = --product ] &&
			! remove_record "$(printf '%s' "${report}" | jq -r '.data.journal // empty')"; then
			info "left ${VAR_DIR}: it holds more than the removal's own record, as an installation made since would"
		fi
	fi
	if [ -n "${keep}" ]; then
		info "left ${REBOOT_DIR}: run $0 --remove again once morzer can remove installation ${RECORDED:-${id}}," \
			"or remove what is left of it, and ${REBOOT_DIR}, by hand"
	else
		case "${REBOOT_DIR}" in
		/private/var/morzer-acceptance-reboot*) rm -rf -- "${REBOOT_DIR}" ;;
		*) info "left ${REBOOT_DIR}, which is not where the first phase installs" ;;
		esac
	fi
	return "${status}"
}
trap remove EXIT
[ "${1:-}" != --remove ] || exit 0
[ -n "${RECORDED}" ] ||
	fail "the first phase in ${REBOOT_DIR} recorded no installation on this Mac's own tree, which one from before #821 did not make: run both phases again"

# What the restart did is read from the Mac's demo, so it has to be the
# installation the first phase made, and not one that took its place since.
step "this Mac's demo is the installation the first phase made"
id=$(installed --product demo)
[ "${id}" = "${RECORDED}" ] ||
	fail "this Mac's demo is ${id:-an installation that cannot be read}, not the run's ${RECORDED}: run both phases again"
info "installation ${id}"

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
