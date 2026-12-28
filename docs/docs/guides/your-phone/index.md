# Decide from your phone

> Pair a phone with your server step by step - what it may decide, what each fingerprint touch signs, how it is told that something waits, and how you revoke it.

Your agents stop when they need you: for access to a project, for the approval
of a plan, for an answer only you have. With this feature on, a phone with the
Seamless app shows what waits and lets you decide it with a fingerprint, one
decision at a time.

It is optional and off by default. A server that never turns it on has no
address for phones and nothing that sends to one. Its console says so under
**Settings > Features**, and nowhere else.
There is no Seamless account and no service in between: the phone talks to your
server itself, over TLS.

## What the phone can and cannot do {#what-it-does}

| | On the phone |
|---|---|
| **What waits on Home** | Reads all of it, and decides all of it but one thing: a warrant is signed in a browser, on the warrant's own page. The phone can decline one. |
| **Work and the Diary** | Reads the Work board, plans, tasks and, where the Diary is on, its days. It changes nothing there. |
| **A locked project** | Closed, until you [open it on that phone](#locked-projects) with a touch. |
| **An agent's access** | Approves it, also to a locked project, unless you [keep phones out](#keep-phones-out). |
| **A computer that wants to pair** | Approves or denies it. It never revokes one that is paired. |

Some things stay at your computer, whatever is signed. A phone never:

- signs in to the console;
- locks a project, or takes a lock off;
- restores a backup;
- signs a warrant;
- enrolls a passkey or a Touch ID key, or pairs another phone;
- changes a setting.

Two things take no touch, because they only take the phone's own access away:
locking a project again that it had opened, and unpairing itself.

A passkey your phone holds is something else. It works in a browser, for the
[console](https://thereisnospoon.org/docs/reference/console/#sign-in-with-a-passkey), and the app never uses
it.

### The app opens with a touch {#app-lock}

From the first minute of a pairing the app opens only with your fingerprint or
face, never with the PIN. It locks when you leave it. Then nothing of what it
read stays, and a locked project you had opened on it is closed. A page of the
console that the app itself opened, a warrant to sign, keeps it open for two
minutes. You can turn the lock off on **This phone**, with a touch. A decision
takes its own touch either way.

## Before you start {#before-you-start}

- **The phone** runs Android 11 or later and has a fingerprint enrolled, or a
  face unlock that Android counts as strong. It keeps its keys in the phone's
  secure hardware. The app does not pair a phone that has none.
- **The server** serves https itself (`tls.cert_file` and `tls.key_file`), and
  `server_url` is the https address your phone reaches it at. A server that
  [setup made for your other computers](https://thereisnospoon.org/docs/guides/network-install/#set-up-the-server)
  has both.
- **The network** is your own, or your tailnet. The phone dials the server
  itself, never through a computer's relay. The public internet is
  [not a supported boundary](https://thereisnospoon.org/docs/concepts/security/#networked).

## Turn it on {#turn-it-on}

In the config file of the server's daemon:

```yaml
features:
  phones: true
```

`SEAMLESS_FEATURES_PHONES=true` in the daemon's environment does the same. The
console shows how it stands under **Settings > Features**, and has no switch
for it. Restart the daemon
([how](https://thereisnospoon.org/docs/reference/service/)), then ask doctor:

```bash
seamlessd doctor
```

Its `phones` rows say that the feature is on, or why it did not start, and
whether a phone can find this server. The other settings are in the
[`phones:` block](https://thereisnospoon.org/docs/reference/configuration/#phones).

### Behind a proxy that ends TLS {#behind-a-proxy}

A phone checks the server's certificate itself. It signs the SHA-256
fingerprint of the certificate it saw into its pairing and into every session
it opens, and the server refuses one that names a certificate it does not
serve. The daemon knows its own certificate. A proxy's it cannot know, so list
it:

```yaml
phones:
  certificates:
    - "<SHA-256 fingerprint of the certificate phones see now>"
    - "<the next one, before a renewal>"
```

The first entry is the one the pairing text names, so keep the certificate
phones see now first, and add the next one after it before a renewal. The
daemon's own certificate is accepted beside them. The list holds at most 8
entries, each 64 hex digits or what
`openssl x509 -noout -fingerprint -sha256` prints. It is read from the file
alone.

The proxy has three duties:

- It dials the daemon over TLS too. With TLS off on the daemon's own listener
  the feature does not start.
- It presents no client certificate to the daemon. The daemon refuses a phone's
  request on a connection that has one.
- It holds `POST /api/owner/v1/pair` to a few requests a minute for each
  client. The daemon's own limits count by address, and behind a proxy every
  caller has the proxy's ([why it matters](#who-else-can-ask)).

## Get the app {#get-the-app}

The app is for Android. It comes from two places, and a phone takes the two for
different apps, so neither can update or replace the other:

- **Google Play.** Google signs what a phone installs from there.
- **A release's downloads on
  [GitHub](https://github.com/arctop/seamless/releases)**:
  `seamless-phone_<version>_android.apk`, signed with the project's own key. A
  release without that file has no app.

A release that has the app lists the APK in its `checksums.txt`. The same file
lists the certificate that Google Play's build is checked against
(`seamless-phone_<version>_play-transparency.pem`), and the maintainer's
[hardware-key signature](https://thereisnospoon.org/docs/updating/#owner-signed-releases) covers all of it.
Hold the APK to the list before you install it. In a folder with both files:

```bash
grep seamless-phone_<version>_android.apk checksums.txt | shasum -a 256 -c
```

That says the list has this APK. It does not say the list is the maintainer's:
a list that was replaced together with the APK passes it.
[`android/RELEASE.md`](https://github.com/arctop/seamless/blob/main/android/RELEASE.md)
has the command that holds `checksums.txt` to the signature
(`checksums.txt.sshsig`), to run first. It also says how anyone can build the
same APK from the source and compare the two, and how to check Google's copy.

## Pair the phone {#pair}

1. **Give the app the pairing text.** The console's **Devices** page shows it
   under **Phones**, as a QR code to scan and as text to copy. In a terminal on
   the server, `seamlessd devices phone` prints the text. It starts with
   `seamless-pair:` and is no secret: it names the server's address and its
   certificate, and pairs nothing. **Scan the code** in the app opens the
   camera. The app asks for it then and not before, reads QR codes only, and
   keeps no picture. You can always type or paste the text instead.
2. **Name the phone** in the app: lower-case letters, digits, `-`, `_` and `.`,
   as in `phone-one`. The app checks that the server shows the certificate the
   text names. Then it makes two keys and asks for your fingerprint once. On
   Android 17 and later it first asks whether it may reach devices on the
   network the phone is on. Allow it when your server is on that network. A
   server you reach over a VPN or the internet does without.
3. **Compare, on the server.** The app now shows its name, a code and the
   fingerprints of its two keys, for 10 minutes. In a terminal on the server,
   run the command with that code:

   ```bash
   seamlessd devices phone --code XXXX-XXXX
   ```

   Under [peer_auth](https://thereisnospoon.org/docs/guides/peer-auth/) it runs as the daemon's account. The
   Devices page shows this command for your server:

   ```bash
   /usr/bin/sudo -k -u _seamless /usr/bin/env SEAMLESS_CONFIG=/opt/seamless/etc/seamless.yaml \
     /opt/seamless/bin/seamlessd devices phone --code XXXX-XXXX
   ```

   It shows the phone that code names, and asks:

   ```text
   Phone "phone-one", transport key 5F8V-P324-N2BW-62KT, approver key P65R-DKGK-H7J6-VT3T; asked 14:02 from 192.0.2.10, waits until 14:12.
   It says of itself: app com.example.phone, version 1.0.0, keys in strongbox. That is its own report: nothing checks it.
   Are these the name and the two fingerprints your phone shows? Pair it [y/N]:
   ```

4. **Answer `y` only when the name and both fingerprints are the ones on your
   phone's screen.** That pairs the phone and enrolls its approver key, in one
   step. The phone says that it is paired, and **Done** leads to Home. Any other
   answer changes nothing: the phone waits on until its 10 minutes are over. To
   end its wait at once, press **Deny** beside it on the Devices page.

Only that command pairs a phone. It runs only at a terminal (over ssh,
`ssh -t`), and no flag skips its question. No passkey, no button in the console
and no other phone pairs one. Anyone who reaches your server can ask to pair, so
a code that somebody or something hands you names their phone, not yours.

A phone that waits holds no name. When another device has the name at the moment
you pair it, the command names that device and changes nothing. Revoke that one
and run the command again, or pair again from the app under another name.

Without peer_auth the terminal step is your own account's, and so is every
program you run there. That is the same boundary as for
[everything else](https://thereisnospoon.org/docs/concepts/security/#limits) on such an install.

### When somebody else asks {#who-else-can-ask}

Anyone who reaches the address phones dial can keep a new pairing from
finishing. At most 4 phones wait from one address, and 32 in all. A new one
never waits for room: it takes the place of the oldest from its own address, or,
when 32 wait, of the oldest from the address that holds the most. So requests
from 32 addresses push your waiting phone out, or 4 requests where the callers
share one address with it, as they do behind a proxy or a NAT.

What you see is `no phone is waiting for code ...` in the terminal. Nothing was
paired and nothing is lost: pair again from the app. **A phone that is paired is
not affected.** Its sessions open whatever else arrives, from its own address
too.

An address may send 6 pairing requests a minute. After 10 session requests that
fail in a minute, its next failing ones are told to wait. A request that carries
a paired phone's valid signature is always served.

### When the server's certificate changes {#certificate}

- **A certificate that a public authority issued** (a tailnet's, or Let's
  Encrypt's): nothing to do. The app accepts the renewed one for the same name.
- **A certificate of your own**, or of a private authority: the app holds the
  server to exactly the one it paired with. It stops at any other, and says
  "The server's certificate changed. Scan its code again." Take the new pairing
  text from the Devices page. The keys stay, and there is no terminal step.

## How it learns that something waits {#notifications}

The app asks your server what waits whenever you open it. Turn notifications on,
on **This phone** in the app, and it also looks in the background, about every
15 minutes. When something new waits it shows one notification, with fixed
words: no project, no title, no agent and no count. Nothing is decided from it:
a decision takes the app and your touch. Only your server is asked, so nobody
else learns of it.

A look can come late. Two can lie almost half an hour apart, and Android
stretches that to hours for a phone that lies still. After a restart of the
phone there is none until you open the app. And the phone has to reach your
server at that moment: on a tailnet, only while it is connected. An agent's
request for access runs out, so one can be over before you hear of it.

**There is no push in the first version of the app.** The server can already
send one to a phone that registers for it, but only through a push server you
list in `phones.push_hosts`, such as a [UnifiedPush](https://unifiedpush.org)
server on your own network. This version registers for none, so nothing is sent,
and `phones.push_hosts` and `phones.push_contact` change nothing yet. What a push
would give away is in
[Security and privacy](https://thereisnospoon.org/docs/concepts/security/#push).

## What each touch signs {#what-a-touch-signs}

The phone holds two keys. Both are made in its secure hardware and never leave
it.

- The **transport key** opens short sessions with your server, with no prompt.
  A session lasts 15 minutes, a phone holds at most 4, and none outlives a
  restart of the daemon. With a session alone the phone reads.
- The **approver key** signs. Android releases it for one signature at a time,
  and only for a strong biometric: never for the PIN, and never for a while
  after a touch.

| You | Touches | What is signed |
|---|---|---|
| Pair | One | The phone's name, both keys and the certificate it saw |
| Decide something | One each | The decision with what you chose (the access, the duration, your note), a hash of the item as the phone showed it, a ticket that works once, this phone and its key |
| Open a locked project | One each | The project, a challenge that works once, this phone and its key |
| Read, lock again, unpair | None | |

The server builds the same message again from its own state and checks the
signature against that. So a signature is worth nothing for another item,
another choice or another phone, or a second time. When the item changed after
the phone showed it, nothing is written, and you look again.

One touch may cover a list that the message names in full: up to 200 proposed
tasks to approve, or up to 50 of the gardener's proposals. Marking mishaps
reviewed covers every report through the newest one shown, also those of a
locked project that is not open on the phone. The phone lists the newest 100,
and marks nothing while older ones wait beside them: review those at the desk.

Five signatures that fail within ten minutes pause the phone's decisions and
unlocks for 15 minutes. It reads on, and the console decides as always. Every
decision is in the event log as `access.phone_decision`, with the phone's name,
what was decided and the signature, and none of the content.

## Locked projects {#locked-projects}

Under [peer_auth](https://thereisnospoon.org/docs/guides/peer-auth/) you can lock a project. A phone starts
with every one of them closed. It sees the project's name, and the requests
that are yours to answer anyway: an agent that asks for access, a repository
lock an agent declared, a computer that wants to pair. Of anything else that
waits there it learns at most that something of a kind waits.

**Open it on the phone** with a touch. That opens it for that phone alone, for 3
hours, or for `peer_auth.max_lease` when that is shorter. It is no lease: no
agent and no browser reads through it. It ends by itself, when you lock it again
on the phone, with **Lock again** on the console's access page, when the lock
comes off, and with the phone.

**Approving an agent's access** is another decision, and it opens the project
for the agent, not for the phone.

### Keep phones out of locked projects {#keep-phones-out}

```yaml
phones:
  keep_out_of_locked_projects: true
```

With this set, no phone opens a locked project, and no phone decides anything
about one, a denial included. Those decisions stay with a passkey, the Touch ID
key and the terminal. A phone still decides everything else, and one of those
decisions reaches a locked project all the same: marking mishaps reviewed covers
every project's reports ([what each touch signs](#what-a-touch-signs)). It is
for you when you want the phone for everyday decisions and locked projects at
the computer only. Like every key of the block it is read from the file alone,
when the daemon starts.

## A lost phone {#lost-phone}

Revoke it. Use **Revoke** under **Phones** on the console's Devices page, or a
terminal on the server:

```bash
seamlessd devices list
seamlessd devices revoke phone-one
```

When another device has the same name, one that only waits included, the command
refuses: give it the id from the list instead.

**The computers that phone approved go too, if you say so.** Whoever held a lost
phone may have let a computer in, and that computer stays paired without the
phone. So both places name each computer the phone approved, with the day it was
paired. The page has a tick beside each: take it off a computer you want to
keep, then press **Revoke**. The terminal revokes the phone first and then asks
once for all of them, and Enter is a yes; with `--with-approved` it does not
ask. A phone you only replace needs none of this: keep its computers.

The page goes on listing them under a phone that has ended, also one that
unpaired itself, until each is revoked.

Under peer_auth, as the daemon's account:

```bash
/usr/bin/sudo -k -u _seamless /usr/bin/env SEAMLESS_CONFIG=/opt/seamless/etc/seamless.yaml \
  /opt/seamless/bin/seamlessd devices revoke phone-one
```

It works at once, whether the phone can be reached or not:

- its sessions end, and it is refused from its next request. A request it is
  making ends at once from the page, and within 30 seconds from the terminal;
- its approver key is removed;
- the locked projects it had opened close;
- the leases and read grants that its key approved end, so an agent it let into
  a project is out again;
- it is told of nothing any more.

Until you revoke it, whoever holds the phone can read what it reads, if they get
past its lock and into the app. They decide nothing without your fingerprint.
[Security and privacy](https://thereisnospoon.org/docs/concepts/security/#phone) has the whole picture. A new
phone pairs from the start.

### What stays after a revocation {#what-stays}

A revocation ends access. It does not take back what was decided:

- **A computer the phone approved stays paired, if you kept it.** A
  [key device](https://thereisnospoon.org/docs/guides/network-install/#devices) reaches what you reach over the
  network, so revoke with the phone [every one](#lost-phone) you do not
  recognize.
- **An agent it moved into a project stays there.** A move is for good. Only the
  lease that opened the project's lock ends.
- **A conversation it opened between two agents** runs to its own end. Close it
  on the console's [Board](https://thereisnospoon.org/docs/guides/message-board/).
- **Every other decision stands**: a held write it released, tasks and plans it
  approved, a gate it cleared, a repository lock it approved, a proposal it
  applied.
- **What was read was read**, by the phone or by an agent it let in.

The event log says what a phone decided (`access.phone_decision`) and which
projects it opened (`access.console_unlocked`, with the proof `phone`). An
event's page shows the phone and the decision at the console's Advanced level.

### A new fingerprint on the phone {#new-fingerprint}

When a fingerprint or a face is added on the phone, Android ends the approver
key for good. The app sees it the next time you open it or come back to it. It
shows nothing more of your server, unpairs itself there, and offers to pair
again. So somebody who knows your PIN and adds their own finger still decides
nothing. Adding a second finger of your own costs the same: one pairing, with
the terminal step.

### Unpair from the phone {#unpair}

The app can unpair its own phone, which ends the same things as **Revoke**. It
takes no touch, but it asks once more before it does. When the server cannot be
reached at that moment, the approver key is gone from the phone all the same,
and the phone goes on trying to tell the server for up to a week. Until then the
Devices page still lists the phone: revoke it there if you are unsure.

### Resets and restores {#resets}

- `seamlessd approvers reset --yes` removes every approver credential, and
  revokes every phone with them. The computers those phones approved stay paired:
  the Devices page lists them under each phone.
- `seamlessd import` of an archive revokes every phone the archive held, as it
  does every computer.
- [`seamlessd restore`](https://thereisnospoon.org/docs/guides/data/#restore) and the console's restore keep
  the phones that are paired today.

A phone's approver key is no passkey and no Touch ID key. `seamlessd approvers
list` and the Approvers page show it apart from those, and `seamlessd approvers
remove` refuses it and names the `devices revoke` that ends it.

## Turn it off {#turn-it-off}

Set `features.phones: false`, or take the line out, and restart the daemon. No
phone pairs, opens a session or is woken from then on, and none reads a locked
project. The phones are kept, not deleted. They stay on the Devices page and in
`seamlessd devices list`, where you can revoke them, and they work again when
you turn the feature on. A locked project that a phone had opened is then open
on it again for what is left of its 3 hours, with no new touch: the console's
access page lists it until then, with **Lock again**. So revoke the phones you
are done with.

### Before you go back to an earlier release {#before-a-downgrade}

**Revoke every phone first.** An earlier release does not know phones, and
handles their rows wrongly. It revokes a phone without its approver key and
without the leases that key approved. It resets the approver keys and leaves the
phones. It lets a passkey approve a phone that waits.

1. Turn the feature off, as above, so that no new phone can wait.
2. Run `seamlessd devices list`, then `seamlessd devices revoke <id>` for every
   phone that is paired or waits.
3. Take `features.phones` and the whole `phones:` block out of the config file.
   An earlier release refuses a config with keys it does not know.
4. [Install the earlier release](https://thereisnospoon.org/docs/updating/#going-back).

If you went back without this and are on a newer release again, nothing that was
left works as a paired phone. A phone needs both the terminal step and its
approver key. Without either, its next session is refused, and it pairs again.
Doctor's `phones` row then warns. It names the phones and keys that were left,
and the command that ends each.
