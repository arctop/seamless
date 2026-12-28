#!/bin/sh
# Build the phone app of a release, unsigned, from one commit and nothing
# else:
#
#   scripts/release/android-build.sh vX.Y.Z COMMIT DIR [OPTION...] [GRADLE-ARGUMENT...]
#
# It writes DIR/free-unsigned.apk, the APK beside the release. DIR must not
# exist yet. The options, before any argument for Gradle:
#   --play       also write DIR/play-unsigned.aab, Google Play's bundle, and
#                DIR/bundletool.classpath, the Android plugin's own bundletool
#   --fence      run the build in a sandbox (a Mac only; "The fence" below)
#   --mark TEXT  put SEAMLESS_ANDROID_BUILD=TEXT into the build's environment,
#                for the caller to find what the build left running
#   --unpinned   go on, with a warning, where the source names no checksum for
#                Gradle itself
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
# Every library the build uses is held to its sha256 in the source
# (android/gradle/verification-metadata.xml). Gradle, which does that check,
# is held to distributionSha256Sum in android/gradle/wrapper/
# gradle-wrapper.properties, and a source without that line does not build.
# The wrapper compares it when it fetches Gradle, and not again once Gradle is
# unpacked in GRADLE_USER_HOME.
#
# Gradle also reads its home. An init script there is run by every build and
# could change the app, so a home that has one is refused; one with settings
# (gradle.properties) is named. Another GRADLE_USER_HOME is the way out.
#
# The fence is for the machine that also holds the signing keys. A build is
# other people's code, and it runs as you. Behind the fence it, and everything
# it starts, however it hides, writes only into DIR and GRADLE_USER_HOME; reads
# no file under /Users, /Volumes or the temporary folders but those two, the
# SDK and the JDK; opens no terminal and no smart card (a YubiKey's keys for
# signing files are one); and cannot signal another process, attach to it or
# read its arguments and environment. The network stays open to it, and Apple
# calls the tool, sandbox-exec, deprecated.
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

[ $# -ge 3 ] || die "usage: scripts/release/android-build.sh vX.Y.Z COMMIT DIR [--play] [--fence] [--mark TEXT] [--unpinned] [GRADLE-ARGUMENT...]"
TAG=$1
COMMIT=$2
DIR=$3
shift 3
PLAY=
FENCE=
MARK=
UNPINNED=
while [ $# -gt 0 ]; do
	case $1 in
	--play) PLAY=1 ;;
	--fence) FENCE=1 ;;
	--mark)
		[ $# -ge 2 ] || die "--mark needs a text"
		MARK=$2
		shift
		;;
	--unpinned) UNPINNED=1 ;;
	*) break ;;
	esac
	shift
done
for tool in git go tar; do
	command -v "$tool" >/dev/null 2>&1 || die "needs $tool"
