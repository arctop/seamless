# What the store is told

| File | Goes to |
|---|---|
| `short-description.txt` | Google Play, main store listing, short description (at most 80 characters) |
| `full-description.txt` | The same, full description (at most 4,000 characters) |
| `data-safety.md` | The data-safety form, the other forms of "App content", and the privacy policy |
| `permissions.txt` | Nowhere by itself: the list a release is held to, so that the answers stay true |
| `device-checklist.md` | The owner, before a release |

The app's name is not here. It is the owner's to choose (`seamless.phone.name` in `../gradle.properties`, at most 30
characters for the store), and the same name goes into the listing.

## Before the words go up

They describe the first released version, not the skeleton that is in this folder today. **Every line has to be true of
the version it stands beside.** Take out a line whose work is not in the release, and put it back with the release that
has it. The rows of `device-checklist.md` are how you know.

| The listing says | True once this is in the app | Rows |
|---|---|---|
| Pairing takes the phone and one command at the server's computer | Pairing (B2) | P1 to P7 |
| Two keys, made in the phone's secure hardware; one works only with the fingerprint, each time | Both keys (B2) | P3, D2, D9 |
| Another fingerprint added: paired again | The key check at every return (B2) | F1, F2 |
| See what waits, read it, decide it, say no | Home and the decision screens (B3) | D1 to D12 |
| Open a locked project for a while; nothing stored | Unlocking (A12, B3) | L1 to L6 |
| Boards, plans, tasks, a day | Work and the Diary (B3b) | W1 to W3 |
| Told that something waits, without what | The look every 15 minutes (B4) | N1 to N6 |
| Asks for the fingerprint when it opens, unless turned off | The app lock (B4) | A1 to A4 |
| Out of backups, screenshots and recent apps | The manifest's rules; the screens (B1, B3) | X1 to X4 |
| Look around in the demo | The demo mode (B3), opened from "Not paired" | R1 to R3 |
| Anyone can check that the app is made from the source | `scripts/release/android-compare.sh` | S3 |

Not said anywhere, because it is not so: that the app works without a server, that it reaches a server over the open
internet, that a notification comes at once (the first version looks every 15 minutes), or that a phone checks code
transparency by itself.
