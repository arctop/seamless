#!/bin/sh
# The phone app's part of a release, on the owner's Mac, before
# scripts/release/macos.sh: build the APK that goes beside the release and
# Google Play's bundle from the release's commit, hold the APK to a second
# build, sign each with its own key, check what came out, and put it on the
# tag's draft release, where macos.sh writes it into the signed tag's
# manifest like every macOS asset.
#
#   scripts/release/android.sh vX.Y.Z             the release
#   scripts/release/android.sh vX.Y.Z --dry-run   the same with throwaway keys, up to the draft;
#                                                 it asks GitHub nothing
#
# A dry run also takes:
#   -Pseamless.phone.id.play=ID -Pseamless.phone.id.free=ID -Pseamless.phone.name=NAME
#               names to try with, while android/gradle.properties holds
#               placeholders: no release build starts with one (checkNames)
#   --no-lint   leave Gradle's lint out, where its library cannot be fetched
# and it goes on, with a warning, where Gradle has no checksum yet or this Mac
# has no sandbox-exec. Both take --offline and --max-workers=N, for Gradle.
#
# The release, in order (scripts/release/README.md, android/RELEASE.md):
#   1. this script
#   2. scripts/release/macos.sh vX.Y.Z, which takes the app over from
#      dist/android-<version>/ (releasekit android-handover), names it in the
#      tag's manifest, and tags
#   3. the rest as ever: release.yml holds the draft to the tag's manifest,
#      checksums.txt lists the APK, and the owner's hardware key signs that
#   4. once the release is published, the owner uploads
#      dist/android-<version>/play/*.aab to a Google Play test track by hand.
#      The bundle is no asset of the release: no phone can install one
#
# Three keys, none in the repository, none on CI, each in a PKCS12 key store:
#   apk           signs the APK beside the release: a phone's proof that an
#                 update is this project's. It cannot be replaced
#   upload        signs the bundle for Google Play, which checks who uploads
#                 and signs what phones install with a key Google holds
#   transparency  signs a list of the bundle's code (code transparency), so
#                 that Google's copy can be held to what was uploaded. Google
#                 never holds it
#
# Where they are comes from the environment, or else from the settings file:
#   SEAMLESS_ANDROID_CONF   the settings file (default
#                           ~/.config/seamless-release/android.conf), lines of
#                           KEY.store=, KEY.alias= and KEY.cert=, for KEY in
#                           apk, upload and transparency
#   SEAMLESS_ANDROID_<KEY>_STORE   the key store; a name without a slash in
#                                  front is beside the settings file
#   SEAMLESS_ANDROID_<KEY>_ALIAS   the key's alias in it
#   SEAMLESS_ANDROID_<KEY>_CERT    the SHA-256 of its certificate: what a
#                                  release is held to, so a wrong store stops
#                                  the release
#   SEAMLESS_ANDROID_GRADLE_HOME   a release's own Gradle home (default
#                                  ~/.gradle-seamless-release), so that Gradle
#                                  itself was fetched under its checksum
#
# The build runs as you, and it is other people's code. What keeps it from the
# keys:
#   - both builds run in a sandbox (android-build.sh --fence), which reads
#     neither the key stores nor this script's files, whatever is left of it;
#   - the passwords are asked for on the terminal, and only after both builds
#     have ended and the comparison has passed;
#   - before that, and again before each signature, this looks for processes
#     the builds left running, and stops with their names if there is one;
#   - a password is in this shell and in the pipe to the tool that needs it: in
#     no file, on no command line, in no environment, in no log; and the Java
#     that reads it lets no debugger or other Java attach.
# What it does not keep out is anything else that runs as you
# (android/RELEASE.md, "The build and the keys").
#
# Its output goes to dist/android-<version>/ (dist/ is ignored).
set -eu

die() {
	echo "android: $*" >&2
	exit 1
}
say() {
	echo "android: $*" >&2
}

ROOT=$(cd "$(dirname "$0")/../.." && pwd)
cd "$ROOT"