done
JAVA_HOME=${JAVA_HOME:-/Applications/Android Studio.app/Contents/jbr/Contents/Home}
ANDROID_HOME=${ANDROID_HOME:-$HOME/Library/Android/sdk}
GRADLE_USER_HOME=${GRADLE_USER_HOME:-$HOME/.gradle}
[ -x "$JAVA_HOME/bin/java" ] || die "no JDK at $JAVA_HOME (set JAVA_HOME)"
[ -d "$ANDROID_HOME/platforms" ] || die "no Android SDK at $ANDROID_HOME (set ANDROID_HOME)"
[ -z "$FENCE" ] || [ -x /usr/bin/sandbox-exec ] || die "no /usr/bin/sandbox-exec here, so no --fence"
COMMIT=$(git rev-parse --verify --quiet "$COMMIT^{commit}") || die "$COMMIT is no commit of this clone (git fetch --tags)"
version=$(go run ./cmd/releasekit android-version -tag "$TAG")
[ ! -e "$DIR" ] || die "$DIR exists; it must not"
mkdir -p "$DIR" "$GRADLE_USER_HOME"
# Real paths: the fence knows no links.
DIR=$(cd "$DIR" && pwd -P)
GRADLE_USER_HOME=$(cd "$GRADLE_USER_HOME" && pwd -P)
for script in "$GRADLE_USER_HOME"/init.gradle "$GRADLE_USER_HOME"/init.gradle.kts "$GRADLE_USER_HOME"/init.d/*.gradle "$GRADLE_USER_HOME"/init.d/*.gradle.kts; do
	[ ! -e "$script" ] || die "$script would run in this build and could change the app (set GRADLE_USER_HOME to a folder without one)"
done
[ ! -e "$GRADLE_USER_HOME/gradle.properties" ] ||
	echo "android-build: note: $GRADLE_USER_HOME/gradle.properties is yours, and Gradle reads it" >&2

git archive --output="$DIR/source.tar" "$COMMIT" android
tar -xf "$DIR/source.tar" -C "$DIR"
rm -f "$DIR/source.tar"

if ! grep -Eq '^distributionSha256Sum=[0-9a-f]{64}$' "$DIR/android/gradle/wrapper/gradle-wrapper.properties"; then
	missing="android/gradle/wrapper/gradle-wrapper.properties has no distributionSha256Sum, so nothing holds Gradle itself to a checksum (android/RELEASE.md, 'The tools')"
	[ -n "$UNPINNED" ] || die "$missing"
	echo "android-build: warning: $missing" >&2
fi

mkdir "$DIR/tmp" "$DIR/android-user"
set -- :app:assembleFreeRelease "$@"
[ -z "$PLAY" ] || set -- :app:bundlePlayRelease :app:bundletoolClasspath "$@"
# Kotlin compiles in Gradle's own process: its daemon would stay for hours.
set -- ./gradlew --no-daemon --no-build-cache --console=plain -Pkotlin.compiler.execution.strategy=in-process \
	"-Pseamless.phone.version.name=${version% *}" "-Pseamless.phone.version.code=${version#* }" "$@"
if [ -n "$FENCE" ]; then
	cat >"$DIR/fence.sb" <<'EOF'
(version 1)
(allow default)
(deny file-write* (subpath "/"))
(allow file-write* (subpath (param "DIR")) (subpath (param "GRADLE")) (literal "/dev/null") (literal "/dev/zero"))
(deny file-read-data (subpath "/Users") (subpath "/Volumes") (subpath "/private/var/folders") (subpath "/private/tmp"))
(allow file-read-data (subpath (param "DIR")) (subpath (param "GRADLE")) (subpath (param "SDK")) (subpath (param "JDK")))
(deny file-read-data (regex #"^/dev/tty"))
(deny signal)
(allow signal (target self))
(allow signal (target same-sandbox))
(deny process-info*)
(allow process-info* (target self))
(allow process-info* (target same-sandbox))
(deny sysctl-read (sysctl-name-prefix "kern.procargs"))
(deny mach-priv-task-port)
(deny job-creation)
(deny appleevent-send)
(deny lsopen)
(deny mach-lookup (global-name-regex #"^com\.apple\.(pasteboard|SecurityServer|securityd|ctk|CryptoTokenKit)"))
(deny network-outbound (remote unix-socket))
(allow network-outbound (literal "/private/var/run/mDNSResponder"))
EOF
	set -- /usr/bin/sandbox-exec -D "DIR=$DIR" -D "GRADLE=$GRADLE_USER_HOME" \
		-D "SDK=$(cd "$ANDROID_HOME" && pwd -P)" -D "JDK=$(cd "$JAVA_HOME" && pwd -P)" -f "$DIR/fence.sb" "$@"
fi
(
	cd "$DIR/android"
	/usr/bin/env -i HOME="$HOME" PATH="$PATH" TMPDIR="$DIR/tmp" LANG=en_US.UTF-8 \
		JAVA_HOME="$JAVA_HOME" JAVA_TOOL_OPTIONS="-Djava.io.tmpdir=\"$DIR/tmp\"" \
		ANDROID_HOME="$ANDROID_HOME" ANDROID_USER_HOME="$DIR/android-user" GRADLE_USER_HOME="$GRADLE_USER_HOME" \
		${MARK:+SEAMLESS_ANDROID_BUILD="$MARK"} "$@" </dev/null
)

cp "$DIR/android/app/build/outputs/apk/free/release/app-free-release-unsigned.apk" "$DIR/free-unsigned.apk"
if [ -n "$PLAY" ]; then
	cp "$DIR/android/app/build/outputs/bundle/playRelease/app-play-release.aab" "$DIR/play-unsigned.aab"
	cp "$DIR/android/app/build/bundletool.classpath" "$DIR/bundletool.classpath"
fi
echo "android-build: ${version% *} (version code ${version#* }) from $COMMIT, unsigned, in $DIR" >&2
