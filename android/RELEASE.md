# Releasing the phone app

One source, two apps, told apart by who signs them:

| Build | Where it goes | Who signs what a phone installs |
|---|---|---|
| `play`, a bundle (`.aab`) | Google Play, uploaded by the owner by hand | Google, with a key Google holds (Play App Signing) |
| `free`, an APK | The GitHub release, beside the macOS archives | The project, with a key that is on no server |

They have two application ids, so neither can ever take the other's place on a phone. Neither is built, signed or
uploaded by CI, and no key, password, account or fingerprint of a real key is in this repository.

The words in this file about Google Play and about Google's developer verification come from summaries of Google's help
pages and from memory (2026-12). Nobody has opened the pages from here. Each such line says **(check)**: read Google's
page before you rely on it, then take the mark out.

Nothing is published for others to install before the security review of the app and its release path is done and the
owner has said yes to it (plan `phone-app`, steps B5 and F3). Until the owner has chosen the names, a release has no app
in it at all.

## The version

The version name is the tag's, without its `v`. The version code, the one number Android compares, comes from it:

    MAJOR * 10,000,000  +  MINOR * 10,000  +  PATCH * 100  +  stage

`stage` is N for `-alpha.N` (1 to 29), 30 + N for `-beta.N` (1 to 29), 60 + N for `-rc.N` (1 to 38), and 99 for the
release itself, so a release is above each of its candidates.

| Tag | Version code |
|---|---|
| `v0.13.2-rc.1` | 130261 |
| `v0.13.2` | 130299 |
| `v1.0.0-alpha.3` | 10000003 |
| `v1.0.0-beta.3` | 10000033 |

It ends at `v209.999.99`, just below Google Play's limit of 2,100,000,000. A tag the rule has no number for (`-rc1`,
`-dev.1`, a patch of 100) is refused, and that release has no app. The rule is computed in one place, `phoneVersion` in
`cmd/releasekit/android.go`: `go run ./cmd/releasekit android-version -tag vX.Y.Z` prints both.

Google Play takes each version code once, for good, whatever became of the upload **(check)**. So upload a bundle only
after its tag is published. A bundle with a fault needs a new tag.

## Set up once

### 1. The three names

In `gradle.properties`: `seamless.phone.id.play`, `seamless.phone.id.free` and `seamless.phone.name`. They are the
owner's to choose and cannot be changed once a phone or a store has them. `checkNames` and `android.sh` refuse a release
while one is a placeholder. The change is a pull request like any other.

### 2. Three keys

| Key | Signs | If it is lost |
|---|---|---|
| `apk` | The APK beside the release | No update of that app is possible any more. A new application id, and every phone installs and pairs again |
| `upload` | The bundle, for Google Play alone | Google takes a new one, asked for in the console **(check)** |
| `transparency` | A list of the bundle's code (code transparency) | A new one from the next release on, announced with it |

Three, and never one for two purposes: the `apk` key must not reach Google, and whoever may upload must not be able to
vouch for what was uploaded. `android.sh` refuses two that are one.

```bash
mkdir -p -m 700 ~/.config/seamless-release
cd ~/.config/seamless-release
umask 077
KEYTOOL="/Applications/Android Studio.app/Contents/jbr/Contents/Home/bin/keytool"
for key in apk upload transparency; do
  "$KEYTOOL" -genkeypair -keystore android-$key.p12 -storetype PKCS12 -alias $key \
    -keyalg RSA -keysize 4096 -sigalg SHA256withRSA -validity 10950 -dname "CN=Seamless phone app"
done
```

- `keytool` asks for a password twice for each store. Use three long ones, from a password manager.
- The name after `CN=` is public: it is in every APK. Put no person, company or account in it that should not be.
- 30 years of validity: Google Play asks for one beyond 2033 **(check)**, and an APK key can never be replaced.
- RSA, for all three. `bundletool` takes nothing else for `transparency`, and no less than 3,072 bits.

Then the settings `android.sh` reads. They hold no password.

```bash
for key in apk upload transparency; do
  "$KEYTOOL" -exportcert -keystore android-$key.p12 -alias $key -file android-$key.cer
  printf '%s.store=android-%s.p12\n%s.alias=%s\n%s.cert=%s\n' $key $key $key $key $key \
    "$(shasum -a 256 android-$key.cer | cut -d' ' -f1)" >> android.conf
done
cat android.conf
```

