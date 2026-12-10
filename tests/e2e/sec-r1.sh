#!/bin/bash
# Security scenario K2 (also P2): git config github.user, then decision add
# with no --decided-by.
#
# F2 (also P1) called sdf verify and was removed with #476. The exam's
# coverage lives in internal/verify tests and internal/cli/taskledger_test.go.
#
# The Go test runs the attack once. This script only runs the commands.
#
#   sec-r1.sh K2 WORK

set -euo pipefail

scenario=${1:?scenario}
WORK=${2:?work directory}
HERE=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
# shellcheck source=dvr_lib.sh
source "${HERE}/dvr_lib.sh"

case "$scenario" in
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
