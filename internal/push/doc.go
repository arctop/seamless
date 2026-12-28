// Package push wakes the owner's paired phones: something began to wait. It
// sends Web Push messages (RFC 8030) to the push services the phones named,
// and a message carries no content: a kind, an id and a time.
//
// # The message
//
// The plaintext is the canonical form (RFC 8785, package jcs) of
//
//	{"id": the wake row's id, "kind": the item's kind, "ts": when it was sent, "v": 1}
//
// and exactly these four members: no item, no project, no title, no count. The
// id is that of the notify.Signal, reduced, so it says nothing of the item. It
// is a hint to fetch and never a fact to show, and no cursor either: a push can
// be lost, and one can stand for several signals, so a phone goes on from its
// own cursor. Every message is padded to one length (encrypt), so the push
// service cannot tell one kind from another by its size.
//
// It is encrypted for the phone (RFC 8291, aes128gcm), and the request is
// signed with this install's own key pair (RFC 8292, Keys). What the push
// service learns is that this phone was woken, when, how often, from which
// address and under which key.
//
// # Where it may go
//
// A phone chooses its endpoint, so an endpoint is an address somebody else
// wrote. Registration.Check is the rule, and the Sender asks it again before
// every push: https, and a host the owner lists in the config file (package
// pushcfg), for KindFCM Google's push host and no other. Nothing is listed by
// default, Google's host neither, so no push leaves an install whose owner
// named no push server. The list holds single hosts, never a range or a pattern:
// a phone would otherwise choose which names this server looks up. Every dial
// goes through the address guard of internal/capture, where a listed host may be
// on the owner's own network.
// No redirect is followed, no proxy is used, no answer's body is read, and no
// cookie is kept.
//
// An endpoint is a secret of the phone's: whoever holds it may be able to wake
// it. So no answer, no event, no log line and no Result holds more of it than
// its host, and a Subscription prints as its id and that host. What is shown of
// a registration is a State.
//
// # The key pair
//
// An endpoint is made for one public key, and only pushes signed with that pair
// are taken there. The pair is a file of the data dir (Keys), made when a phone
// first asks for the public key, in no archive, and left where it is by a
// restore. Were it lost, a new one is made: the push services then answer 403
// to every push (RegisterAgain), and each phone, which compares the key GET
// answers with the one its endpoint was made for, registers another.
//
// # When one is sent
//
// The Worker follows internal/notify while at least one phone is registered,
// and does nothing at all otherwise: with none it has asked the Store once and
// waits to be told of a change (Changed). For each phone it keeps a cursor in
// the Store and moves it once the signals up to there are dealt with:
//
//   - A phone is pushed at most once in ten seconds, a failed attempt
//     included. What begins to wait in between is folded into the next push,
//     which names the newest signal whose item still waits.
//   - Every signal is held against notify's Now().Waiting before it is sent. One
//     that was dealt with in the meantime, on the desk or because its request
//     ran out, sends nothing.
//   - A phone without a cursor starts at now. One whose cursor this event log
//     does not hold is told once, with the newest signal that waits, when
//     anything does.
//   - An answer of 404 or 410 deletes the registration. After a 429, a 5xx or
//     no answer the push is tried again, later each time, and never before the
//     answer's Retry-After (which is believed up to fifteen minutes). Fifteen
//     minutes after its first attempt a message is worth nothing and is given
//     up; the phone's own polling is what is left. Any other answer ends the
//     message, a 403 too: only the phone can mend that.
//
// A daemon that stops between a push and the cursor's move sends that push
// again when it is back.
//
// # Who may wire it
//
// It is a domain package over notify, devices, store, capture, files, core and
// the public jcs, and imports no API surface. The registrations are rows of the
// daemon's database (NewStore), behind the Store interface; MemoryStore is the
// form for tests. The phone writes its own over the Handler. Whoever registers
// or revokes a phone, or switches the phones on or off, calls Worker.Changed.
package push
