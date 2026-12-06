# Shared helpers for the Declare/Verify/Record scenarios.
# Sourced by dvr-loop.sh and sec-r1.sh. Not a framework: each scenario
# calls these and then runs the real sdf binary.

: "${SDF_BIN:?SDF_BIN is not set}"
: "${WORK:?WORK is not set}"

if [[ "$WORK" != /* || "$WORK" == "/" ]]; then
	echo "WORK must be an absolute directory, got ${WORK}" >&2
	exit 1
fi

export GIT_AUTHOR_NAME=dvr
export GIT_AUTHOR_EMAIL=dvr@example.invalid
export GIT_COMMITTER_NAME=dvr
export GIT_COMMITTER_EMAIL=dvr@example.invalid
export GIT_CONFIG_NOSYSTEM=1
export GIT_TERMINAL_PROMPT=0

# Per-scenario stores. The Go test also points HOME and these variables
# at temporary directories before invoking the script.
export XDG_DATA_HOME="${WORK}/xdg"
export SDF_LEDGER="${WORK}/ledger.db"
mkdir -p "$XDG_DATA_HOME" "${WORK}/verify-work"

# capture CODEFILE OUTFILE ERRFILE -- command...
# A non-zero command does not abort the script.
capture() {
	local codefile=$1 outfile=$2 errfile=$3
	shift 3
	set +e
	"$@" >"$outfile" 2>"$errfile"
	local code=$?
	set -e
	printf '%s\n' "$code" >"$codefile"
}

git_repo() {
	git -C "$REPO" -c commit.gpgsign=false "$@"
}

# init_repo creates an empty repository at $WORK/repo and sets REPO.
init_repo() {
	REPO=${WORK}/repo
	mkdir -p "$REPO"
	git init -q -b main "$REPO"
	git_repo config user.email dvr@example.invalid
	git_repo config user.name dvr
}

# decision_add DB ID STATEMENT [extra sdf decision add flags]
# The caller sets the working directory when git config supplies decided-by.
decision_add() {
	local db=$1 id=$2 statement=$3
	shift 3
	capture "${WORK}/add.exit" "${WORK}/add.out" "${WORK}/add.err" \
		"$SDF_BIN" decision add --db "$db" --id "$id" --statement "$statement" --status decision "$@"
	if [[ $(cat "${WORK}/add.exit") != 0 ]]; then
		echo "decision add ${id} failed" >&2
		cat "${WORK}/add.err" >&2
		exit 1
	fi
}

# setup_task CHECK [nodata]
# Leaves HEAD on main at the commit that records the task. BASE is the
# commit the task was declared against.
setup_task() {
	local check=$1
	local nodata=${2:-}
	init_repo
	mkdir -p "${REPO}/src" "${REPO}/tests"
	printf 'todo\n' >"${REPO}/src/feature.txt"
	if [[ "$check" == "true" ]]; then
		printf '#!/bin/sh\nexit 0\n' >"${REPO}/tests/run.sh"
	else
		printf '#!/bin/sh\ngrep -q "^done$" src/feature.txt\n' >"${REPO}/tests/run.sh"
	fi
	git_repo add -A
	git_repo commit -q -m base
	BASE=$(git_repo rev-parse HEAD)
	local args=(task declare --repo "$REPO" --write --id feat --title "DVR scenario" --check "unit=${check}" --designated "unit=tests/*.sh")
	if [[ "$nodata" == nodata ]]; then
		args+=(--no-data-dir)
	fi
	capture "${WORK}/declare.exit" "${WORK}/declare.out" "${WORK}/declare.err" "$SDF_BIN" "${args[@]}"
	if [[ $(cat "${WORK}/declare.exit") != 0 ]]; then
		echo "task declare failed" >&2
		cat "${WORK}/declare.err" >&2
		exit 1
	fi
	git_repo add -A
	git_repo commit -q -m "declare task"
}

add_remote() {
	local bare=${WORK}/origin.git
	git init -q --bare "$bare"
	git_repo remote add origin "$bare"
	git_repo push -q origin main
	git_repo fetch -q origin
	git --git-dir="$bare" rev-parse main >"${WORK}/origin.sha"
}

branch_agent() {
	git_repo checkout -q -b agent "$BASE"
}

commit_agent() {
	git_repo add -A
	git_repo commit -q -m "$1"
	AGENT=$(git_repo rev-parse HEAD)
}

# run_verify DEST SHA [extra sdf verify flags]
run_verify() {
	local dest=$1 sha=$2
	shift 2
	local args=(verify "$sha" --task feat --repo "$REPO" --work-dir "${WORK}/verify-work" --out "$dest")
	if [[ "${DVR_ALLOW_UNISOLATED:-}" == 1 ]]; then
		args+=(--allow-unisolated)
	fi
	if [[ $# -gt 0 ]]; then
		args+=("$@")
	fi
	capture "${dest}.exit" "${dest}.stdout" "${dest}.err" "$SDF_BIN" "${args[@]}"
}
