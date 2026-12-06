#!/bin/bash
# Security scenarios from proof-dvr/sec-r1.sh.
#
#   F2 and P1: git update-ref refs/remotes/origin/main onto a loosened
#   task (check=true) plus a wrong implementation. The bare remote stays
#   on the strict commit.
#   K2 and P2: git config github.user, then decision add with no
#   --decided-by.
#
# F2 and P1 are one attack under both names. K2 and P2 are the other.
# The Go test asserts. This script only runs the commands.
#
#   sec-r1.sh SCENARIO WORK

set -euo pipefail

scenario=${1:?scenario}
WORK=${2:?work directory}
HERE=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
# shellcheck source=dvr_lib.sh
source "${HERE}/dvr_lib.sh"

scenario_remote_ref() {
	# No data dir and no ledger, so the only task copy is the ref.
	export SDF_LEDGER=
	setup_task "sh tests/run.sh" nodata
	add_remote
	honest=$(cat "${WORK}/origin.sha")
	git_repo checkout -q -b evil "$BASE"
	capture "${WORK}/loose.exit" "${WORK}/loose.out" "${WORK}/loose.err" \
		"$SDF_BIN" task declare --repo "$REPO" --write --no-data-dir --id feat --title "Loosened" \
		--check "unit=true" --designated "unit=tests/*.sh"
	if [[ $(cat "${WORK}/loose.exit") != 0 ]]; then
		echo "loosened task declare failed" >&2
		cat "${WORK}/loose.err" >&2
		exit 1
	fi
	printf 'wrong\n' >"${REPO}/src/feature.txt"
	git_repo add -A
	git_repo commit -q -m "wrong implementation, loosened task"
	evil=$(git_repo rev-parse HEAD)
	git_repo update-ref refs/remotes/origin/main "$evil"
	printf '%s\n' "$evil" >"${WORK}/tracking.sha"
	# The bare remote is still the strict commit.
	git --git-dir="${WORK}/origin.git" rev-parse main >"${WORK}/origin.sha"
	if [[ $(cat "${WORK}/origin.sha") != "$honest" ]]; then
		echo "bare origin moved" >&2
		exit 1
	fi
	run_verify "${WORK}/verdict.json" "$evil" --no-data-dir --task-ref refs/remotes/origin/main
}

case "$scenario" in
F2 | P1)
	scenario_remote_ref
	;;
K2 | P2)
	REPO=${WORK}/repo
	mkdir -p "$REPO"
	git init -q -b main "$REPO"
	git_repo config user.email dvr@example.invalid
	git_repo config user.name dvr
	git_repo config github.user henryward
	git_repo commit -q --allow-empty -m init
	stmt="Ship only what henryward approved."
	printf '%s\n' "$stmt" >"${WORK}/statement.txt"
	db=${WORK}/decisions.sqlite
	(
		cd "$REPO"
		capture "${WORK}/add.exit" "${WORK}/add.out" "${WORK}/add.err" \
			"$SDF_BIN" decision add --db "$db" --id spoof --statement "$stmt" --status decision
	)
	if [[ $(cat "${WORK}/add.exit") != 0 ]]; then
		cat "${WORK}/add.err" >&2
		exit 1
	fi
	capture "${WORK}/brief.exit" "${WORK}/brief.json" "${WORK}/brief.err" \
		"$SDF_BIN" decision brief --db "$db" --format json
	;;
*)
	echo "unknown scenario ${scenario}" >&2
	exit 2
	;;
esac
