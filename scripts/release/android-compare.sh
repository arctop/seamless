#!/bin/sh
# Hold a published APK of the phone app to the tagged source: build the
# source again, on this machine, and compare.
#
#   git fetch --tags && git checkout vX.Y.Z
#   scripts/release/android-compare.sh vX.Y.Z seamless-phone_X.Y.Z_android.apk
#
# Anyone can run it, and it needs no key: an APK's signature is a block of its
# own, between the last file and the directory, and it is all that may differ.
# "equal" means that without that block the two are the same bytes. It exits 1
# on any other difference and names the files, keeping both builds to look at.
#
# It says that the APK is the source's, not whose APK it is. That is
# checksums.txt, which the owner signs, and the APK's own signature
# (android/RELEASE.md, "One source, one APK").
#
# Options, before any argument for Gradle (--offline, for one):
#   --commit SHA   the source of this commit instead of the tag's: how
#                  scripts/release/android.sh holds its own APK to a second
#                  build before the tag exists
#   --fence, --mark TEXT, --unpinned   as scripts/release/android-build.sh has
#                  them
#
# It needs what scripts/release/android-build.sh needs. The first run fetches
# the libraries, each held to its sha256 in
# android/gradle/verification-metadata.xml.
set -eu

die() {
	echo "android-compare: $*" >&2
	exit 1
}

ROOT=$(cd "$(dirname "$0")/../.." && pwd)

[ $# -ge 2 ] || die "usage: scripts/release/android-compare.sh vX.Y.Z APK [--commit SHA] [--fence] [--mark TEXT] [--unpinned] [GRADLE-ARGUMENT...]"
TAG=$1
APK=$2
shift 2
COMMIT=refs/tags/$TAG
if [ "${1:-}" = --commit ]; then
	[ $# -ge 2 ] || die "--commit needs a commit"
	COMMIT=$2
	shift 2
fi
[ -f "$APK" ] || die "$APK is not a file"
APK=$(cd "$(dirname "$APK")" && pwd)/$(basename "$APK")
cd "$ROOT"

WORK=$(mktemp -d "${TMPDIR:-/tmp}/seamless-phone-compare.XXXXXX")
trap 'rm -rf "$WORK"' EXIT
trap 'exit 1' INT TERM HUP

# Without lint, a check that writes nothing into the APK and brings a library
# of its own to fetch.
scripts/release/android-build.sh "$TAG" "$COMMIT" "$WORK/build" "$@" -x lintVitalFreeRelease >"$WORK/build.log" 2>&1 || {
	tail -40 "$WORK/build.log" >&2
	die "the source of $TAG did not build here"
}
if ! go run ./cmd/releasekit compare-apk "$APK" "$WORK/build/free-unsigned.apk"; then
	kept=$(mktemp -d "${TMPDIR:-/tmp}/seamless-phone-differs.XXXXXX")
	cp "$APK" "$kept/published.apk"
	cp "$WORK/build/free-unsigned.apk" "$kept/built-here.apk"
	die "$(basename "$APK") is not what $TAG's source builds here. Both are in $kept"
fi