The `cert` lines are what every release is held to: a store swapped later stops the release. Keep a copy of the three
digests somewhere else too, and never in this repository, an issue or a commit.

**Two copies of `android-apk.p12` and `android-transparency.p12`, off this Mac, now**, and their passwords in another
place than the files. Open one of the copies once, to know that it opens: `"$KEYTOOL" -list -keystore <copy>`.

Whoever runs a program as the owner's own user can read these files, and the password when it is typed. That is the same
floor as for everything else on that Mac. Keep the release to a Mac that runs no agent as that user.

### 3. The tools

Android Studio (its Java is the JDK the release is built with), and in the Android SDK `platforms;android-37.0` and
`build-tools;36.0.0`. The first build fetches the libraries, each held to its sha256 in
`gradle/verification-metadata.xml`. go and gh, as for the rest of the release.

### 4. Google Play

The entry, made once by the owner in the organization's developer account:

1. **The account is an organization's.** Personal accounts opened after 2023-11-13 have to keep 12 testers for 14 days
   before they may publish; that organizations do not rests on a community guide **(check)**. If the console asks for
   the testers, it says so on the app's dashboard.
2. **Create the app**: the store name, English (United States), an app, free.
3. **App signing.** Let Google make the key that signs for phones. Never upload `android-apk.p12` there: the choice is
   offered, and it would give Google the key of the APK beside the release. The first bundle you upload registers the
   `upload` key **(check)**.
4. **Nothing that changes the code after the upload.** Leave Google Play's automatic protection of the app off **(check
   its name and place)**: code transparency does not hold for a build that Google changed.
5. **Who may upload.** The right to release to any track is as good as the key: see "If a key or the upload right is
   stolen". Give it to the owner alone, on an account with a hardware security key. No service account, no API access,
   no CI. Look at the list of users at every release.
6. **The reviewer's way in.** The reviewer has no server and gets no address of a real one. Under app access, say that
   everything can be seen without an account in the app's demo mode, and how it is opened. The demo mode holds no key
   and reaches no server: it shows made-up requests, and its buttons do nothing outside the phone. **It is not built
   yet**, and the app cannot be reviewed without it.
7. **The forms**: the listing's words, the data-safety answers and the permissions are in `store/`. The privacy policy
   needs a page on the web **(check)**; its text is in `store/data-safety.md`.
8. **The test track.** Internal testing, with the owner's own address as the first tester.

### 5. Developer verification, for the APK beside the release

From 2027 on, phones certified by Google install an app from outside Google Play only when its application id and its
signing certificate are registered with Google, by a developer who has shown who they are; some countries started in
2026 **(check: developer.android.com/developer-verification)**. So before the first release with an APK:

- see whether the organization's Play account covers it, or the separate console for developers outside Google Play;
- register `seamless.phone.id.free` with the `apk` certificate's SHA-256. The proof of ownership is reported to be an
  APK signed with that key, which holds a text the console gives **(check)**: a one-off build, never a release;
- do it even if the owner is the only one who installs it. An id that somebody else registers first is lost.

It gives Google a say over the APK, not a key to it.

## A release

On the owner's Mac, on the release's commit (`docs: prepare vX.Y.Z`, on main, green), with the settings above:

1. **Try it on a phone.** `store/device-checklist.md`, all of it, on a build of this commit.
2. **The app:**

   ```bash
   scripts/release/android.sh vX.Y.Z
   ```

   It asks for the three passwords first, then builds, signs and checks for a few minutes. What it checks, on the
   finished files: the application id, the version, the permissions against `store/permissions.txt`, that nothing is
   debuggable, the signature schemes v2 and v3, the certificate against `android.conf`, the bundle's signature and its
   code transparency. It builds the APK a second time in another folder and compares. Then it puts two files on the
   tag's draft, `seamless-phone_X.Y.Z_android.apk` and `seamless-phone_X.Y.Z_play-transparency.pem`, and leaves the
   bundle in `dist/android-X.Y.Z/play/`.
