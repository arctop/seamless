#!/bin/sh
# Build the phone app of a release, unsigned, from one commit and nothing
# else:
#
#   scripts/release/android-build.sh vX.Y.Z COMMIT DIR [--play] [GRADLE-ARGUMENT...]
#
# It writes DIR/free-unsigned.apk, the APK beside the release; with --play
# also DIR/play-unsigned.aab, Google Play's bundle, and
# DIR/bundletool.classpath, the Android plugin's own bundletool. DIR must not
# exist yet.
#
# scripts/release/android.sh builds a release with it, and
# scripts/release/android-compare.sh what a release is compared with, so the
# two are one build. What makes it repeatable, beside the settings in
# android/app/build.gradle.kts:
#   - the source is the commit's, unpacked into DIR: no file git ignores, no
#     edit, nothing left of an earlier build;
#   - the version comes from the tag (releasekit android-version);
#   - Gradle gets a bare environment, so no variable of yours changes the app
#     or is read by a plugin, and it uses no build cache.
# No key is near it: what it writes is unsigned.
#
# It needs git, go, a JDK (JAVA_HOME) and the Android SDK (ANDROID_HOME) with
# the platform and build tools android/README.md names; by default those that
# Android Studio brings on a Mac.
set -eu

die() {
	echo "android-build: $*" >&2
	exit 1
}

ROOT=$(cd "$(dirname "$0")/../.." && pwd)
cd "$ROOT"

[ $# -ge 3 ] || die "usage: scripts/release/android-build.sh vX.Y.Z COMMIT DIR [--play] [GRADLE-ARGUMENT...]"
TAG=$1
COMMIT=$2
DIR=$3
shift 3
PLAY=
if [ "${1:-}" = --play ]; then
	PLAY=1
	shift
fi
for tool in git go tar; do
	command -v "$tool" >/dev/null 2>&1 || die "needs $tool"
done
JAVA_HOME=${JAVA_HOME:-/Applications/Android Studio.app/Contents/jbr/Contents/Home}
ANDROID_HOME=${ANDROID_HOME:-$HOME/Library/Android/sdk}
[ -x "$JAVA_HOME/bin/java" ] || die "no JDK at $JAVA_HOME (set JAVA_HOME)"
[ -d "$ANDROID_HOME/platforms" ] || die "no Android SDK at $ANDROID_HOME (set ANDROID_HOME)"
COMMIT=$(git rev-parse --verify --quiet "$COMMIT^{commit}") || die "$COMMIT is no commit of this clone (git fetch --tags)"
version=$(go run ./cmd/releasekit android-version -tag "$TAG")
[ ! -e "$DIR" ] || die "$DIR exists; it must not"
mkdir -p "$DIR"
DIR=$(cd "$DIR" && pwd)

git archive --output="$DIR/source.tar" "$COMMIT" android
tar -xf "$DIR/source.tar" -C "$DIR"
rm -f "$DIR/source.tar"

set -- :app:assembleFreeRelease "$@"
[ -z "$PLAY" ] || set -- :app:bundlePlayRelease :app:bundletoolClasspath "$@"
(
	cd "$DIR/android"
	/usr/bin/env -i HOME="$HOME" PATH="$PATH" TMPDIR="${TMPDIR:-/tmp}" LANG=en_US.UTF-8 \
		JAVA_HOME="$JAVA_HOME" ANDROID_HOME="$ANDROID_HOME" ${GRADLE_USER_HOME:+GRADLE_USER_HOME="$GRADLE_USER_HOME"} \
		./gradlew --no-daemon --no-build-cache --console=plain \
		"-Pseamless.phone.version.name=${version% *}" "-Pseamless.phone.version.code=${version#* }" "$@"
)

cp "$DIR/android/app/build/outputs/apk/free/release/app-free-release-unsigned.apk" "$DIR/free-unsigned.apk"
if [ -n "$PLAY" ]; then
	cp "$DIR/android/app/build/outputs/bundle/playRelease/app-play-release.aab" "$DIR/play-unsigned.aab"
	cp "$DIR/android/app/build/bundletool.classpath" "$DIR/bundletool.classpath"
fi
echo "android-build: ${version% *} (version code ${version#* }) from $COMMIT, unsigned, in $DIR" >&2
