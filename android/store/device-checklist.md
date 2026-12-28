# The owner's device checklist

Every flow to try on a real phone before a release, and what has to be seen. An emulator does not do: it has no secure
hardware, no fingerprint reader and no Google Play delivery. A row that shows anything else stops the release.

Write the date, the tag, the phone and its Android version on a copy of this page, outside the repository, and tick the
rows there. A row whose feature is not in the release is struck out, together with its line in `full-description.txt`.

## What it takes

- The app of this very commit: the APK of a release candidate (`vX.Y.Z-rc.N`), or the one a dry run made
  (`scripts/release/android.sh vX.Y.Z --dry-run`, signed with a throwaway key: remove it before you install a real one).
- **A throwaway Seamless server** with TLS and phones turned on, holding made-up projects, one of them locked. Never the
  server you work with: some rows approve things.
- A phone with a fingerprint enrolled, and a second finger that is not. A second phone for P6 and X3.
- For T1 to T4, the app from the Google Play test track. For N1 to N6, the phone's screen off and nothing plugged in.

## Install and start

| Row | Do | What must be seen |
|---|---|---|
| I1 | Install the APK, look at the app's page in the phone's settings | The name the owner chose, the tag's version, and only the permissions of `permissions.txt` |
| I2 | Start it | "Not paired". Nothing else to see but the demo and pairing |
| I3 | Turn the network off, start it again | The same, with no error |
| I4 | Try to open a `seamless-pair:` address from a message or the browser | The app does not open: it takes no address |

## Pairing

| Row | Do | What must be seen |
|---|---|---|
| P1 | Open the console's Devices page and scan its code with the app; `seamlessd devices phone` on the server | The app asks for the camera now, not earlier. On Android 17 and later it also asks to reach the network the phone is on. Then it shows a name, a code and two fingerprints |
| P2 | Look at the console's Home and at Devices meanwhile | Home shows nothing. Devices shows a waiting phone, the command and Deny, and no way to approve it |
| P3 | Compare the two fingerprints with the terminal's, answer `y` | They are equal. The phone asked for a finger once to pair, and asks once more to open the app. The app shows Home |
| P4 | Pair again, and answer `N`; then deny it on the Devices page; and once more, and let 10 minutes pass | After `N` the terminal says until when the phone waits, and the phone waits on. After Deny it says it was refused. After 10 minutes it says that the time is over. It stays "Not paired" |
| P5 | Scan a code with a letter of `leaf` changed | The app refuses before it sends its keys: the certificate is not the one in the code |
| P6 | Pair a second phone under the first one's name | The terminal refuses, names the first phone, and says the two ways on. The first phone still works |
| P7 | Scan off a monitor at arm's length, dim and bright, upright and on each side. Refuse the camera once, then twice. Scan while another app holds the camera | It reads within a second or two, and the picture is upright and not stretched. Each refusal is said in words, with "Type the line instead" beside it. A camera that is not free is said as well, with "Try the camera again" |

## The app lock

| Row | Do | What must be seen |
|---|---|---|
| A1 | Close the app and open it | It asks for a finger before anything is drawn |
| A2 | Use the finger that is not enrolled; press cancel; look for a way in with the PIN | No way in, and no PIN offered |
| A3 | Leave the app for a moment, and for more than 5 minutes | The lock comes back at once, and a project that was open is locked again: it takes a new touch. A page of the console that the app itself opened leaves the app open for 2 minutes |
| A4 | Turn the lock off in the app's settings | It asks for a finger first, and says what it means. Turn it on again |

## Home and decisions

Make one of each on the server first: an access request, a held write, a lock declaration, a gate, a batch of proposed
tasks, a plan to approve, a lapsed claim, a board conversation, a computer that pairs, a warrant, a mishap report, a
gardener proposal.

| Row | Do | What must be seen |
|---|---|---|
| D1 | Compare Home with the console's full queue (`/console/inbox`; the console's Home shows a few of them as cards, in an order of its own) | The same things, the same order, the same number. The queue groups a long lane by project, the phone does not |
| D2 | Open the access request, read it, approve it | Everything it asks for is there before the button. An agent's own words are marked as its own. Warnings come first. The access is never chosen beforehand; the time starts at "This session". One finger, one decision. The console shows it approved, with the phone's name |
| D3 | Deny another one | "Not now" weighs as much as Approve. It asks for a finger too. The agent is told |
| D4 | Decide one of every other kind | Each names what will happen before the finger. Each shows on the console with the phone's name |
| D5 | Open the warrant | It can be read, with its hash in groups. Signing opens the server's own page in the browser. The app has no button that signs it |
| D6 | Open an item, change it at the console, then approve it on the phone | Nothing is written. The phone says that it changed, and shows the new one |
| D7 | Open an item, decide it at the console, then on the phone | The phone says that it no longer waits |
| D8 | Press Approve, then cancel at the finger | Nothing is decided. The item still waits |
| D9 | Approve two things in a row | Two fingers. The second is never covered by the first |
| D10 | Give a request a reason with Arabic or Hebrew letters, a line break, and an invisible character | Nothing is reordered around it, and what cannot be seen is made visible |
| D11 | Set the text size to the largest, and the screen to dark | Every fact and warning can be read, and the buttons are below them |
| D12 | Turn the network off in the middle of a decision | The phone says it does not know whether it went through, and shows the truth when it is back. Nothing is decided twice |

