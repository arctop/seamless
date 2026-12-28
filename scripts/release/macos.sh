#!/bin/sh
# Phase 1 of a release, on the owner's Mac: build the darwin binaries, sign
# them with the project's Developer ID Application certificate, have Apple
# notarize them, pack them, build/sign/notarize the Touch ID approver, put the
# three assets on the tag's draft release, and write the signed annotated tag
# whose message carries their sha256 manifest. The owner then pushes the tag.
#
#   scripts/release/macos.sh vX.Y.Z             the release
#   scripts/release/macos.sh vX.Y.Z --dry-run   everything but the draft and the tag
#   scripts/release/macos.sh vX.Y.Z --adhoc     ad-hoc signed, not notarized, no approver:
#                                               a fork's release, or a local test (on
#                                               arctop/seamless only with --dry-run)
#   scripts/release/macos.sh vX.Y.Z --local     the release's binaries, Developer ID-signed
#                                               but not notarized, for this Mac: a build to
#                                               install and try before the tag. No approver,
#                                               draft or tag; its checks only warn, but for
#                                               a clean tree. Output: dist/local-<version>-<commit>/
#   scripts/release/macos.sh vX.Y.Z --sign SUM  only the tag, over what a run on this commit
#                                               built and put on the draft: for when the tag's
#                                               signature failed, say because the PIN's prompt
#                                               ended before anyone answered. That run prints
#                                               this command, with the sha256 of the message
#                                               it was to sign
#
# A --local build carries the release's own version, so it runs exactly as the
# release will: a version with a -suffix is a development build to the
# updater, which then stops checking for updates and leaves automatic backups
# off unless the config turns them on. Install it as you install a release by
# hand, from its folder (assets/ and checksums.txt), taking the backup an
# update takes first: seamlessd backups pre-update, run with the release it
# replaces. Installing vX.Y.Z later must replace it even though the version
# matches, so compare the binaries, not the version.
#
# The release, in order (scripts/release/README.md has the steps):
#   1. this script: build, sign, notarize, package, draft, tag
#   2. the owner pushes the tag: git push origin vX.Y.Z
#   3. release.yml, once the owner approves its `release` environment: holds
#      the draft's macOS assets to the tag's manifest, builds linux and
#      windows, and signs checksums.txt (Sigstore) into the draft
#   4. scripts/release/sign.sh vX.Y.Z: the owner signs checksums.txt with a
#      hardware key and uploads checksums.txt.sshsig; then approves the
#      publish job, which verifies it against release_signers and publishes
#   5. scripts/release/cask.sh vX.Y.Z: the Homebrew cask
#   6. make changelog, then a site-* tag publishes the refreshed site
#
# One-time setup of the Mac that releases is in scripts/release/README.md.
#
# Environment:
#   SEAMLESS_SIGN_IDENTITY     the codesign identity, a SHA-1 hash or name; by
#                              default the login keychain's one valid
#                              "Developer ID Application" identity
#   SEAMLESS_NOTARY_PROFILE    notarytool keychain profile (default seamless-notary)
#   SEAMLESS_APPROVER_PROFILE  the approver's Developer ID provisioning profile
#                              (default ~/.config/seamless-release/approver.provisionprofile)
#   SEAMLESS_RELEASE_SIGNER    the release signing helper that signs the tag with
#                              the owner's hardware key, run under /usr/bin/env -i:
#                              its absolute path (required), or `none` to sign
#                              with git tag -s instead (a fork)
#   SEAMLESS_RELEASE_SIGNER_KEY  the helper's --key (owner-yk1 or owner-yk2);
#                              unset, the helper's own default
#
# The tag is checked against scripts/release/tag_signers as HEAD holds it,
# with /usr/bin/ssh-keygen: never the ssh-keygen on PATH, never the owner's
# global allowed_signers.
#
# Its output goes to dist/macos-<version>/ (dist/ is ignored). Nothing it
# prints names the signing identity or its team.
set -eu

