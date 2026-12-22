#!/bin/sh
# host-lock: run a test step under this machine's `gate` host lock, when one is
# declared, so broad test runs on a shared machine take turns.
#
# Why this exists: a run over every package keeps every core busy for minutes
# (about 3,000 CPU-seconds under the race detector). Two or three at once --
# agents in worktrees of their own, another repository's gate -- only slow each
# other, and that load is where timing flakes show up. A Seamless host lock
# (docs-src/concepts/repo-locks.md) queues such runs, but only the ones that
# ask for it, so `make test` and `make test-race` (and so `make check`) ask.
#
# It is opt-in: the lock is taken only when `seam` is on PATH and a host lock
# named gate is declared for this machine. Anywhere else, and in CI (CI or
# GITHUB_ACTIONS set), the step runs exactly as if this script were not here.
# So does a run of one or two packages, which loads no machine.
#
# The lock covers the test step alone: check's static stage runs before it, so
# a hold is as short as the tests are.
#
#   - The lease: `seam lock run` refreshes its hold every quarter of LEASE for
#     as long as the step runs, so LEASE is no limit on the step. It bounds
#     how long the lock stays held after a run is killed outright, and how long
#     the hold outlasts a daemon that stops answering.
#   - Exit 75 is the lock's own failure (no answer from the daemon, or TIMEOUT
#     reached in the queue), and the step has not run: it then runs without the
#     lock, with one warning. The test step never exits 75 itself (`go run`
#     exits 1 whatever its program exited with). Any other status is the
#     step's.
#   - Nesting: inside a `seam lock run` that holds the same lock,
#     SEAMLESS_LOCK_HELD names it, and seam's own run passes through rather than
#     wait for itself. That is seam's to judge, not this script's: it also
#     checks that the run named is an ancestor, so a stale variable never
#     stands in for a hold.
#
# Usage: scripts/host-lock.sh '<go packages>' <command>...
#   GO names the go command that counts the packages (default go).
set -u

LOCK=gate
LEASE=300
TIMEOUT=90m

pkgs=$1
shift

if [ -n "${CI:-}${GITHUB_ACTIONS:-}" ] || ! command -v seam >/dev/null 2>&1; then
	exec "$@"
fi

# A server with repo locks off has no lock to take, which is no fault. Any
# other failure leaves it unknown whether there is one: say so.
if ! locks=$(seam lock list --host 2>&1 </dev/null); then
	case $locks in
	*'does not offer the repo lock tools'*) ;;
	*) echo "host-lock: running without the host's $LOCK lock, if it has one: $(printf '%s\n' "$locks" | head -n 1)" >&2 ;;
	esac
	exec "$@"
fi

# One line per lock: "HOST <machine> gate  free 0/1". A declaration the owner
# has not approved yet is no lock anyone can hold.
if ! printf '%s\n' "$locks" | grep "^HOST [^ ]* $LOCK  " | grep -qv "waits for the owner's approval"; then
	exec "$@"
fi

# A pattern go list cannot read counts as no packages: the step reports it at
# once instead of after a wait. $pkgs is split into its patterns on purpose.
# shellcheck disable=SC2086
if [ "$(${GO:-go} list $pkgs 2>/dev/null | wc -l)" -le 2 ]; then
	exec "$@"
fi

# In the background, so a signal sent to this process alone (make passes a TERM
# on to its recipe, not to the recipe's children) reaches the run, which stops
# the step and releases the lock.
pid=''
sig=''
forward() {
	sig=$1
	if [ -n "$pid" ]; then kill -s "$1" "$pid" 2>/dev/null; fi
}
trap 'forward INT' INT
trap 'forward TERM' TERM
trap 'forward HUP' HUP
seam lock run --host-lock "$LOCK" --lease "$LEASE" --timeout "$TIMEOUT" -- "$@" &
pid=$!
if [ -n "$sig" ]; then forward "$sig"; fi # one that came before pid was set
# A trapped signal ends wait early, with the run still going: wait again.
while :; do
	wait "$pid"
	rc=$?
	kill -0 "$pid" 2>/dev/null || break
done
trap - INT TERM HUP

if [ "$rc" -eq 75 ] && [ -z "$sig" ]; then
	echo "host-lock: the host's $LOCK lock failed (seam lock run says why above), so running without it" >&2
	exec "$@"
fi
exit "$rc"
