// Package phonemsg is the bytes a paired phone signs. There are four
// messages, one for each thing its two keys are used for, and nothing else in
// Seamless builds one by hand:
//
//   - Pairing, signed by both keys: these two keys belong together, on a phone
//     of this name, and saw this server certificate;
//   - Session, signed by the transport key: open a session on this connection;
//   - Decision, signed by the approver key: the owner's one decision on these
//     items;
//   - Unlock, signed by the approver key: open this locked project on this
//     phone.
//
// Every message has one form: its tag in ASCII, one zero byte, and the RFC
// 8785 canonical form (package jcs) of an object. Each tag is its own, so a
// signature made for one purpose is never one for another, and none is a tag
// of the Touch ID approver (internal/approval). A member is never left out:
// one that says nothing is an empty string, list or object. The leaf values
// are strings and nothing else, so an encoder on a phone needs strings, lists
// and objects and no number.
//
// The server never trusts bytes a phone sends as "the message": it builds the
// message again from its own state and verifies the signature over that. The
// phone builds it from what it showed and hashed itself, never from bytes it
// was handed.
//
// Encodings: binary values are base64url without padding (Bytes), a hash is
// "sha256:" and 64 lowercase hex digits (Hash), and a certificate's
// fingerprint is the bare 64 hex digits of the SHA-256 of its DER form (Leaf).
//
// A leaf: it imports jcs and the standard library, because internal/devices
// (pairing, sessions) and internal/approval (decisions, unlocks) both build on
// it and the second imports the first. The design is F1 of plan:phone-app.
package phonemsg

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/arctop/seamless/jcs"
)

// The tags. A change to a message's members is a new version of its tag.
const (
	TagPairing  = "seamless phone pairing v1"
	TagSession  = "seamless phone session v1"
	TagDecision = "seamless phone decision v1"
	TagUnlock   = "seamless phone unlock v1"
)

// ErrValue is a value a message cannot hold: something other than a string, a
// list or an object of strings, or a string that is not valid UTF-8.
var ErrValue = errors.New("phonemsg: not a value a message holds")

// Bytes is binary data as a message's member writes it.
func Bytes(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// Hash is the hash of data as a message's member writes it.
func Hash(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// Leaf is the fingerprint of a server certificate, from its DER form.
func Leaf(der []byte) string {
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:])
}

// Pairing is what a phone that asks to be paired signs, with each of its keys.
type Pairing struct {
	// TransportKey is the transport key as a DER SubjectPublicKeyInfo.
	TransportKey []byte
	// ApproverKey is the approver key as a raw uncompressed P-256 point, 65
	// bytes.
	ApproverKey []byte
	// Leaf is the server certificate the phone saw (Leaf, the function).
	Leaf string
	// Name is the phone's name.
	Name string
}

// Message is the bytes both keys sign.
func (p Pairing) Message() ([]byte, error) {
	return message(TagPairing, map[string]any{
		"approver_key":  Bytes(p.ApproverKey),
		"leaf":          p.Leaf,
		"name":          p.Name,
		"transport_key": Bytes(p.TransportKey),
	})
}

// Session is what a phone that opens a session signs with its transport key.
type Session struct {
	Challenge []byte
	Device    string
	// Leaf is the server certificate the phone saw on this connection.
	Leaf   string
	Ticket string
}

// Message is the bytes the transport key signs.
func (s Session) Message() ([]byte, error) {
	return message(TagSession, map[string]any{
		"challenge": Bytes(s.Challenge),
		"device":    s.Device,
		"leaf":      s.Leaf,
		"ticket":    s.Ticket,
	})
}

// Item is one item a decision is about: its id in internal/needs and the
// content hash of what the phone showed.
type Item struct {
	ID   string
	Hash string
}

// Values is a decision's members whose names depend on its kind. A value is a
// string or a list of strings ([]string).
type Values map[string]any

// Decision is what the owner decides on the phone, signed by the approver key.
type Decision struct {
	// Bind is what the decision's kind binds beside the item's hash, computed
	// by the server and recomputed by the phone where it can.
	Bind Values
	// Challenge is the ticket's challenge.
	Challenge  []byte
	Credential string
	// Decision is the decision's name in internal/needs.
	Decision string
	Device   string
	// Items is what is decided, in the order it was asked for.
	Items []Item
	// Params is what the owner chose or wrote with it.
	Params Values
	Ticket string
}

// Message is the bytes the approver key signs.
func (d Decision) Message() ([]byte, error) {
	bind, err := object(d.Bind)
	if err != nil {
		return nil, fmt.Errorf("bind: %w", err)
	}
	params, err := object(d.Params)
	if err != nil {
		return nil, fmt.Errorf("params: %w", err)
	}
	return message(TagDecision, map[string]any{
		"bind":       bind,
		"challenge":  Bytes(d.Challenge),
		"credential": d.Credential,
		"decision":   d.Decision,
		"device":     d.Device,
		"items":      itemList(d.Items),
		"params":     params,
		"ticket":     d.Ticket,
	})
}

// Terms is the canonical form of what a decision is made of before it has a
// ticket: the object of its bind, decision, items and params. A ticket's
// challenge covers its hash, so a ticket is good for these terms alone.
func Terms(decision string, items []Item, params, bind Values) ([]byte, error) {
	b, err := object(bind)
	if err != nil {
		return nil, fmt.Errorf("phonemsg.Terms: bind: %w", err)
	}
	p, err := object(params)
	if err != nil {
		return nil, fmt.Errorf("phonemsg.Terms: params: %w", err)
	}
	out, err := jcs.Encode(map[string]any{"bind": b, "decision": decision, "items": itemList(items), "params": p})
	if err != nil {
		return nil, fmt.Errorf("phonemsg.Terms: %w: %w", ErrValue, err)
	}
	return out, nil
}

// Unlock is what a phone that opens a locked project signs with its approver
// key.
type Unlock struct {
	Challenge  []byte
	Credential string
	Device     string
	Project    string
	// Unlock is the id of the unlock that waits.
	Unlock string
}

// Message is the bytes the approver key signs.
func (u Unlock) Message() ([]byte, error) {
	return message(TagUnlock, map[string]any{
		"challenge":  Bytes(u.Challenge),
		"credential": u.Credential,
		"device":     u.Device,
		"project":    u.Project,
		"unlock":     u.Unlock,
	})
}

func itemList(items []Item) []any {
	out := make([]any, 0, len(items))
	for _, it := range items {
		out = append(out, map[string]any{"hash": it.Hash, "id": it.ID})
	}
	return out
}

// object is v as jcs takes it. It refuses a number, a boolean, a null and a
// nested object: a phone's encoder has none of them to disagree about.
func object(v Values) (map[string]any, error) {
	out := make(map[string]any, len(v))
	for name, value := range v {
		switch x := value.(type) {
		case string:
			out[name] = x
		case []string:
			list := make([]any, 0, len(x))
			for _, s := range x {
				list = append(list, s)
			}
			out[name] = list
		default:
			return nil, fmt.Errorf("%w: %s is a %T", ErrValue, name, value)
		}
	}
	return out, nil
}

func message(tag string, members map[string]any) ([]byte, error) {
	body, err := jcs.Encode(members)
	if err != nil {
		return nil, fmt.Errorf("phonemsg: %s: %w: %w", tag, ErrValue, err)
	}
	return append(append([]byte(tag), 0), body...), nil
}
