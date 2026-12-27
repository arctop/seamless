# The store's questions, and the answers

For Google Play's "App content" pages. The questions are written down from memory (2026-12), so their words and their
order may differ: the console's form is what counts. **(check)** marks an answer that rests on a definition of Google's
which has to be read in full first (support.google.com/googleplay/android-developer/answer/10787469).

The owner gives these answers in the owner's name. Read them again whenever `permissions.txt` or the libraries change.

## Data safety

**1. Does your app collect or share any of the required user data types? No (check).**

What leaves the phone goes to one place, the server that the owner of the phone set up and runs. The project has no
server in between, gets no copy, and could not read what passes: the connection is TLS from the phone to that server,
and the app goes on only when the server's certificate is the one it was paired with, or, where a public authority
vouches for the server, one for the same name that such an authority vouches for. Google's definition of "collected" is
data sent off the phone, but it leaves out data that only the sender and the recipient can read (end-to-end
encryption). Here both are the owner. "Shared" is data handed to a third party, and there is none.

What each kind of data does, so that the answer can be checked, and so that the table is ready if Google reads its
definition more strictly:

| Google's type | In the app | If "No" is not accepted |
|---|---|---|
| Location | Not asked for, not used | Not collected |
| Personal info (name, address, ids) | None. The name typed for the phone goes to the owner's server | Collected: "Other info", app functionality, required |
| Financial info, health and fitness | None | Not collected |
| Messages | The text of a decision, such as a gate's note, goes to the owner's server | Collected: "Other in-app messages", app functionality, optional |
| Photos and videos | The camera reads the pairing code. No picture is kept or sent | Not collected |
| Audio, files, calendar, contacts | Not asked for | Not collected |
| App activity | Which decision was made goes to the owner's server, signed: that is what the app is for | Collected: "Other user-generated content", app functionality, required |
| Web browsing | None. Warrants open in the phone's own browser, on the owner's server | Not collected |
| App info and performance | No crash reports, no diagnostics. The app's version goes to the owner's server at pairing | Not collected |
| Device or other ids | No advertising id, and no address of a push service | Not collected |

**Answer it again when push is in the app** (phase 2; the first version has none). An address made for this app then goes
to the owner's server: "Device or other IDs", app functionality, optional. Google push learns that this phone was woken,
and when, but not what waits: the wake-up is encrypted for the phone and holds a kind, an id and a time. The app asks
Google Play services for the address to be woken at. Whether that makes it "collected" or "shared" is Google's to define
**(check)**.

**2. Is all of the user data encrypted in transit? Yes.** Cleartext is off for the whole app (`usesCleartextTraffic`,
and `network_security_config.xml`), and `checkManifest` stops a build where it is not.

**3. Can users ask for their data to be deleted? Yes, by themselves.** Everything is on the owner's own server, and the
owner deletes it there. On the phone, "Unpair" removes the keys and all the app holds; so does removing the app. The
project has nothing to delete.

**4. Can users make an account in the app? No.** There are no accounts. Pairing makes two keys on the phone, known to
the owner's server alone.

**5. Security practices.** An independent security review: No, until there is one by somebody else. Families policy:
does not apply.

## The other pages

| Page | Answer | Why |
|---|---|---|
| Privacy policy | A page on the web with the text below | The store asks every app for one **(check)** |
| App access | "Parts of the app are restricted", with the way into the demo | A reviewer has no server. Say where to tap, that it needs no account, and that the demo reaches nothing |
| Ads | No ads | There are none, and no library that could show one (`checkLibraries`) |
| Advertising id | Not used | The permission `AD_ID` is not in `permissions.txt`, so a release with it is refused |
| Content rating | A utility. No violence, no gambling, no chat with strangers, no purchases | The app shows the owner's own work |
| Target audience | 18 and over | It is a tool for work. No content is meant for children |
| News, government, financial features, health | None of these | |
| Foreground services, full-screen notifications, exact alarms | Not used | None is in `permissions.txt` |
| Encryption and export rules | The app uses the phone's own TLS and the standard signatures of its key store | The owner reads the statement before agreeing to it |

## Permissions

`permissions.txt` holds each one with its reason, and `android.sh` refuses an app that asks for another. The ones the
first version is expected to add, with the words for them, once the code that needs them is in:

| Permission | Reason to write down |
|---|---|
| `android.permission.INTERNET` | Talks to the owner's server, and to nothing else |
| `android.permission.ACCESS_LOCAL_NETWORK` | Reaches the owner's server when it is on the network the phone is on (Android 17 and later). Asked for at pairing |
| `android.permission.USE_BIOMETRIC` | The fingerprint for each decision, and to open the app |
| `android.permission.HIDE_OVERLAY_WINDOWS` | Keeps other apps' windows off its screens (Android 12 and later). Nobody is asked |
| `android.permission.CAMERA` | Scans the pairing code on the server's screen. Asked for at that moment |
| `android.permission.POST_NOTIFICATIONS` | Says that something waits. Asked for when the owner turns it on |
| `android.permission.ACCESS_NETWORK_STATE` | Android wants it of a job that runs on a network only: the look every 15 minutes |

None of these needs a declaration of its own in the console **(check)**.

## The privacy policy

A page on the project's site, in these words, with a date and a way to write to the project:

> **The Seamless phone app: privacy**
>
> The app is a remote control for a Seamless server that you run yourself. What you read and decide in it passes between
> your phone and your server, encrypted, and nowhere else. We run no service for the app, we have no account for you,
> and we receive nothing from it.
>
> On your phone the app keeps two keys in the phone's secure hardware, the address and the certificate of your server,
> and your settings. It keeps nothing of what it shows from a locked project. None of this is in the phone's backups.
> Unpairing or removing the app deletes it.
>
> If you turn notifications on, the app asks your server about every 15 minutes whether something waits. Nobody else is
> asked or told.
>
> The app shows no ads and has no analytics and no crash reports. The camera is used to scan the pairing code, and no
> picture is kept.
>
> If you installed the app from Google Play, Google knows that you did, under its own policy.

When push is in the app, the third paragraph is replaced by this one, and not before:

> If you turn notifications on, your server wakes the phone through Google's push service, or through another push
> service you chose. That service learns that your phone was woken, when, and by which server. It cannot read the
> wake-up, which says only that something waits, of what kind, its number and the time.
