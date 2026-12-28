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
owner has said yes to it (plan `phone-app`, steps B5 and F3). Until `android.sh` has run for a tag, with the three keys
below, that release has no app in it at all.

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

In `gradle.properties`, chosen by the owner:

| | |
|---|---|
| `seamless.phone.id.play` | `com.arctop.seamless.phone` |
| `seamless.phone.id.free` | `com.arctop.seamless.phone.free` |
| `seamless.phone.name` | `Seamless`, under the icon and as the store's title |

The two ids cannot be changed once a phone or a store has them: another id is another app. The name can, by a pull
request like any other and in the store's listing. `checkNames` and `android.sh` refuse a release while one is a
placeholder, which is what a fork that wants its own names starts from.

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

Keep them under `/Users` or on another volume, outside this repository: that is what the build cannot read ("The build
and the keys", below). `android.sh` refuses a key store anywhere else.

### 3. The tools

Android Studio (its Java is the JDK the release is built with), and in the Android SDK `platforms;android-37.0` and
`build-tools;36.0.0`. go and gh, as for the rest of the release.

**Gradle's checksum, before the first release.** Gradle checks every library, and nothing checks Gradle until its
checksum is in the source. Open gradle.org/release-checksums, find the version that
`gradle/wrapper/gradle-wrapper.properties` names (`gradle-9.6.0-bin.zip`: "Binary-only (-bin) ZIP Checksum"
**(check the words)**), and add this line under `distributionUrl`, by pull request:

    distributionSha256Sum=<the 64 hex digits>

Until it is there no release is built, and `android-compare.sh` refuses too; a dry run says so and goes on. Whoever
changes the version of Gradle changes this line with it.

A release has a Gradle home of its own, `~/.gradle-seamless-release`, because the checksum is compared only when Gradle
is fetched: a Gradle that was unpacked before is taken as it is. So the first release needs a network and some minutes
to fetch Gradle and the libraries. Delete that folder whenever you want all of it fetched and checked again.

### The build and the keys

The build is other people's code: Gradle, its plugins, the libraries. It signs nothing, but it runs on the Mac that has
the keys, and as the same user. `android.sh` keeps the two apart as far as a script can:

- Both builds run in a sandbox of macOS. In it, and in whatever a build leaves behind, no key store can be read, no
  terminal opened, no other process signaled or looked into, and nothing written but the build's folder and the release's
  Gradle home.
- It asks for the passwords only after both builds have ended and the APK has passed the comparison. Before that, and
  before each signature, it looks for processes a build left running. It names them and stops; you end them.
- A password goes to the signing tool through a pipe: never into a file, a command line, an environment or a log. The
  Java that reads it lets no debugger and no other Java attach. `bundletool`, which signs too and comes out of the
  Gradle home, runs from copies held to their checksums.

**What stays:** the build and the keys have one user. The sandbox is a tool Apple calls deprecated, and a fault in it,
or in macOS, puts the key stores back in reach. The build keeps the network. Both builds share the Gradle home, so code
that changes it in the first one runs in the second too, and the comparison cannot see that. The search for processes
finds the careless one, not the one that hides. And whatever else runs as the owner, an agent for one, is in no sandbox:
it can copy the key stores and wait for a password. So release from a Mac that runs no agent as that user. The `apk` key
can never be replaced, which is what makes this worth more than a script. Two ways remove it; neither is built:

- **The build under another account of the Mac**, one that cannot read the owner's home. `android.sh` would start
  `android-build.sh` through `sudo -u <that account>`, with a Gradle home and an SDK that account can read, take the
  unsigned files from a folder both can reach, and end every process of that account before it asks for a password.
- **The `apk` key on a hardware token**, where it can be used but not copied. `apksigner` signs through a PKCS#11
  library (`--ks NONE --ks-type PKCS11 --provider-class sun.security.pkcs11.SunPKCS11 --provider-arg <its settings
  file>` **(check, with the token)**). `android.conf` would need a `store.type` and that file's path, and the prompt
  would be for the PIN. A program that runs as the owner could then still ask the token for a signature, with the PIN
  and the touch, but not take the key away. The key has to be made there, or moved there before the first release.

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
   and reaches no server: it shows made-up requests, and its buttons do nothing outside the phone. It opens from the
   first screen of an app that is not paired, "Look around with made-up items".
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

   It builds, builds the APK a second time in another folder and compares, for a few minutes. **Then** it asks for the
   three passwords, signs and checks. If it stops because a process of the build still runs, find out what that is
   before you end it and start again: no build of this app should leave one. What it checks, on the finished files: the
   application id, the version, the permissions against `store/permissions.txt`, that nothing is debuggable, the
   signature schemes v2 and v3, the certificate against `android.conf`, that signing changed nothing but the signature,
   the bundle's signature and its code transparency. Then it puts two files on the tag's draft,
   `seamless-phone_X.Y.Z_android.apk` and `seamless-phone_X.Y.Z_play-transparency.pem`, and leaves the bundle in
   `dist/android-X.Y.Z/play/`.
3. **The macOS half, on the same commit:** `scripts/release/macos.sh vX.Y.Z`. It takes the two files over into the one
   manifest, and writes that into the signed tag. From here on the app is like every other asset: CI holds the draft to
   the tag, `checksums.txt` lists the app, and the owner's hardware key signs that. The bytes on the draft are held to
   `checksums.txt` when the owner signs, and once more right before the release is published. Go on in
   `scripts/release/README.md` at "Push the tag".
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
names come from `gradle.properties`; to try others, give them on the command line, never in a file:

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

**First, whether a download is the owner's.** A phone does not ask: it installs an APK whoever signed it, and only later
updates are held to the first one's key. So hold the file to the owner's signature before you install it:

```bash
git clone https://github.com/arctop/seamless && cd seamless && git checkout vX.Y.Z
for file in seamless-phone_X.Y.Z_android.apk checksums.txt checksums.txt.sshsig; do
  curl -LO https://github.com/arctop/seamless/releases/download/vX.Y.Z/$file
done
go run ./cmd/releasekit verify-owner -require -tag vX.Y.Z -checksums checksums.txt -sig checksums.txt.sshsig
grep seamless-phone_X.Y.Z_android.apk checksums.txt | shasum -a 256 -c
```

The first of the two last commands says that the owner signed the list, the second that the list has this APK.

**Then, whether it is the source's.** The same commit gives the same APK, byte for byte, in any folder. Anyone can hold
the published one to the source, with no key and no account. It takes git, go, the JDK and the SDK of `README.md`, and a
network for the first run:

```bash
scripts/release/android-compare.sh vX.Y.Z seamless-phone_X.Y.Z_android.apk
```

    seamless-phone_X.Y.Z_android.apk: v2 signature, v3 signature, padding
    .../free-unsigned.apk: unsigned
    equal but for the signing block (sha256 without it: ...)
    this says nothing about who signed it: checksums.txt and the owner's signature over it do

An APK's signature is a block of its own, between its last file and its directory. "Equal" means that without this block
the two are the same bytes, and that the block holds signatures and nothing else. On any other difference the command
names the files and fails, and so it does on a v3.1 signature, a second signer that only newer phones look at: this
project writes none.

What keeps it so:

- `scripts/release/android-build.sh` builds what git has of the commit, in a new folder, with a bare environment and no
  build cache. The release and the comparison both use it. Gradle still reads its home: a script there that every build
  runs (`init.d`) is refused, and settings there (`gradle.properties`) are named, and refused for a release.
- `app/build.gradle.kts` leaves out of the APK what a machine would add: the commit's hash as the plugin finds it, or
  not, in a `.git` folder (`vcsInfo`), the libraries' native code stripped only where an NDK is installed
  (`keepDebugSymbols`), and Google's encrypted list of libraries (`dependenciesInfo`).
- `apksigner` keeps the alignment it is given (`--alignment-preserved`). Without that it packs the same files another
  way.
- Every library and plugin is one exact version with one sha256 (`gradle/verification-metadata.xml`), looked at in each
  build. Gradle is one exact version with one sha256 (`gradle/wrapper/gradle-wrapper.properties`), looked at when it is
  fetched.
- The JDK and Android's own tools are held to no checksum here. `android-build.sh` names the version of the platform and
  the build tools, and takes the JDK that Android Studio brings; that they are Google's rests on Android Studio and its
  SDK manager, which fetched them.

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

The server's setting that keeps phones away from locked projects (`phones.keep_out_of_locked_projects`) takes both away;
it is off by default. A third outlasts the phone: **approve the pairing of another computer or key device**, which then
has access of its own. That setting does not stop it.

What to do, in this order:

1. **Revoke every phone, at the computer:** Revoke on the console's Devices page, or `seamlessd devices revoke <name>`
   on the server. It works from the phone's next request on. It ends the phone's session and its unlocks, and the access
   to locked projects that its key had approved. The keys of a revoked phone are worth nothing.
2. **Undo what was decided from it.** The revocation undoes nothing else, so go through these by hand:
   - **A computer or key device that the phone paired stays paired.** The console's Devices page lists every one. In the
     event log, `access.device_paired` names the key that approved it (`credential`); the phone's own pairing names the
     same key. Revoke each of those, and any you do not know.
   - **Every other signed decision stands**: a cleared gate, an approved plan or batch of tasks, a released held write,
     an applied proposal, an approved lock. Each is in the event log with the phone's name (`access.phone_decision`; an
     unlock is `access.console_unlocked`). Take back what you did not decide.
   - **What an agent or the phone has read is read**, and an item that was moved to another project stays there until
     you move it back.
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