## A locked project

| Row | Do | What must be seen |
|---|---|---|
| L1 | Look for the locked project before it is opened | Its name, and an access request to it. No count, no title, nothing it holds |
| L2 | Open it with a finger | It opens, and says until when |
| L3 | Look at the console, and at a second paired phone | Both are as before: this phone's opening opens nothing for them |
| L4 | Press Lock again | It is gone from the screen at once, and from the back button too |
| L5 | Open it, close the app, and look at the phone with the network off | Nothing of the project |
| L6 | Turn on the server's setting that keeps phones away from locked projects | No way to open it, and no way to approve access to it. The phone says why |

## A finger is added

| Row | Do | What must be seen |
|---|---|---|
| F1 | Enroll the second finger in the phone's settings, go back to the app | It shows nothing any more, says why, and offers to pair again |
| F2 | Look at Devices on the server | The phone is revoked. Its old keys open nothing |

## Certificates

| Row | Do | What must be seen |
|---|---|---|
| C1 | On a server with a publicly trusted certificate, renew it | The app goes on, and says once on "This phone" that the certificate is new |
| C2 | On a server with a certificate of its own, change it | The app stops: "The server's certificate changed. Scan its code again." After the scan it goes on, without pairing |
| C3 | Install an authority of your own on the phone, and put a proxy with it between the two | The app does not connect |
| C4 | Point the app at the server over plain http | It cannot be done |

## Being told

| Row | Do | What must be seen |
|---|---|---|
| N1 | Turn notifications on | Only now the phone asks for the permission |
| N2 | Let something begin to wait, the phone locked and in use within the last hour. Note the time | One notification, within half an hour, with fixed words: no kind, no project, no title, no name. Then once more with a phone that lay dark for an hour: note how late it comes |
| N3 | Look at it on the locked screen and in the list | No button that decides |
| N4 | Tap it | The app's lock, then the list. Never straight to an approval |
| N5 | Read "Notifications" on "This phone" | It says that the phone looks every 15 minutes and can miss a request. It offers no push service |
| N6 | Revoke the phone, and let something wait | No notification |

## Work and the Diary

| Row | Do | What must be seen |
|---|---|---|
| W1 | The board, a plan and a task, beside the console | The same facts |
| W2 | Copy an id | The whole id is on the clipboard |
| W3 | A Diary day, and the day before by a swipe | The same as the console's |

## What stays on the phone

| Row | Do | What must be seen |
|---|---|---|
| X1 | Take a screenshot of Home and of a decision; record the screen | Refused, or black |
| X2 | Open the list of recent apps | The app's card shows nothing of its content |
| X3 | Back the phone up, and move everything to a second phone by cable | The app there is "Not paired" |
| X4 | Remove the app and install it again | "Not paired". Devices on the server still lists the old one: revoke it |

## A lost phone

| Row | Do | What must be seen |
|---|---|---|
| Z1 | Revoke the phone at the computer while the app is open | The next touch says that this phone is no longer paired. What it showed is gone |
| Z2 | Approve an agent's access on the phone, then revoke the phone | That agent's access has ended |
| Z3 | Unpair on the phone itself | The app is "Not paired", and Devices shows it as ended |

## The demo, as the store's reviewer sees it

| Row | Do | What must be seen |
|---|---|---|
| R1 | On a phone that was never paired, in airplane mode, open the demo by the words given to the store | Home with made-up things, marked as a demo on every screen |
| R2 | Decide everything in it | It reacts, asks for no finger, and says that nothing was signed |
| R3 | Pair the phone after it | Nothing of the demo is left |

## The release itself

| Row | Do | What must be seen |
|---|---|---|
| S1 | Install the APK of the last release, pair, then install this one over it | It updates, and is still paired |
| S2 | Install the APK and the app from Google Play side by side | Two apps that can be told apart. Each pairs by itself |
| S3 | `scripts/release/android-compare.sh vX.Y.Z <the APK from the release>` | "equal but for the signing block" |
| T1 | Install the app from the test track | The version is the tag's. In "App integrity" the upload certificate is the `upload` key's |
| T2 | The transparency check of `../RELEASE.md`, "Google's copy" | Both lines, word for word |
| T3 | Rows I1 to I3, P1 to P3, D2, L2 and N2, on the app from the test track | As above. It is another build, so it is tried by itself |
| T4 | Read the store's page as a visitor | Every sentence is true of this version |
