# The phone app

An Android app for the owner of a Seamless server: what waits, decided from a phone with a fingerprint, and the work
and the Diary to read. What it does for the owner is in `../docs-src/guides/your-phone.md`.

| Folder | Holds |
|---|---|
| `core/` | What a phone does with bytes: a strict parser, the messages its keys sign. No Android, no library |
| `app/` | The app: Compose, one activity. `play` is Google Play's build, `free` the APK beside the release |

`core`'s contract is `../internal/phonemsg/testdata/vectors`, which the server's tests write. Read the README there
first. `app`'s tests also read the owner API's golden answers (`../internal/ownerapi/golden`) and the wakes the server's
sender makes (`../internal/push/testdata/wakes.json`). A debug build carries those answers, for its scenes of the Work
tab and the Diary; a release does not. All are the server's very files, never copies: this folder does not build without
the repository around it.

## Build and test

It takes a JDK (17 or newer), and an Android SDK with platform 37 and build-tools 36.0.0.

    export JAVA_HOME=... ANDROID_HOME=...
    ./gradlew :core:test :app:testFreeDebugUnitTest :app:testPlayDebugUnitTest assembleDebug
    ./gradlew :app:lintFreeDebug :app:lintPlayDebug

The APKs are under `app/build/outputs/apk`. No emulator is needed: `app`'s tests draw the screens on the JVM
(Robolectric). They fetch an Android of their own on the first run, into `~/.m2`.

Without a network, add `--offline`. Everything has to be in the Gradle home by then. Lint is a large library of its own,
fetched the first time it runs.

CI (`.github/workflows/android.yml`) runs the same on a change here or to those files, and on nothing else.

## What a build refuses

`app/build.gradle.kts` holds every variant to these, and no APK is assembled past them:

- **The manifest** (`checkManifest`): no backup and no transfer to another phone, no cleartext, nothing exported but the
  launcher's start, no URL scheme, no permission that is not on the list.
- **The libraries** (`checkLibraries`): only from the groups on the list. No analytics, no crash reports, no Firebase,
  and nothing of Google's services in the `free` build. Each group has its line in `res/raw/licenses.txt`, which the app
  shows at the end of "This phone".
- **The names** (`checkNames`), for a release alone: the application ids and the app's name are in `gradle.properties`,
  chosen by the owner, and no release is built with a placeholder. The ids cannot be changed once a store has them.
- **Every file from elsewhere**, by its SHA-256 (`gradle/verification-metadata.xml`).

A permission or a library is added to its list on purpose, in the change that needs it.

## A new library

Pin it in `gradle/libs.versions.toml`, then let Gradle write the checksums, with a network:

    ./gradlew --write-verification-metadata sha256 fetchForEverySystem :core:test :app:testFreeDebugUnitTest \
        :app:testPlayDebugUnitTest assembleDebug :app:lintFreeDebug :app:lintPlayDebug

Read the change to `verification-metadata.xml`: it should name the library, and what it brings. `fetchForEverySystem` is
there because one tool of the build is another file on Linux, macOS and Windows, and CI needs the one for Linux.

## Not here

No signing key, no store account and no name of either. A release build is unsigned.

Releasing: `RELEASE.md`. What the store is told, and the owner's device checklist: `store/`.