3. **The macOS half, on the same commit:** `scripts/release/macos.sh vX.Y.Z`. It takes the two files over into the one
   manifest, and writes that into the signed tag. From here on the app is like every other asset: CI holds the draft to
   the tag, `checksums.txt` lists the app, and the owner's hardware key signs that. Go on in `scripts/release/README.md`
   at "Push the tag".
4. **When the release is published, upload the bundle by hand:** Play Console, the app, Testing, Internal testing,
   Create new release, `dist/android-X.Y.Z/play/seamless-phone_X.Y.Z_play.aab`. The console shows the upload certificate
   and the version code: compare both with what `android.sh` printed.
5. **Install it from the test track, and check Google's copy** (below). Only then a wider track.

The bundle is no asset of the GitHub release, and `releasekit` refuses a manifest that names one: no phone can install
it, and it would be a second download with the same name to be careful about.

Run `android.sh` again and it starts from nothing. After `macos.sh` has made the tag it refuses: the tag's manifest
cannot take the app any more. A release without the app is `macos.sh` without `android.sh`, and `macos.sh` says so.

## Try it

```bash
scripts/release/android.sh vX.Y.Z --dry-run
```

This does all of it, with three throwaway keys in a temporary folder that is gone at the end, and stops before the
draft. It asks GitHub nothing. Its output is in `dist/android-X.Y.Z-dry-run/`, a name `macos.sh` never looks at. The
names come from `gradle.properties`; while those are placeholders, give some on the command line, never in a file:

```bash
scripts/release/android.sh vX.Y.Z --dry-run -Pseamless.phone.id.play=dev.sample.phone \
  -Pseamless.phone.id.free=dev.sample.phone.free '-Pseamless.phone.name=Sample phone'
```

Without a network add `--offline`, and everything has to be in the Gradle home. Lint is a library of its own there:

    Could not resolve com.android.tools.lint:lint-gradle:32.4.0.
      > No cached version of com.android.tools.lint:lint-gradle:32.4.0 available for offline mode.

`--no-lint` leaves it out, in a dry run alone (it passes `-x lintVitalPlayRelease -x lintVitalFreeRelease` to Gradle). A
release always passes lint.

## One source, one APK

The same commit gives the same APK, byte for byte, in any folder. Anyone can hold the published one to the source, with
no key and no account. It takes git, go, the JDK and the SDK of `README.md`, and a network for the first run:

```bash
git clone https://github.com/arctop/seamless && cd seamless && git checkout vX.Y.Z
curl -LO https://github.com/arctop/seamless/releases/download/vX.Y.Z/seamless-phone_X.Y.Z_android.apk
scripts/release/android-compare.sh vX.Y.Z seamless-phone_X.Y.Z_android.apk
```

    seamless-phone_X.Y.Z_android.apk: v2 signature, v3 signature, padding
    .../free-unsigned.apk: unsigned
    equal but for the signing block (sha256 without it: ...)

An APK's signature is a block of its own, between its last file and its directory. "Equal" means that without this block
the two are the same bytes, and that the block holds signatures and nothing else. On any other difference the command
names the files and fails. That the APK is the owner's is another question, answered by `checksums.txt` and the owner's
signature on it:

```bash
curl -LO https://github.com/arctop/seamless/releases/download/vX.Y.Z/checksums.txt
curl -LO https://github.com/arctop/seamless/releases/download/vX.Y.Z/checksums.txt.sshsig
go run ./cmd/releasekit verify-owner -require -tag vX.Y.Z -checksums checksums.txt -sig checksums.txt.sshsig
grep seamless-phone_X.Y.Z_android.apk checksums.txt | shasum -a 256 -c
```

What keeps it so:

- `scripts/release/android-build.sh` builds what git has of the commit, in a new folder, with a bare environment and no
  build cache. The release and the comparison both use it.
- `app/build.gradle.kts` leaves out of the APK what a machine would add: the commit's hash as the plugin finds it, or
  not, in a `.git` folder (`vcsInfo`), the libraries' native code stripped only where an NDK is installed
  (`keepDebugSymbols`), and Google's encrypted list of libraries (`dependenciesInfo`).
- `apksigner` keeps the alignment it is given (`--alignment-preserved`). Without that it packs the same files another
  way.
- Every library and tool is one exact version with one sha256.