die() {
	echo "release: $*" >&2
	exit 1
}
say() {
	echo "release: $*" >&2
}

ROOT=$(cd "$(dirname "$0")/../.." && pwd)
cd "$ROOT"

[ $# -ge 1 ] || die "usage: scripts/release/macos.sh vX.Y.Z [--dry-run] [--adhoc] [--local] | --sign SUM"
TAG=$1
shift
DRY=
ADHOC=
LOCAL=
SIGN=
for arg in "$@"; do
	case $arg in
	--dry-run) DRY=1 ;;
	--adhoc) ADHOC=1 ;;
	--local) LOCAL=1 ;;
	--sign) SIGN=wanted ;;
	*)
		[ "$SIGN" = wanted ] || die "unknown option $arg"
		printf '%s\n' "$arg" | grep -Eq '^[0-9a-f]{64}$' || die "--sign takes the sha256 the failed run printed, not $arg"
		SIGN=$arg
		;;
	esac
done
[ "$SIGN" != wanted ] || die "--sign takes the sha256 the failed run printed: scripts/release/macos.sh $TAG --sign SUM"
[ -z "$LOCAL" ] || [ -z "$DRY" ] || die "--local uploads nothing and tags nothing already; drop --dry-run"
[ -z "$SIGN" ] || [ -z "$DRY$ADHOC$LOCAL" ] || die "--sign signs what an earlier run built, and takes no other option"
case $TAG in
*[!A-Za-z0-9.-]* | '') die "$TAG is not a release tag (vX.Y.Z or vX.Y.Z-pre)" ;;
esac
printf '%s\n' "$TAG" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$' ||
	die "$TAG is not a release tag (vX.Y.Z or vX.Y.Z-pre)"
VERSION=${TAG#v}
SIGNER=${SEAMLESS_RELEASE_SIGNER:-}
SIGNER_KEY=${SEAMLESS_RELEASE_SIGNER_KEY:-}
NOTARY_PROFILE=${SEAMLESS_NOTARY_PROFILE:-seamless-notary}
APPROVER_PROFILE_FILE=${SEAMLESS_APPROVER_PROFILE:-$HOME/.config/seamless-release/approver.provisionprofile}
APPROVER_ASSET=seamless-approve_${VERSION}_darwin.zip

# --- preflight -------------------------------------------------------------
[ "$(uname -s)" = Darwin ] || die "the macOS assets build on macOS only"
for tool in git go gh codesign xcrun ditto security tar; do
	command -v "$tool" >/dev/null 2>&1 || die "needs $tool"
done
REPO=$(gh repo view --json nameWithOwner --jq .nameWithOwner)
if [ "$REPO" = arctop/seamless ] && [ -n "$ADHOC" ] && [ -z "$DRY" ] && [ -z "$LOCAL" ]; then
	die "a release of arctop/seamless is Developer ID-signed and notarized; --adhoc only with --dry-run or --local"
fi

# check: an error for the release, a warning for a dry run or a local build.
check() {
	if [ -n "$DRY" ]; then
		say "warning (dry run): $*"
	elif [ -n "$LOCAL" ]; then
		say "warning (local build): $*"
	else
		die "$*"
	fi
}

[ -z "$(git status --porcelain --untracked-files=normal)" ] ||
	die "the working tree is not clean; the build stamps HEAD's commit"
HEAD=$(git rev-parse HEAD)

# The tag's signer, and the list its signature is held to. The helper is
# root-owned, so no process running as the owner can swap it; it signs with
# the owner's hardware key (its PIN, then a touch) and refuses an
# environment that could choose what signs, hence /usr/bin/env -i.
case $SIGNER in
'') [ -n "$LOCAL" ] || check "set SEAMLESS_RELEASE_SIGNER to the release signing helper's absolute path, or to none to sign the tag with git tag -s" ;;
none) ;;
/*)
	[ -f "$SIGNER" ] && [ -x "$SIGNER" ] ||
		check "no release signing helper at $SIGNER (set SEAMLESS_RELEASE_SIGNER, or none to sign with git tag -s)"
	;;
*) die "SEAMLESS_RELEASE_SIGNER=$SIGNER is neither an absolute path nor none" ;;
esac
case $SIGNER_KEY in
'' | owner-yk1 | owner-yk2) ;;
*) die "SEAMLESS_RELEASE_SIGNER_KEY=$SIGNER_KEY is neither owner-yk1 nor owner-yk2" ;;
esac
git cat-file -e "HEAD:scripts/release/tag_signers" 2>/dev/null ||
	die "HEAD holds no scripts/release/tag_signers, the keys a release tag must verify against"
# The release's version is server.json's: the prep commit bumps it, and the
# agent and server cards and the MCP registry entry follow it. A tag on a
# commit that still carries another version would ship binaries that disagree
# with them (v0.12.1's first macos.sh ran on main before its prep landed).
json_version=$(git show HEAD:server.json | sed -n 's/^ *"version": *"\([^"]*\)".*/\1/p' | head -1)
[ "$json_version" = "$VERSION" ] ||
	check "HEAD's server.json is version ${json_version:-none}, not $VERSION: land the prep commit (docs: prepare $TAG), pull main and run again"

