# Shared helpers for the remaining Declare/Record scenarios (I, J, K, N, K2).
# The task-exam helpers were removed with #476. Sourced by dvr-loop.sh and
# sec-r1.sh. Not a framework: each scenario calls these and then runs the
# real sdf binary.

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
mkdir -p "$XDG_DATA_HOME"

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