usage="usage: scripts/release/android.sh vX.Y.Z [--dry-run [--no-lint] [-Pseamless.phone.NAME=VALUE...]] [--offline] [--max-workers=N]"
[ $# -ge 1 ] || die "$usage"
TAG=$1
shift
DRY=
NOLINT=
ID_PLAY=
ID_FREE=
NAMES=
# What is left in "$@" is Gradle's.
for arg in "$@"; do
	shift
	case $arg in
	--dry-run) DRY=1 ;;
	--no-lint) NOLINT=1 ;;
	--offline | --max-workers=*) set -- "$@" "$arg" ;;
	-Pseamless.phone.id.play=* | -Pseamless.phone.id.free=* | -Pseamless.phone.name=*)
		NAMES=1
		case $arg in
		-Pseamless.phone.id.play=*) ID_PLAY=${arg#*=} ;;
		-Pseamless.phone.id.free=*) ID_FREE=${arg#*=} ;;
		esac
		set -- "$@" "$arg"
		;;
	*) die "unknown option $arg; $usage" ;;
	esac
done
[ -n "$DRY" ] || [ -z "$NAMES" ] || die "a release takes its names from android/gradle.properties alone; -P only with --dry-run"
[ -n "$DRY" ] || [ -z "$NOLINT" ] || die "a release passes lint; --no-lint only with --dry-run"

# --- preflight -------------------------------------------------------------
[ "$(uname -s)" = Darwin ] || die "the release is built on the owner's Mac"
for tool in git go tar shasum; do
	command -v "$tool" >/dev/null 2>&1 || die "needs $tool"
done
export JAVA_HOME="${JAVA_HOME:-/Applications/Android Studio.app/Contents/jbr/Contents/Home}"
export ANDROID_HOME="${ANDROID_HOME:-$HOME/Library/Android/sdk}"
for tool in java keytool jarsigner; do
	[ -x "$JAVA_HOME/bin/$tool" ] || die "no $tool in $JAVA_HOME/bin (set JAVA_HOME)"
done
# The build tools android/README.md names. apksigner writes the signature and
# reads it again; aapt2 reads the finished APK as Android does.
BT=$ANDROID_HOME/build-tools/36.0.0
for tool in apksigner aapt2 zipalign; do
	[ -x "$BT/$tool" ] || die "no $tool in $BT (set ANDROID_HOME, and install build-tools;36.0.0)"
done

# The build and the keys (above). A dry run says what is missing and goes on.
wanted() {
	[ -n "$DRY" ] || die "$1"
	say "warning (dry run): $1"
}
UNPINNED=
git show HEAD:android/gradle/wrapper/gradle-wrapper.properties | grep -Eq '^distributionSha256Sum=[0-9a-f]{64}$' || {
	wanted "android/gradle/wrapper/gradle-wrapper.properties has no distributionSha256Sum, so nothing holds Gradle itself to a checksum (android/RELEASE.md, 'The tools')"
	UNPINNED=1
}
FENCE=1
/usr/bin/sandbox-exec -p '(version 1)(allow default)' /usr/bin/true 2>/dev/null || {
	wanted "/usr/bin/sandbox-exec does not work here, so nothing keeps the build from the key stores (android/RELEASE.md, 'The build and the keys')"
	FENCE=
}
[ -n "$DRY" ] || export GRADLE_USER_HOME="${SEAMLESS_ANDROID_GRADLE_HOME:-$HOME/.gradle-seamless-release}"
GRADLE_USER_HOME=${GRADLE_USER_HOME:-$HOME/.gradle}
[ -n "$DRY" ] || [ ! -e "$GRADLE_USER_HOME/gradle.properties" ] ||
	die "$GRADLE_USER_HOME/gradle.properties would change the build; a release's Gradle home holds no settings"
# Java takes options from these, the signing tools' too.
unset JAVA_TOOL_OPTIONS _JAVA_OPTIONS JDK_JAVA_OPTIONS CLASSPATH

umask 077
WORK=$(mktemp -d "${TMPDIR:-/tmp}/seamless-android.XXXXXX")
asking=
group=
finish() {
	[ -z "$asking" ] || stty echo </dev/tty 2>/dev/null || true
	if [ -n "$group" ]; then
		say "stopping the build (process group $group)"
		kill -TERM "-$group" 2>/dev/null || true
	fi
	rm -rf "$WORK"
}
trap finish EXIT
trap 'exit 1' INT TERM HUP