# verify_tag: the tag's SSH signature, by /usr/bin/ssh-keygen, against
# tag_signers as HEAD holds it (the tree is clean, so it is also the file on
# disk).
verify_tag() {
	git show "HEAD:scripts/release/tag_signers" >"$OUT/tag_signers"
	git -c gpg.format=ssh -c gpg.ssh.program=/usr/bin/ssh-keygen \
		-c gpg.ssh.allowedSignersFile="$OUT/tag_signers" tag -v "$1" >/dev/null 2>&1
}
git fetch --quiet origin main
git merge-base --is-ancestor "$HEAD" origin/main || check "HEAD ($HEAD) is not on origin/main"
ci=$(gh run list --repo "$REPO" --workflow CI --branch main --limit 100 \
	--json headSha,status,conclusion --jq ".[] | select(.headSha == \"$HEAD\") | .status + \" \" + .conclusion" | head -1)
[ "$ci" = "completed success" ] || check "CI on HEAD ($HEAD) is ${ci:-not run}, not green"
on_origin=$(git ls-remote --tags origin "refs/tags/$TAG")
if [ -n "$on_origin" ]; then
	if [ -n "$LOCAL" ]; then
		say "warning (local build): $TAG is already on origin, so this build shares the version of a published release"
	else
		die "$TAG is already on origin"
	fi
fi
if [ -z "$LOCAL" ] && git rev-parse -q --verify "refs/tags/$TAG" >/dev/null; then
	check "a local tag $TAG exists; it is not on origin, so delete it (git tag -d $TAG) and run again"
fi