Tried, on one Mac: another folder with a space in its name, another time zone, language and number of workers, a build
over an earlier one, and JDK 27 instead of Android Studio's 25. Not tried: Linux or Windows, and a Mac with an NDK.

## Google's copy

Google signs what phones install from Google Play. So an update that a phone takes for this app can come from Google,
from whoever can compel Google, and from whoever may upload. Code transparency is the check: a list of the SHA-256 of
every code file in the bundle, signed with the `transparency` key, which Google never holds. The phone does not look at
it. A person has to, with the certificate from the release (`seamless-phone_X.Y.Z_play-transparency.pem`, which the
owner's signature covers), the app installed from Google Play and the phone on a cable with USB debugging on:

```bash
java -jar bundletool.jar check-transparency --mode=connected_device --package-name=<the Play application id> \
  --transparency-key-certificate=seamless-phone_X.Y.Z_play-transparency.pem
```

- `bundletool` is Google's (github.com/google/bundletool). Here, without a download: `./gradlew
  :app:bundletoolClasspath`, then `java -cp "$(cat app/build/bundletool.classpath)"
  com.android.tools.build.bundletool.BundleToolMain check-transparency ...`
- **Read the words, not the exit code.** It ends with success when another key signed the list. Both lines have to be
  there: "Code transparency signature verified for the provided code transparency key certificate." and "Code
  transparency verified: code related file contents match the code transparency file."
- It covers the code, not the pictures, the texts or the manifest.
- Look after every upload, from a phone that took the update.

The signed list can be held to the source as well, because the bundle is built from the tag as repeatably as the APK:

```bash
scripts/release/android-build.sh vX.Y.Z vX.Y.Z /tmp/seamless-phone --play
unzip -p /tmp/seamless-phone/play-unsigned.aab base/dex/classes.dex | shasum -a 256
adb shell pm path <the Play application id>          # then: adb pull <the path of base.apk>
unzip -p base.apk classes.dex | shasum -a 256        # the same, and so for each classesN.dex
```

## If a key or the upload right is stolen

Whoever has the `apk` key can make an update that a phone takes for this app, if they get the file onto the phone.
Whoever may upload to the Play entry does not even need that: Google delivers it to every phone by itself. The `upload`
key alone is worth nothing without the right to upload.

Such an app keeps this app's keys. It cannot take them off the phone, cannot use the approving key without a finger on
the sensor, and cannot enroll a key, turn a lock off, restore a backup or sign a warrant. But it reads what the phone
reads, and it shows one decision and has another signed. **The two worst things it can do with one touch:**

1. **Approve an agent's access to a locked project**, while the screen shows something harmless.
2. **Open a locked project for up to 3 hours** and copy out what the phone can read of it.

The server's setting that keeps phones away from locked projects takes both away; it is off by default.

What to do, in this order:

1. **Revoke every phone, at the computer:** Revoke on the console's Devices page, or `seamlessd devices revoke <name>`
   on the server. It works from the phone's next request on. It ends the phone's session and its unlocks, and the access
   to locked projects that its key had approved. The keys of a revoked phone are worth nothing.
2. **Read what was decided from it.** Each decision is in the event log with the phone's name (`access.phone_decision`,
   `access.console_unlocked`). Two things are not undone by the revocation: what an agent has read, and a move of an
   item to another project.
3. **Stop the update.**
   - The upload right: in the Play Console, halt the release, take the user out, sign out every session, then upload a
     clean build with a higher version code. Phones take only a higher one.
   - The `apk` key: mark the GitHub release a prerelease if the file came from there, and say where people get the app
     that the APK of that id is not to be trusted any more.
4. **Replace the key.**
   - `upload`: ask for a new one in the Play Console **(check: under app signing, "request upload key reset")**. The key
     that signs for phones is not affected.
   - `transparency`: a new one, and the reason in the release notes.
   - `apk`: there is no recall. An APK can name a successor key, but a phone that has not seen it goes on trusting the
     old one. A new application id, a new key, a new registration with Google, and every phone removes the old app.
5. **Pair again,** with a build whose APK or code transparency has been checked as above.

A theft shows in two places only if somebody looks: Google's copy (above), and the list of what was decided from each
phone. A lost phone is another matter, and a smaller one: revoke it, and pair the next.
