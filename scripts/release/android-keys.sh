#!/bin/sh
# The phone app's three signing keys: where they are, how they are opened, and
# the APK's signature. scripts/release/android.sh reads this file for its part
# of a release. Run by itself, it tries the keys and makes no release:
#
#   scripts/release/android-keys.sh
#
# It opens each key as a release does, holds it to the certificate that
# android.conf expects, and has the apk key sign an APK that no phone installs.
# It builds nothing, asks GitHub nothing, and leaves nothing behind.
#
# The apk key is in a PKCS12 file like the other two, or in a hardware key that
# speaks PKCS#11 (android/RELEASE.md, "The apk key on a YubiKey"):
#
#   apk.store=pkcs11:/opt/homebrew/lib/libykcs11.dylib
#   apk.alias=X.509 Certificate for Retired Key 1
#
# There the password is its PIN, and every signature wants a touch. The other
# two are files: bundletool, which signs with the transparency key, opens
# nothing else.
#
# Whoever reads this file has set die, say, WORK (a folder of its own, 0700),
# DRY (empty, or a dry run), ROOT, JAVA_HOME, ANDROID_HOME, GRADLE_USER_HOME
# and BT (the build tools' folder).

# --- where they are --------------------------------------------------------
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
# find_key KEY: leaves <KEY>.kind (file or token), .store, .alias and .cert in
# $WORK, and opens nothing.
find_key() {
	store=$(setting "$1" store)
	alias=$(setting "$1" alias)
	cert=$(setting "$1" cert | tr -d ': ' | tr '[:upper:]' '[:lower:]')
	[ -n "$store" ] && [ -n "$alias" ] && [ -n "$cert" ] ||
		die "the $1 key is not set up: $1.store, $1.alias and $1.cert in $CONF (android/RELEASE.md, 'Three keys')"
	case $store in
	pkcs11:*)
		[ "$1" = apk ] || die "$1.store is $store, and only the apk key can be in a hardware key"
		find_token "$1" "${store#pkcs11:}"
		store=NONE
		echo token >"$WORK/$1.kind"
		;;
	*)
		absent "$1" || find_file "$1"
		echo file >"$WORK/$1.kind"
		;;
	esac
	echo "$store" >"$WORK/$1.store"
	echo "$alias" >"$WORK/$1.alias"
	echo "$cert" >"$WORK/$1.cert"
}
# terminal: whether there is one to ask on. In a subshell, because a file that
# does not open ends a script.
terminal() {
	(exec </dev/tty) 2>/dev/null
}
# absent KEY: whether its store is on a disk that is not connected, $volume.
absent() {
	volume=$(setting "$1" store)
	case $volume in
	/Volumes/*/*) ;;
	*) return 1 ;;
	esac
	volume=${volume#/Volumes/}
	volume=/Volumes/${volume%%/*}
	[ ! -d "$volume" ]
}
# connect: ask for the disks that are not there. A release does so after its
# builds: a key that is not connected is one no build can reach.
connect() {
	for key in apk upload transparency; do
		while absent "$key"; do
			terminal || die "the $key key is on $volume, which is not connected"
			printf 'android: connect %s, which has the %s key, then press Return: ' "$volume" "$key" >/dev/tty
			IFS= read -r answer </dev/tty || die "no answer, and no $volume"
		done
	done
}
# in_token KEY: whether it is in a hardware key.
in_token() {
	[ "$(cat "$WORK/$1.kind")" = token ]
}
# find_token KEY LIBRARY: the library is the hardware key's own, and Java loads
# it into the program that gets the PIN. <KEY>.token is what Java reads.
find_token() {
	case $2 in
	*[!A-Za-z0-9/._@+-]*) die "$1.store names the library $2; its path may have letters, digits and / . _ @ + - in it" ;;
	/*) ;;
	*) die "$1.store takes the library's full path, as in pkcs11:/opt/homebrew/lib/libykcs11.dylib" ;;
	esac
	[ -f "$2" ] || die "no PKCS#11 library at $2, which $1.store names (for a YubiKey: brew install yubico-piv-tool)"
	printf 'name = %s\nlibrary = %s\n' "$1" "$2" >"$WORK/$1.token"
}
# find_file KEY: $store, made a full path.
find_file() {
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

# --- open them ---------------------------------------------------------------
# The signing tools, without the wrapper scripts that would take another Java,
# and closed to a debugger or another Java that wants to attach. apksigner
# makes Java's PKCS#11 provider by its name, which Java allows only when told.
closed=-XX:+DisableAttachMechanism
apksigner() {
	"$JAVA_HOME/bin/java" "$closed" -Duser.language=en --enable-native-access=ALL-UNNAMED \
		--add-exports=jdk.crypto.cryptoki/sun.security.pkcs11=ALL-UNNAMED -jar "$BT/lib/apksigner.jar" "$@"
}
keytool() { "$JAVA_HOME/bin/keytool" "-J$closed" -J-Duser.language=en "$@"; }
# password KEY: a key store's password, for a pipe to a tool's stdin and
# nothing else. printf is the shell's own, so no process has it as an argument.
password() {
	eval "printf '%s\n' \"\$password_$1\""
}
# A variable that came with the environment would go on into every tool's.
unset secret password_apk password_upload password_transparency

# ask KEY WHAT: KEY's password, from the terminal.
asking=
ask() {
	terminal || die "no terminal to ask for a password on: a release is an attended step"
	# Silent before it asks: a password pasted at once is not shown either.
	asking=1
	stty -echo </dev/tty
	printf 'android: %s: ' "$2" >/dev/tty
	IFS= read -r secret </dev/tty || true
	stty echo </dev/tty
	asking=
	echo >/dev/tty
	eval "password_$1=\$secret"
	secret=
}
# stop_asking: for the trap of whoever reads this file.
stop_asking() {
	[ -z "$asking" ] || stty echo </dev/tty 2>/dev/null || true
}
# export_cert KEY: its certificate to <KEY>.der, which opens its store.
export_cert() {
	if in_token "$1"; then
		password "$1" | keytool -v -exportcert -keystore NONE -storetype PKCS11 -addprovider SunPKCS11 \
			-providerArg "$WORK/$1.token" -alias "$(cat "$WORK/$1.alias")" -file "$WORK/$1.der"
	else
		password "$1" | keytool -exportcert -keystore "$(cat "$WORK/$1.store")" -storetype PKCS12 \
			-alias "$(cat "$WORK/$1.alias")" -file "$WORK/$1.der"
	fi >"$WORK/open.log" 2>&1
}
# open_key KEY: ask for its password, and hold it to the digest that is
# expected of it.
open_key() {
	store=$(cat "$WORK/$1.store")
	alias=$(cat "$WORK/$1.alias")
	if in_token "$1"; then
		# Once: a YubiKey locks after three wrong PINs in a row.
		[ -n "$DRY" ] || ask "$1" "connect the hardware key that holds the $1 key, and give its PIN"
		export_cert "$1" || {
			why=$(grep -o 'CKR_[A-Z_]*' "$WORK/open.log" | head -1 || true)
			case $why in
			CKR_PIN_*) die "the hardware key refuses the PIN ($why). Three wrong ones in a row lock its smart card part: be sure of it before you run this again" ;;
			esac
			die "no $1 key called '$alias' in the hardware key${why:+ ($why)}: connect the one that holds it, and no other"
		}
	else
		for try in 1 2 3; do
			[ -n "$DRY" ] || ask "$1" "password of the $1 key store"
			! export_cert "$1" || break
			[ -z "$DRY" ] && [ "$try" -lt 3 ] ||
				die "the $1 key store does not open: another password, or no key called $alias in $store"
			say "the $1 key store does not open with that; once more"
		done
	fi
	got=$(shasum -a 256 "$WORK/$1.der" | cut -d' ' -f1)
	[ "$got" = "$(cat "$WORK/$1.cert")" ] || die "the $1 key's certificate is $got, and $1.cert expects $(cat "$WORK/$1.cert")"
}

# sign_apk IN OUT LOG [OPTION...]: with the apk key, whose password goes.
# Schemes v2 and v3: the app starts at Android 11, which reads both, and the
# old one (v1) would put files of its own into the APK. The alignment is kept
# as it was built, so that the signature is all that is added.
sign_apk() {
	in=$1
	out=$2
	log=$3
	shift 3
	if in_token apk; then
		say "touch the hardware key each time it blinks: once for each of the APK's two signatures"
		set -- --ks-type PKCS11 --provider-class sun.security.pkcs11.SunPKCS11 --provider-arg "$WORK/apk.token" "$@"
	else
		set -- --ks-type PKCS12 "$@"
	fi
	password apk | apksigner sign --ks "$(cat "$WORK/apk.store")" --ks-key-alias "$(cat "$WORK/apk.alias")" --ks-pass stdin \
		--v1-signing-enabled false --v2-signing-enabled true --v3-signing-enabled true --v4-signing-enabled false \
		--alignment-preserved true --debuggable-apk-permitted false "$@" --out "$out" "$in" >"$log" 2>&1 || {
		sed 's/^/android:   /' "$log" >&2
		die "the apk key did not sign"
	}
	password_apk=
}

# --- by itself: try them ---------------------------------------------------------
case ${0##*/} in
android-keys.sh) ;;
*) return 0 ;;
esac
set -eu
die() {
	echo "android: $*" >&2
	exit 1
}
say() {
	echo "android: $*" >&2
}
[ $# -eq 0 ] || die "usage: scripts/release/android-keys.sh"
DRY=
ROOT=$(cd "$(dirname "$0")/../.." && pwd)
JAVA_HOME=${JAVA_HOME:-/Applications/Android Studio.app/Contents/jbr/Contents/Home}
ANDROID_HOME=${ANDROID_HOME:-$HOME/Library/Android/sdk}
GRADLE_USER_HOME=${SEAMLESS_ANDROID_GRADLE_HOME:-$HOME/.gradle-seamless-release}
BT=$ANDROID_HOME/build-tools/36.0.0
[ -x "$JAVA_HOME/bin/keytool" ] || die "no keytool in $JAVA_HOME/bin (set JAVA_HOME)"
[ -f "$BT/lib/apksigner.jar" ] && [ -x "$BT/aapt2" ] && [ -f "$ANDROID_HOME/platforms/android-37.0/android.jar" ] ||
	die "needs platforms;android-37.0 and build-tools;36.0.0 in $ANDROID_HOME (or set ANDROID_HOME)"
unset JAVA_TOOL_OPTIONS _JAVA_OPTIONS JDK_JAVA_OPTIONS CLASSPATH
umask 077
WORK=$(mktemp -d "${TMPDIR:-/tmp}/seamless-android-keys.XXXXXX")
trap 'stop_asking; rm -rf "${WORK:?}"' EXIT
trap 'exit 1' INT TERM HUP

connect
find_keys
open_key apk
# An APK of a manifest alone, for a version of Android that will not come: no
# phone installs it.
echo '<manifest xmlns:android="http://schemas.android.com/apk/res/android" package="no.app"><uses-sdk android:minSdkVersion="10000"/><application android:hasCode="false"/></manifest>' >"$WORK/AndroidManifest.xml"
"$BT/aapt2" link --manifest "$WORK/AndroidManifest.xml" -I "$ANDROID_HOME/platforms/android-37.0/android.jar" -o "$WORK/no-app.apk" ||
	die "nothing to try the apk key on"
sign_apk "$WORK/no-app.apk" "$WORK/signed.apk" "$WORK/sign.log" --min-sdk-version 30
apksigner verify --print-certs --min-sdk-version 30 "$WORK/signed.apk" >"$WORK/verify.log" 2>&1 &&
	grep -qx "Signer #1 certificate SHA-256 digest: $(cat "$WORK/apk.cert")" "$WORK/verify.log" || {
	sed 's/^/android:   /' "$WORK/verify.log" >&2
	die "the apk key's signature does not verify"
}
say "the apk key opens, is the one android.conf expects, and signs"
for key in upload transparency; do
	open_key "$key"
	eval "password_$key="
	say "the $key key opens, and is the one android.conf expects"
done