# The release for the tag: none yet, or this script's draft from an earlier
# run, which is reused. goreleaser finds the draft by its title, the tag.
DRAFT_ID=
existing=
[ -n "$LOCAL" ] || existing=$(gh api "repos/$REPO/releases" --paginate --jq '.[] | [.id, .tag_name, .draft, .name] | @tsv' |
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

OUT=$ROOT/dist/macos-$VERSION
[ -z "$LOCAL" ] || OUT=$ROOT/dist/local-$VERSION-$(git rev-parse --short HEAD)

# message_sum is the sha256 of the message the tag is to carry. MESSAGE_SUM is
# what it was when this run wrote it, or what --sign was given: the owner's own
# terminal holds it between two runs, and nothing under dist/ can stand in.
message_sum() {
	shasum -a 256 <"$OUT/tag-message.txt" | cut -d ' ' -f 1
}

# tag_release: hold the draft to the manifest, sign the tag over it, check what
# was made. It is the run's last part, and all that --sign does.
#
# A signature that failed ends the script, and --sign is a run of its own: the
# ended try can leave an ssh-keygen on this terminal, which would read the next
# try's PIN. Between two runs the shell takes the terminal back.
tag_release() {
	# Read the draft back the way release.yml will, and hold it to the manifest.
	scripts/release/fetch-draft.sh "$TAG" "$OUT/draft" "$REPO"
	"$RK" check-darwin -tag "$TAG" -tag-object "$OUT/tag-message.txt" -assets "$OUT/draft" >/dev/null
	[ "$(message_sum)" = "$MESSAGE_SUM" ] || die "$OUT/tag-message.txt is not the message that was to be signed; nothing was signed"

	# The tag: SSH-signed and annotated, with the manifest.
	signed=1
	if [ "$SIGNER" = none ]; then
		git tag -s "$TAG" -F "$OUT/tag-message.txt" "$HEAD" || signed=
	elif [ -n "$SIGNER_KEY" ]; then
		/usr/bin/env -i "$SIGNER" tag "$ROOT" "$TAG" "$HEAD" --key "$SIGNER_KEY" -F "$OUT/tag-message.txt" || signed=
	else
		/usr/bin/env -i "$SIGNER" tag "$ROOT" "$TAG" "$HEAD" -F "$OUT/tag-message.txt" || signed=
	fi
	if [ -z "$signed" ]; then
		if git rev-parse -q --verify "refs/tags/$TAG" >/dev/null; then
			die "the signing failed, yet a tag $TAG was made: do not push it. git tag -d $TAG, then scripts/release/macos.sh $TAG --sign $MESSAGE_SUM"
		fi
		die "$TAG was not signed and no tag was made. What was built stays good: sign it with
  scripts/release/macos.sh $TAG --sign $MESSAGE_SUM
(a run without --sign builds other binaries). A wrong PIN counts against the key"
	fi
	[ "$(git rev-parse "$TAG^{commit}")" = "$HEAD" ] || die "the tag $TAG does not name $HEAD; git tag -d $TAG, and run again"
	verify_tag "$TAG" ||
		die "$TAG does not verify against scripts/release/tag_signers (with /usr/bin/ssh-keygen); git tag -d $TAG, and run again"
	git cat-file tag "$TAG" >"$OUT/tag-object.txt"
	"$RK" check-darwin -tag "$TAG" -tag-object "$OUT/tag-object.txt" -assets "$OUT/draft" >/dev/null

	say "ready: the draft $TAG holds the macOS assets, and the signed tag $TAG names them:"
	cat "$OUT/manifest.txt" >&2
	cat >&2 <<EOF
release: next, push the tag on its own (never together with main):
  git push origin $TAG
then approve the release environment in the run: https://github.com/$REPO/actions/workflows/release.yml
once its goreleaser job has filled the draft, sign it with your hardware key
(with the same SEAMLESS_RELEASE_SIGNER):
  scripts/release/sign.sh $TAG
then approve the run's publish job, and once it has published:
  scripts/release/cask.sh $TAG
EOF
}

if [ -n "$SIGN" ]; then
	[ "$(cat "$OUT/built-commit.txt" 2>/dev/null)" = "$HEAD" ] ||
		die "$OUT holds no finished build of $HEAD: run scripts/release/macos.sh $TAG"
	[ -n "$DRAFT_ID" ] || die "there is no draft release $TAG on $REPO: run scripts/release/macos.sh $TAG"
	MESSAGE_SUM=$SIGN
	[ "$(message_sum)" = "$MESSAGE_SUM" ] || die "$OUT/tag-message.txt is not the message with that sha256; nothing was signed"
	# Built anew from HEAD: the one that lies there has been out of sight.
	RK=$OUT/releasekit
	rm -f "$RK"
	go build -o "$RK" ./cmd/releasekit
	"$RK" check-darwin -tag "$TAG" -tag-object "$OUT/tag-message.txt" -assets "$OUT/assets" >/dev/null
	rm -rf "$OUT/draft"
	tag_release
	exit 0
fi

rm -rf "$OUT"
mkdir -p "$OUT/assets"

IDENTITY=-
TEAM=
if [ -z "$ADHOC" ]; then
	IDENTITY=${SEAMLESS_SIGN_IDENTITY:-}
	if [ -z "$IDENTITY" ]; then
		ids=$(security find-identity -v -p codesigning | awk '/"Developer ID Application: / { print $2 }' | sort -u)
		n=$(printf '%s' "$ids" | grep -c . || true)
		[ "$n" -eq 1 ] ||
			die "the keychain holds $n valid Developer ID Application identities; set SEAMLESS_SIGN_IDENTITY to the one to sign with (its SHA-1 hash)"
		IDENTITY=$ids
	fi
	[ -n "$LOCAL" ] || xcrun notarytool history --keychain-profile "$NOTARY_PROFILE" >/dev/null 2>&1 ||
		die "notarytool has no working keychain profile $NOTARY_PROFILE (one-time setup: scripts/release/README.md)"
	# The team the binaries must carry, from the approver's profile. A local
	# build without the profile skips that check, and builds no approver.
	if [ -f "$APPROVER_PROFILE_FILE" ]; then
		security cms -D -i "$APPROVER_PROFILE_FILE" >"$OUT/approver-profile.plist" 2>/dev/null ||
			die "$APPROVER_PROFILE_FILE is not a provisioning profile"
		TEAM=$(/usr/libexec/PlistBuddy -c 'Print :TeamIdentifier:0' "$OUT/approver-profile.plist")
		rm -f "$OUT/approver-profile.plist"
		[ -n "$TEAM" ] || die "the approver profile names no team"
	elif [ -z "$LOCAL" ]; then
		die "no approver provisioning profile at $APPROVER_PROFILE_FILE (set SEAMLESS_APPROVER_PROFILE; scripts/release/README.md)"
	fi
fi

kind='Developer ID, notarized'
[ -z "$LOCAL" ] || kind='Developer ID, not notarized: a local build'
[ -z "$ADHOC" ] || kind='ad-hoc signed'
say "$TAG from $HEAD ($kind)$([ -n "$DRY" ] && echo ', dry run')"
go build -o "$OUT/releasekit" ./cmd/releasekit
RK=$OUT/releasekit

# --- build: .goreleaser.yaml's builds, for darwin ---------------------------
"$RK" darwin-build -tag "$TAG" -out "$OUT/bin" >"$OUT/binaries.txt"

# --- sign: hardened runtime, Apple's secure timestamp, the binary's name as
# its identifier (what goreleaser's signing gave v0.8.2's binaries).
sign() {
	if [ -n "$ADHOC" ]; then
		codesign --force --sign - --options runtime --identifier "$(basename "$1")" "$1"
		return
	fi
	codesign --force --sign "$IDENTITY" --options runtime --timestamp --identifier "$(basename "$1")" "$1" \
		>/dev/null 2>"$OUT/codesign.err" || {
		sed 's/^/release: codesign: /' "$OUT/codesign.err" >&2
		die "codesign failed for $1"
	}
}
# verify_binary: the seal, the hardened runtime, and (signed) the team.
verify_binary() {
	codesign --verify --strict "$1" || die "$1 does not verify"
	codesign -dv "$1" 2>&1 | grep -q '^CodeDirectory .*flags=.*runtime' || die "$1 lacks the hardened runtime"
	if [ -n "$TEAM" ]; then
		[ "$(codesign -dv "$1" 2>&1 | sed -n 's/^TeamIdentifier=//p')" = "$TEAM" ] ||
			die "$1 is not signed by the approver profile's team: SEAMLESS_SIGN_IDENTITY and SEAMLESS_APPROVER_PROFILE disagree"
	fi
}
while IFS= read -r bin; do
	sign "$bin"
	verify_binary "$bin"
done <"$OUT/binaries.txt"
say "signed $(grep -c . "$OUT/binaries.txt") binaries"

# --- notarize: one submission for every binary. A bare Mach-O cannot carry
# a stapled ticket; Gatekeeper finds the ticket online. A local build skips
# it: copied into place on this Mac, its binaries carry no quarantine for
# Gatekeeper to assess.
if [ -z "$ADHOC" ] && [ -z "$LOCAL" ]; then
	ditto -c -k --keepParent "$OUT/bin" "$OUT/notarize.zip"
	if ! xcrun notarytool submit "$OUT/notarize.zip" --keychain-profile "$NOTARY_PROFILE" \
		--wait --timeout 30m --output-format json >"$OUT/notary.json"; then
		cat "$OUT/notary.json" >&2 || true
		die "notarytool submit failed"
	fi
	status=$(plutil -extract status raw -o - "$OUT/notary.json" 2>/dev/null || true)
	id=$(plutil -extract id raw -o - "$OUT/notary.json" 2>/dev/null || true)
	[ -n "$id" ] && xcrun notarytool log "$id" --keychain-profile "$NOTARY_PROFILE" "$OUT/notary-log.json" >/dev/null 2>&1 || true
	if [ "$status" != Accepted ]; then
		[ -f "$OUT/notary-log.json" ] && cat "$OUT/notary-log.json" >&2
		die "Apple did not accept the binaries: ${status:-unknown} (submission ${id:-unknown})"
	fi
	rm -f "$OUT/notarize.zip"
	say "notarized the binaries (submission $id: Accepted)"
fi

# --- package: .goreleaser.yaml's archive, for darwin -----------------------
"$RK" darwin-archive -tag "$TAG" -bin "$OUT/bin" -out "$OUT/assets" >"$OUT/archives.txt"

# --- the Touch ID approver: built with the same identity, notarized and
# stapled (scripts/approver/).
if [ -z "$ADHOC" ] && [ -z "$LOCAL" ]; then
	APPROVER_SIGN_IDENTITY=$IDENTITY APPROVER_TEAM_ID=$TEAM APPROVER_PROFILE=$APPROVER_PROFILE_FILE \
		APPROVER_VERSION=$VERSION APPROVER_OUT="$OUT/approver" \
		scripts/approver/build.sh
	env -u APPROVER_NOTARY_KEY -u APPROVER_NOTARY_KEY_ID -u APPROVER_NOTARY_ISSUER_ID \
		APPROVER_NOTARY_PROFILE="$NOTARY_PROFILE" APPROVER_ZIP="$OUT/assets/$APPROVER_ASSET" \
		scripts/approver/notarize.sh "$OUT/approver/Seamless Approve.app"
fi

# --- what ships: unpack each archive and check its binaries again.
while IFS= read -r archive; do
	dir=$OUT/check/$(basename "$archive" .tar.gz)
	mkdir -p "$dir"
	tar -xzf "$archive" -C "$dir"
	for b in seamlessd seam; do
		[ -f "$dir/$b" ] || die "$(basename "$archive") holds no $b"
		verify_binary "$dir/$b"
	done
done <"$OUT/archives.txt"
rm -rf "$OUT/check"

# --- the phone app, when scripts/release/android.sh built and checked it for
# this very tag and commit: from here on its assets are like the others, in
# the manifest, on the draft and in the tag.
APP=$ROOT/dist/android-$VERSION
if [ -n "$LOCAL" ]; then
	:
elif [ -e "$APP" ]; then
	"$RK" android-handover -tag "$TAG" -commit "$HEAD" -from "$APP" -out "$OUT/assets" >/dev/null
	say "took over the phone app from $APP"
else
	say "no phone app in this release: scripts/release/android.sh $TAG adds it, and runs before this script"
fi

# --- the manifest, as the tag's message carries it --------------------------
"$RK" manifest "$OUT"/assets/* >"$OUT/manifest.txt"

# A local build ends here: its archives, and their checksums.txt in the
# release's format, for the install to hold them to.
if [ -n "$LOCAL" ]; then
	cp "$OUT/manifest.txt" "$OUT/checksums.txt"
	case $(uname -m) in
	arm64) arch=arm64 ;;
	*) arch=amd64 ;;
	esac
	say "local build done: $VERSION from $HEAD, not notarized, nothing uploaded and no tag made."
	say "  $OUT/checksums.txt:"
	sed 's/^/release:   /' "$OUT/checksums.txt" >&2
	say "this Mac's archive: $OUT/assets/seamless_${VERSION}_darwin_${arch}.tar.gz"
	say "install it as you install a release by hand, after seamlessd backups pre-update with the release it replaces"
	exit 0
fi
{
	printf '%s\n\n' "$TAG"
	if [ -n "$ADHOC" ]; then
		printf 'macOS assets, built and ad-hoc signed by scripts/release/macos.sh --adhoc (sha256):\n'
	else
		printf 'macOS assets, built, signed and notarized by scripts/release/macos.sh (sha256):\n'
	fi
	cat "$OUT/manifest.txt"
} >"$OUT/tag-message.txt"
"$RK" check-darwin -tag "$TAG" -tag-object "$OUT/tag-message.txt" -assets "$OUT/assets" >/dev/null
MESSAGE_SUM=$(message_sum)
# The message is signed byte for byte, so it must be text git's clean-up
# leaves alone (the helper refuses anything else): printable ASCII lines,
# none starting with #, no trailing space, no blank line first, last or twice
# in a row.
LC_ALL=C awk '
	/[^ -~]/ { print "release: tag-message.txt line " NR " is not printable ASCII" >"/dev/stderr"; bad = 1 }
	/^#/ { print "release: tag-message.txt line " NR " starts with #" >"/dev/stderr"; bad = 1 }
	/ $/ { print "release: tag-message.txt line " NR " ends with a space" >"/dev/stderr"; bad = 1 }
	/^$/ { if (NR == 1 || prev_blank) { print "release: tag-message.txt line " NR " is a blank line first or twice" >"/dev/stderr"; bad = 1 }; prev_blank = 1; next }
	{ prev_blank = 0 }
	END { if (prev_blank) { print "release: tag-message.txt ends with a blank line" >"/dev/stderr"; bad = 1 }; exit bad }
' "$OUT/tag-message.txt" || die "tag-message.txt is not a message the tag can carry byte for byte"

if [ -n "$DRY" ]; then
	say "dry run done; nothing was uploaded and no tag was made. $OUT/assets:"
	cat "$OUT/manifest.txt" >&2
	exit 0
fi

# --- the draft --------------------------------------------------------------
if [ -z "$DRAFT_ID" ]; then
	DRAFT_ID=$(gh api -X POST "repos/$REPO/releases" -f tag_name="$TAG" -f target_commitish="$HEAD" \
		-f name="$TAG" -F draft=true \
		-f body="The macOS assets of $TAG. release.yml replaces these notes with the changelog when it publishes." \
		--jq .id)
	say "created the draft release $TAG ($DRAFT_ID)"
fi
case $DRAFT_ID in
*[!0-9]* | '') die "draft release id $DRAFT_ID is not a number" ;;
esac
# The draft holds exactly these assets: an earlier run's copies are
# replaced (--clobber; gh finds a draft by its pending tag), and anything
# else is the owner's to look at first.
gh api "repos/$REPO/releases/$DRAFT_ID/assets" --paginate --jq '.[].name' >"$OUT/draft-assets.txt"
while IFS= read -r name; do
	[ -f "$OUT/assets/$name" ] || die "the draft $TAG holds $name, which this run did not make; remove it, then run again"
done <"$OUT/draft-assets.txt"
gh release upload "$TAG" --repo "$REPO" --clobber "$OUT"/assets/*
say "uploaded $(cd "$OUT/assets" && echo *)"
# What --sign may take up again: this commit's build, all of it on the draft.
printf '%s\n' "$HEAD" >"$OUT/built-commit.txt"

tag_release