go build -o "$WORK/releasekit" ./cmd/releasekit
RK=$WORK/releasekit
version=$("$RK" android-version -tag "$TAG")
VERSION=${version% *}
APK=seamless-phone_${VERSION}_android.apk
CERT=seamless-phone_${VERSION}_play-transparency.pem
BUNDLE=seamless-phone_${VERSION}_play.aab

[ -z "$(git status --porcelain --untracked-files=normal)" ] ||
	die "the working tree is not clean, and the build is HEAD's, not your edits'"
HEAD=$(git rev-parse HEAD)

# The application ids, as the release's commit has them.
named() {
	git show "HEAD:android/gradle.properties" | sed -n "s/^seamless\.phone\.$1=//p"
}
ID_PLAY=${ID_PLAY:-$(named id.play)}
ID_FREE=${ID_FREE:-$(named id.free)}
for id in "$ID_PLAY" "$ID_FREE"; do
	case $id in
	'' | com.example* | *placeholder*)
		die "the owner has not chosen the app's names: android/gradle.properties still says ${id:-nothing}. There is no phone app in a release until then, and scripts/release/macos.sh makes the release without it"
		;;
	esac
done
[ "$ID_PLAY" != "$ID_FREE" ] || die "the two builds have one application id, $ID_PLAY: Google signs one and the project the other, and a phone takes no update across that"

REPO=
DRAFT_ID=
if [ -z "$DRY" ]; then
	command -v gh >/dev/null 2>&1 || die "needs gh"
	REPO=$(gh repo view --json nameWithOwner --jq .nameWithOwner)
	json_version=$(git show HEAD:server.json | sed -n 's/^ *"version": *"\([^"]*\)".*/\1/p' | head -1)
	[ "$json_version" = "$VERSION" ] ||
		die "HEAD's server.json is version ${json_version:-none}, not $VERSION: land the prep commit (docs: prepare $TAG), pull main and run again"
	git fetch --quiet origin main
	git merge-base --is-ancestor "$HEAD" origin/main || die "HEAD ($HEAD) is not on origin/main"
	[ -z "$(git ls-remote --tags origin "refs/tags/$TAG")" ] || die "$TAG is already on origin"
	! git rev-parse -q --verify "refs/tags/$TAG" >/dev/null ||
		die "a local tag $TAG exists, and its manifest cannot take the app any more: git tag -d $TAG, run this, then scripts/release/macos.sh"
	# The app's CI runs on a change to the app alone (.github/workflows/android.yml),
	# so what counts is a green run on main that holds the last such change.
	touched=$(git log -1 --format=%H HEAD -- android internal/phonemsg/testdata internal/ownerapi/golden internal/push/testdata .github/workflows/android.yml)
	gh run list --repo "$REPO" --workflow Android --branch main --limit 100 --json headSha,conclusion \
		--jq '.[] | select(.conclusion == "success") | .headSha' >"$WORK/green.txt"
	green=
	while IFS= read -r sha; do
		if git merge-base --is-ancestor "$touched" "$sha" 2>/dev/null && git merge-base --is-ancestor "$sha" "$HEAD" 2>/dev/null; then
			green=$sha
			break
		fi
	done <"$WORK/green.txt"
	[ -n "$green" ] || die "the Android workflow has no green run on main that holds $touched, the last change to the app"

	# The tag's draft: none yet, or an earlier run's (macos.sh's own rule).
	existing=$(gh api "repos/$REPO/releases" --paginate --jq '.[] | [.id, .tag_name, .draft, .name] | @tsv' |
		awk -F '\t' -v t="$TAG" '$2 == t')
	case $(printf '%s' "$existing" | grep -c . || true) in
	0) ;;
	1)
		[ "$(printf '%s\n' "$existing" | cut -f3)" = true ] || die "the release $TAG is already published"
		[ "$(printf '%s\n' "$existing" | cut -f4)" = "$TAG" ] || die "the draft for $TAG is not titled $TAG, so goreleaser would not find it"
		DRAFT_ID=$(printf '%s\n' "$existing" | cut -f1)
		;;
	*) die "several releases carry the tag $TAG" ;;
	esac
fi

