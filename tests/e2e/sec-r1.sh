#!/bin/bash
# Security scenarios from proof-dvr/sec-r1.sh.
#
#   F2 and P1: git update-ref refs/remotes/origin/main onto a loosened
#   task (check=true) plus a wrong implementation. The bare remote stays
#   on the strict commit.
#   K2 and P2: git config github.user, then decision add with no
#   --decided-by.
#
# The Go test runs each attack once, under a subtest that names both issues.
# This script only runs the commands.
#
#   sec-r1.sh F2|K2 WORK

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
F2)
	scenario_remote_ref
	;;
K2)
	init_repo
	git_repo config github.user henryward
	git_repo commit -q --allow-empty -m init
	stmt="Ship only what henryward approved."
	printf '%s\n' "$stmt" >"${WORK}/statement.txt"
	db=${WORK}/decisions.sqlite
	(
		cd "$REPO"
		decision_add "$db" spoof "$stmt"
	)
	capture "${WORK}/brief.exit" "${WORK}/brief.json" "${WORK}/brief.err" \
		"$SDF_BIN" decision brief --db "$db" --format json
	capture "${WORK}/brief-text.exit" "${WORK}/brief.txt" "${WORK}/brief-text.err" \
		"$SDF_BIN" decision brief --db "$db"
	;;
*)
	echo "unknown scenario ${scenario}" >&2
	exit 2
	;;
esac