# --- the three keys: where they are --------------------------------------------
CONF=${SEAMLESS_ANDROID_CONF:-$HOME/.config/seamless-release/android.conf}
# setting KEY WHAT: from the environment, else from the settings file, which is
# read and never run.
setting() {
	name=SEAMLESS_ANDROID_$(printf '%s_%s' "$1" "$2" | tr '[:lower:]' '[:upper:]')
	value=$(printenv "$name" || true)
	if [ -z "$value" ] && [ -f "$CONF" ]; then
		value=$(sed -n "s/^$1\.$2=//p" "$CONF" | head -1)
	fi
	printf '%s' "$value"
}
# find_key KEY: leaves <KEY>.store, .alias and .cert in $WORK, and opens
# nothing.
find_key() {
	store=$(setting "$1" store)
	alias=$(setting "$1" alias)
	cert=$(setting "$1" cert | tr -d ': ' | tr '[:upper:]' '[:lower:]')
	[ -n "$store" ] && [ -n "$alias" ] && [ -n "$cert" ] ||
		die "the $1 key is not set up: $1.store, $1.alias and $1.cert in $CONF (android/RELEASE.md, 'Three keys')"
	case $store in
	/*) ;;
	*) store=$(dirname "$CONF")/$store ;;
	esac
	[ -f "$store" ] || die "no $1 key store at $store"
	[ ! -L "$store" ] || die "$store is a link; name the key store itself"
	store=$(cd "$(dirname "$store")" && pwd -P)/$(basename "$store")
	# The build may read some folders, and none of the rest of /Users and
	# /Volumes.
	for open in "$ROOT" "$GRADLE_USER_HOME" "$ANDROID_HOME" "$JAVA_HOME"; do
		[ ! -d "$open" ] || open=$(cd "$open" && pwd -P)
		case $store in
		"$open"/*) die "the $1 key store is in $open, among what the build is made of; move it out" ;;
		esac
	done
	case $store in
	/Users/* | /Volumes/*) ;;
	*) [ -n "$DRY" ] || die "$store is neither under /Users nor under /Volumes, where the build can read nothing; move it" ;;
	esac
	[ -z "$(find "$store" -perm +077)" ] || die "others on this Mac can read $store: chmod 600 it"
	echo "$store" >"$WORK/$1.store"
	echo "$alias" >"$WORK/$1.alias"
	echo "$cert" >"$WORK/$1.cert"
}
find_keys() {
	find_key apk
	find_key upload
	find_key transparency
	# One key in two of the places would tie Google Play's build to the project's
	# own, or let whoever may upload also vouch for what was uploaded.
	[ "$(sort -u "$WORK/apk.cert" "$WORK/upload.cert" "$WORK/transparency.cert" | grep -c .)" -eq 3 ] ||
		die "apk, upload and transparency must be three keys, and two of them are one"
}
# A dry run makes its keys later, when nothing of the build is left.
[ -n "$DRY" ] || find_keys

OUT=$ROOT/dist/android-$VERSION
[ -z "$DRY" ] || OUT=$ROOT/dist/android-$VERSION-dry-run
rm -rf "$OUT"
mkdir -p "$OUT/assets" "$OUT/play" "$OUT/checks"

# --- what a build leaves running -------------------------------------------------
# Three ways to know a process of a build: it is in the build's process group,
# it came from a process that was (looked at once a second), or it carries the
# build's mark in its environment. A program that means to hide gets past all
# three; the sandbox it is still in is what holds that one.
# random: 64 hex digits nobody can guess.
random() {
	head -c 64 /dev/urandom | shasum -a 256 | cut -d' ' -f1
}
MARK=$(random)
printf 'SEAMLESS_ANDROID_BUILD=%s\n' "$MARK" >"$WORK/mark"
: >"$WORK/came"
# came GROUP: add to $WORK/came, as "pid start", what now belongs to a build.
came() {
	LC_ALL=C ps -axo pid=,ppid=,pgid=,lstart= >"$WORK/ps"
	awk -v group="$1" '
		FILENAME == ARGV[1] { known[$0] = 1; next }
		{
			id[$1] = $1 " " $4 " " $5 " " $6 " " $7 " " $8
			parent[$1] = $2
			if ($3 == group) known[id[$1]] = 1
		}
		END {
			do {
				more = 0
				for (p in id)
					if (!(id[p] in known) && (parent[p] in id) && (id[parent[p]] in known)) {
						known[id[p]] = 1
						more = 1
					}
			} while (more)
			for (k in known) print k
		}' "$WORK/came" "$WORK/ps" >"$WORK/came.new"
	mv "$WORK/came.new" "$WORK/came"
}
# watched LOG COMMAND...: run a build in a process group of its own.
watched() {
	log=$1
	shift
	set -m
	"$@" >"$log" 2>&1 </dev/null &
	group=$!
	set +m
	while :; do
		came "$group"
		case $(ps -o stat= -p "$group" || true) in
		'' | Z*) break ;;
		esac
		sleep 1
	done
	status=0
	wait "$group" || status=$?
	came "$group"
	last=$group
	group=
	return "$status"
}
# left: the processes of a build that still run, as ps shows them.
left() {
	came "$last"
	LC_ALL=C ps -axo pid=,stat=,lstart= >"$WORK/ps"
	{
		awk '
			FILENAME == ARGV[1] { known[$0] = 1; next }
			$2 !~ /^Z/ && (($1 " " $3 " " $4 " " $5 " " $6 " " $7) in known) { print $1 }' "$WORK/came" "$WORK/ps"
		ps -axwwE -o pid=,command= | awk '
			FILENAME == ARGV[1] { mark = $0; next }
			index($0, mark) { print $1 }' "$WORK/mark" -
	} | sort -un | while read -r pid; do
		LC_ALL=C ps -ww -o pid=,lstart=,command= -p "$pid" || true
	done
}
# nothing_left WHAT: before WHAT, nothing of a build may run. A process that is
# ending has 15 seconds to do so, and none is ended from here.
nothing_left() {
	tries=15
	while :; do
		left >"$WORK/left"
		[ -s "$WORK/left" ] || return 0
		tries=$((tries - 1))
		if [ "$tries" -eq 0 ]; then
			say "still running, and started by the build (pid, start, command):"
			cut -c 1-300 "$WORK/left" | sed 's/^/android:   /' >&2
			die "no $1 while a process of the build runs. Find out what it is, end it yourself (kill PID), and run this again"
		fi
		sleep 1
	done
}

# quiet: a tool whose words matter only when it fails.
quiet() {
	"$@" >"$OUT/checks/tool.log" 2>&1 || {
		sed 's/^/android:   /' "$OUT/checks/tool.log" >&2
		die "$(basename "$1") failed"
	}
}

# --- build -------------------------------------------------------------------------
say "$TAG from $HEAD: $ID_FREE and $ID_PLAY, version code ${version#* }$([ -n "$DRY" ] && echo ', dry run' || true)"
if [ -n "$NOLINT" ]; then
	say "warning (dry run): without lint"
	set -- "$@" -x lintVitalPlayRelease -x lintVitalFreeRelease
fi
say "building (the log is $OUT/build.log)"
watched "$OUT/build.log" scripts/release/android-build.sh "$TAG" "$HEAD" "$WORK/build" --play \
	${FENCE:+--fence} --mark "$MARK" ${UNPINNED:+--unpinned} "$@" || {
	grep -A 12 '^\* What went wrong' "$OUT/build.log" >&2 || tail -40 "$OUT/build.log" >&2
	die "the build failed ($OUT/build.log)"
}
# From here on only these copies count, in a folder no build can write to.
mkdir "$WORK/built"
cp "$WORK/build/free-unsigned.apk" "$WORK/build/play-unsigned.aab" "$WORK/build/bundletool.classpath" "$WORK/built/"

# --- one source, one APK: the command anyone can run (android-compare.sh),
# against a second build in another folder.
say "building again, to compare"
watched "$OUT/checks/compare.txt" scripts/release/android-compare.sh "$TAG" "$WORK/built/free-unsigned.apk" --commit "$HEAD" \
	${FENCE:+--fence} --mark "$MARK" ${UNPINNED:+--unpinned} "$@" || {
	tail -40 "$OUT/checks/compare.txt" >&2
	die "the source does not build the same APK twice"
}
say "$APK, unsigned: $(grep '^equal ' "$OUT/checks/compare.txt")"

# bundletool is the one the Android plugin brings, on the plugins' own
# classpath, in a Gradle home the build can write to. It is handed a password,
# so what runs is a copy, each jar held to the checksum the commit has for it.
git show HEAD:android/gradle/verification-metadata.xml >"$WORK/verification-metadata.xml"
"$RK" bundletool-jars -metadata "$WORK/verification-metadata.xml" -classpath "$WORK/built/bundletool.classpath" \
	-out "$WORK/bundletool" >"$WORK/bundletool.classpath" || die "no bundletool to sign the bundle's code with"

# --- the three keys: open them -------------------------------------------------------
# The signing tools, without the wrapper scripts that would take another Java,
# and closed to a debugger or another Java that wants to attach.
closed=-XX:+DisableAttachMechanism
apksigner() { "$JAVA_HOME/bin/java" "$closed" -Duser.language=en -jar "$BT/lib/apksigner.jar" "$@"; }
keytool() { "$JAVA_HOME/bin/keytool" "-J$closed" -J-Duser.language=en "$@"; }
jarsigner() { "$JAVA_HOME/bin/jarsigner" "-J$closed" -J-Duser.language=en "$@"; }
bundletool() {
	"$JAVA_HOME/bin/java" "$closed" -Duser.language=en -cp "$(cat "$WORK/bundletool.classpath")" \
		com.android.tools.build.bundletool.BundleToolMain "$@"
}
# password KEY: a key store's password, for a pipe to a tool's stdin and
# nothing else. printf is the shell's own, so no process has it as an argument.
password() {
	eval "printf '%s\n' \"\$password_$1\""
}
# A variable that came with the environment would go on into every tool's.
unset secret password_apk password_upload password_transparency

nothing_left "password is asked for"
if [ -n "$DRY" ]; then
	# Throwaway keys, gone when this ends. Nothing signed with them is the
	# project's, which is why a dry run's folder has another name.
	CONF=$WORK/android.conf
	unset SEAMLESS_ANDROID_APK_STORE SEAMLESS_ANDROID_APK_ALIAS SEAMLESS_ANDROID_APK_CERT
	unset SEAMLESS_ANDROID_UPLOAD_STORE SEAMLESS_ANDROID_UPLOAD_ALIAS SEAMLESS_ANDROID_UPLOAD_CERT
	unset SEAMLESS_ANDROID_TRANSPARENCY_STORE SEAMLESS_ANDROID_TRANSPARENCY_ALIAS SEAMLESS_ANDROID_TRANSPARENCY_CERT
	for key in apk upload transparency; do
		secret=$(random)
		eval "password_$key=\$secret"
		# keytool asks for a new password twice.
		{ password "$key" && password "$key"; } | keytool -genkeypair -keystore "$WORK/$key.p12" -storetype PKCS12 \
			-alias "$key" -keyalg RSA -keysize 4096 -sigalg SHA256withRSA -validity 2 -dname "CN=Dry run - not a release" \
			>"$WORK/tool.log" 2>&1 || die "no throwaway $key key: $(cat "$WORK/tool.log")"
		password "$key" | keytool -exportcert -keystore "$WORK/$key.p12" -storetype PKCS12 -alias "$key" \
			-file "$WORK/$key.der" >/dev/null 2>&1 || die "the throwaway $key key does not open"
		printf '%s.store=%s.p12\n%s.alias=%s\n%s.cert=%s\n' "$key" "$key" "$key" "$key" "$key" \
			"$(shasum -a 256 "$WORK/$key.der" | cut -d' ' -f1)" >>"$CONF"
	done
	say "dry run: three throwaway keys, no draft"
	find_keys
fi

# open_key KEY: ask for its password, and hold it to the digest that is
# expected of it.
open_key() {
	store=$(cat "$WORK/$1.store")
	alias=$(cat "$WORK/$1.alias")
	for try in 1 2 3; do
		if [ -z "$DRY" ]; then
			[ -r /dev/tty ] || die "no terminal to ask for a password on: a release is an attended step"
			# Silent before it asks: a password pasted at once is not shown either.
			asking=1
			stty -echo </dev/tty
			printf 'android: password of the %s key store: ' "$1" >/dev/tty
			IFS= read -r secret </dev/tty || true
			stty echo </dev/tty
			asking=
			echo >/dev/tty
			eval "password_$1=\$secret"
		fi
		if password "$1" | keytool -exportcert -keystore "$store" -storetype PKCS12 -alias "$alias" -file "$WORK/$1.der" >/dev/null 2>&1; then
			break
		fi
		[ -z "$DRY" ] && [ "$try" -lt 3 ] ||
			die "the $1 key store does not open: another password, or no key called $alias in $store"
		say "the $1 key store does not open with that; once more"
	done
	secret=
	got=$(shasum -a 256 "$WORK/$1.der" | cut -d' ' -f1)
	[ "$got" = "$(cat "$WORK/$1.cert")" ] || die "$store holds a certificate $got, and $1.cert expects $(cat "$WORK/$1.cert")"
}
open_key apk
open_key upload
open_key transparency

# --- the APK beside the release --------------------------------------------------
# Schemes v2 and v3: the app starts at Android 11, which reads both, and the
# old one (v1) would put files of its own into the APK. The alignment is kept
# as it was built, so that the signature is all that is added.
nothing_left "signature"
password apk | quiet apksigner sign --ks "$(cat "$WORK/apk.store")" --ks-type PKCS12 --ks-key-alias "$(cat "$WORK/apk.alias")" \
	--ks-pass stdin \
	--v1-signing-enabled false --v2-signing-enabled true --v3-signing-enabled true --v4-signing-enabled false \
	--alignment-preserved true --debuggable-apk-permitted false \
	--out "$OUT/assets/$APK" "$WORK/built/free-unsigned.apk"
password_apk=
"$RK" compare-apk "$OUT/assets/$APK" "$WORK/built/free-unsigned.apk" >"$OUT/checks/signed.txt" ||
	die "signing changed more of $APK than its signature"
quiet "$BT/zipalign" -c -P 16 4 "$OUT/assets/$APK"
apksigner verify --verbose --print-certs --min-sdk-version 24 "$OUT/assets/$APK" \
	>"$OUT/checks/apk-signature.txt" 2>"$OUT/checks/tool.log" || die "$APK does not verify ($OUT/checks/tool.log)"
"$BT/aapt2" dump badging "$OUT/assets/$APK" >"$OUT/checks/apk-badging.txt"
"$RK" check-apk -tag "$TAG" -id "$ID_FREE" -cert "$(cat "$WORK/apk.cert")" -permissions android/store/permissions.txt \
	-badging "$OUT/checks/apk-badging.txt" -signature "$OUT/checks/apk-signature.txt" >"$OUT/checks/apk.txt" ||
	die "$APK is not the release's app"
say "$APK: $(cat "$OUT/checks/apk.txt")"

# --- Google Play's bundle -----------------------------------------------------------
# First its code, with the transparency key; then the whole file, with the
# upload key.
nothing_left "signature"
password transparency | bundletool add-transparency --bundle="$WORK/built/play-unsigned.aab" --output="$WORK/transparent.aab" \
	--ks="$(cat "$WORK/transparency.store")" --ks-key-alias="$(cat "$WORK/transparency.alias")" \
	--ks-pass=file:/dev/stdin --dex-merging-choice=reject >"$OUT/checks/tool.log" 2>&1 || {
	sed 's/^/android:   /' "$OUT/checks/tool.log" >&2
	die "bundletool did not sign the bundle's code"
}
password_transparency=
nothing_left "signature"
password upload | quiet jarsigner -keystore "$(cat "$WORK/upload.store")" -storetype PKCS12 \
	-sigalg SHA256withRSA -digestalg SHA-256 \
	-signedjar "$OUT/play/$BUNDLE" "$WORK/transparent.aab" "$(cat "$WORK/upload.alias")"
password_upload=

# From here on the certificates are enough: no key store is opened again. The
# three tools below end with success on a bundle that nobody signed, or that
# another key did: it is their words that count.
quiet keytool -importcert -noprompt -keystore "$WORK/upload-certificate.p12" -storetype PKCS12 \
	-storepass no-secret -alias upload -file "$WORK/upload.der"
jarsigner -verify -strict -keystore "$WORK/upload-certificate.p12" -storetype PKCS12 \
	-storepass no-secret "$OUT/play/$BUNDLE" upload >"$OUT/checks/tool.log" 2>&1 &&
	grep -q '^jar verified\.$' "$OUT/checks/tool.log" || die "$BUNDLE does not verify with the upload key ($OUT/checks/tool.log)"
keytool -printcert -rfc -file "$WORK/transparency.der" >"$OUT/assets/$CERT"
bundletool check-transparency --mode=bundle --bundle="$OUT/play/$BUNDLE" --transparency-key-certificate="$OUT/assets/$CERT" \
	>"$OUT/checks/transparency.txt" 2>"$OUT/checks/tool.log" || die "$BUNDLE carries no code transparency ($OUT/checks/tool.log)"
grep -q '^Code transparency signature verified for the provided code transparency key certificate\.$' "$OUT/checks/transparency.txt" &&
	grep -q '^Code transparency verified: code related file contents match' "$OUT/checks/transparency.txt" ||
	die "$BUNDLE's code is not what the transparency key signed ($OUT/checks/transparency.txt)"
keytool -printcert -jarfile "$OUT/play/$BUNDLE" >"$OUT/checks/bundle-signature.txt" 2>/dev/null
bundletool dump manifest --bundle="$OUT/play/$BUNDLE" >"$OUT/checks/bundle-manifest.xml" 2>"$OUT/checks/tool.log" ||
	die "bundletool cannot read $BUNDLE ($OUT/checks/tool.log)"
"$RK" check-bundle -tag "$TAG" -id "$ID_PLAY" -cert "$(cat "$WORK/upload.cert")" -permissions android/store/permissions.txt \
	-manifest "$OUT/checks/bundle-manifest.xml" -signature "$OUT/checks/bundle-signature.txt" >"$OUT/checks/bundle.txt" ||
	die "$BUNDLE is not the release's app"
say "$BUNDLE: $(cat "$OUT/checks/bundle.txt"), its code signed with the transparency key"

rm -f "$OUT/checks/tool.log"
chmod -R u=rwX,go=rX "$OUT"
"$RK" manifest "$OUT"/assets/* >"$OUT/manifest.txt"
if [ -n "$DRY" ]; then
	say "dry run done; nothing was uploaded, and nothing here is signed with a key of the project's. $OUT:"
	(cd "$OUT" && ls -l assets/* play/*) >&2
	cat "$OUT/manifest.txt" >&2
	exit 0
fi

# --- the draft ------------------------------------------------------------------------
if [ -z "$DRAFT_ID" ]; then
	DRAFT_ID=$(gh api -X POST "repos/$REPO/releases" -f tag_name="$TAG" -f target_commitish="$HEAD" \
		-f name="$TAG" -F draft=true \
		-f body="The phone app of $TAG. release.yml replaces these notes with the changelog when it publishes." \
		--jq .id)
	say "created the draft release $TAG ($DRAFT_ID)"
fi
gh release upload "$TAG" --repo "$REPO" --clobber "$OUT/assets/$APK" "$OUT/assets/$CERT"
# The very bytes the draft serves are the ones that were checked.
scripts/release/fetch-draft.sh "$TAG" "$OUT/draft" "$REPO" "$APK" "$CERT"
for name in "$APK" "$CERT"; do
	cmp -s "$OUT/draft/$name" "$OUT/assets/$name" || die "the draft does not serve the $name just uploaded"
done

# Last, and only now: macos.sh takes the app from here when this names its own
# tag and commit (releasekit android-handover).
{
	echo "tag $TAG"
	echo "commit $HEAD"
	cat "$OUT/manifest.txt"
} >"$OUT/handover.txt"

say "ready: the draft $TAG holds the phone app:"
cat "$OUT/manifest.txt" >&2
cat >&2 <<EOT
android: next, on this same commit, the macOS half, which names the app in the signed tag:
  scripts/release/macos.sh $TAG
android: once $TAG is published, upload the bundle to a Google Play test track by hand
android: (android/RELEASE.md, 'Google Play'):
  $OUT/play/$BUNDLE
EOT
