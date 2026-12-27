package phonemsg_test

// A client of the vectors, written as a phone's would be: from the files
// alone, with an encoder, a sum and a fingerprint of its own, and a strict
// parser. What passes here is what a phone has to do; that it can be done from
// the files is the proof that they and their README say enough.

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/needs"
	"github.com/arctop/seamless/internal/phonemsg"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/jcs"
)

func pcLoad[T any](t *testing.T, name string) T {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(filepath.FromSlash(pvDir), name))
	require.NoError(t, err)
	for _, c := range raw {
		require.True(t, c == '\n' || c >= 0x20 && c < 0x7f, "%s is ASCII alone", name)
	}
	var out T
	require.NoError(t, json.Unmarshal(raw, &out))
	return out
}

func phonemsgBytes(s string) ([]byte, error) { return base64.RawURLEncoding.Strict().DecodeString(s) }

func pcBytes(t *testing.T, s string) []byte {
	t.Helper()
	b, err := phonemsgBytes(s)
	require.NoError(t, err)
	return b
}

func pcHash(b []byte) string {
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// pcEncode is the one encoder a phone needs: strings, lists and objects, the
// members in the order of their names (every name here is ASCII).
func pcEncode(v any) string {
	switch x := v.(type) {
	case string:
		var b strings.Builder
		for _, r := range x {
			switch {
			case r == '"' || r == '\\':
				b.WriteString(`\` + string(r))
			case strings.ContainsRune("\b\t\n\f\r", r):
				b.WriteString(map[rune]string{'\b': `\b`, '\t': `\t`, '\n': `\n`, '\f': `\f`, '\r': `\r`}[r])
			case r < 0x20:
				fmt.Fprintf(&b, `\u%04x`, r)
			default:
				b.WriteRune(r)
			}
		}
		return `"` + b.String() + `"`
	case []any:
		parts := make([]string, 0, len(x))
		for _, e := range x {
			parts = append(parts, pcEncode(e))
		}
		return "[" + strings.Join(parts, ",") + "]"
	case map[string]any:
		parts := make([]string, 0, len(x))
		for _, name := range slices.Sorted(maps.Keys(x)) {
			parts = append(parts, pcEncode(name)+":"+pcEncode(x[name]))
		}
		return "{" + strings.Join(parts, ",") + "}"
	}
	panic(fmt.Sprintf("a message holds no %T", v))
}

func pcSum(members ...string) string {
	var b strings.Builder
	for _, m := range members {
		b.WriteString(strconv.Itoa(len(m)) + ":" + m)
	}
	return pcHash([]byte(b.String()))
}

// pcFingerprint is the first 80 bits of a SHA-256 in Crockford's base32.
func pcFingerprint(sum []byte) string {
	const symbols = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	var out strings.Builder
	for i := range 16 {
		v := 0
		for bit := i * 5; bit < i*5+5; bit++ {
			v = v<<1 | int(sum[bit/8]>>(7-bit%8)&1)
		}
		if i > 0 && i%4 == 0 {
			out.WriteByte('-')
		}
		out.WriteByte(symbols[v])
	}
	return out.String()
}

var errPC = errors.New("refused")

// pcObject is v as an object with exactly these members.
func pcObject(v any, names ...string) (map[string]any, error) {
	m, ok := v.(map[string]any)
	if !ok || len(m) != len(names) {
		return nil, fmt.Errorf("%w: want an object of %d members", errPC, len(names))
	}
	for _, name := range names {
		if _, ok := m[name]; !ok {
			return nil, fmt.Errorf("%w: no member %s", errPC, name)
		}
	}
	return m, nil
}

// pcTyped checks that each of m's named members is of its type: "s" a string,
// "b" a boolean, "l" a list of strings.
func pcTyped(m map[string]any, form string, names ...string) error {
	for _, name := range names {
		ok := false
		switch x := m[name].(type) {
		case string:
			ok = form == "s"
		case bool:
			ok = form == "b"
		case []any:
			ok = form == "l" && !slices.ContainsFunc(x, func(e any) bool { _, s := e.(string); return !s })
		}
		if !ok {
			return fmt.Errorf("%w: %s", errPC, name)
		}
	}
	return nil
}

func pcReadFacts(b []byte) (map[string]any, error) {
	v, err := jcs.Parse(b)
	if err != nil {
		return nil, err
	}
	texts := []string{"access", "account", "agent", "asked_access", "cwd", "digest", "expires_at", "from", "id", "isolation", "kind", "locked",
		"model", "pid", "program", "project", "read_write", "reason", "repo", "requested_at", "session", "session_id", "short_id", "uid", "v"}
	m, err := pcObject(v, append([]string{"access_choices", "carry", "warnings"}, texts...)...)
	if err != nil {
		return nil, err
	}
	if err := errors.Join(pcTyped(m, "s", texts...), pcTyped(m, "l", "access_choices")); err != nil {
		return nil, err
	}
	if m["v"] != "1" || m["locked"] != "yes" && m["locked"] != "no" {
		return nil, fmt.Errorf("%w: a version or a flag it does not know", errPC)
	}
	if carry, ok := m["carry"].(map[string]any); !ok || len(carry) != 0 {
		c, err := pcObject(m["carry"], "home", "holds", "write_to")
		if err != nil {
			return nil, err
		}
		if err := errors.Join(pcTyped(c, "s", "home"), pcTyped(c, "l", "holds", "write_to")); err != nil {
			return nil, err
		}
	}
	warnings, ok := m["warnings"].([]any)
	if !ok {
		return nil, fmt.Errorf("%w: warnings", errPC)
	}
	for _, w := range warnings {
		one, err := pcObject(w, "code", "text")
		if err != nil {
			return nil, err
		}
		if err := pcTyped(one, "s", "code", "text"); err != nil {
			return nil, err
		}
	}
	return m, nil
}

func pcReadItem(b []byte) (map[string]any, error) {
	v, err := jcs.Parse(b)
	if err != nil {
		return nil, err
	}
	texts := []string{"id", "kind", "thing", "project", "since", "title", "mark"}
	m, err := pcObject(v, append([]string{"v", "blocks", "asker", "question", "evidence", "decisions"}, texts...)...)
	if err != nil {
		return nil, err
	}
	if err := errors.Join(pcTyped(m, "s", texts...), pcTyped(m, "b", "blocks")); err != nil {
		return nil, err
	}
	if m["v"] != 1.0 {
		return nil, fmt.Errorf("%w: a version it does not know", errPC)
	}
	asker, err := pcObject(m["asker"], "session", "name", "account", "program")
	if err != nil {
		return nil, err
	}
	if err := pcTyped(asker, "s", "session", "name", "account", "program"); err != nil {
		return nil, err
	}
	fact := func(v any) error {
		f, err := pcObject(v, "name", "value", "values", "at", "words", "cut", "altered", "sum")
		if err != nil {
			return err
		}
		return errors.Join(pcTyped(f, "s", "name", "value", "at", "sum"), pcTyped(f, "l", "values"), pcTyped(f, "b", "words", "cut", "altered"))
	}
	if q, ok := m["question"].(map[string]any); !ok || len(q) != 0 {
		if err := fact(m["question"]); err != nil {
			return nil, err
		}
	}
	evidence, ok := m["evidence"].([]any)
	if !ok {
		return nil, fmt.Errorf("%w: evidence", errPC)
	}
	for _, f := range evidence {
		if err := fact(f); err != nil {
			return nil, err
		}
	}
	decisions, ok := m["decisions"].([]any)
	if !ok {
		return nil, fmt.Errorf("%w: decisions", errPC)
	}
	for _, v := range decisions {
		d, err := pcObject(v, "name", "proof", "over", "also", "takes")
		if err != nil {
			return nil, err
		}
		if err := errors.Join(pcTyped(d, "s", "name", "proof", "over", "also"), pcTyped(d, "l", "takes")); err != nil {
			return nil, err
		}
	}
	return m, nil
}

func pcReadEntry(b []byte) (map[string]any, error) {
	v, err := jcs.Parse(b)
	if err != nil {
		return nil, err
	}
	m, err := pcObject(v, "v", "id", "kind", "created", "payload")
	if err != nil {
		return nil, err
	}
	if err := pcTyped(m, "s", "id", "kind", "created"); err != nil {
		return nil, err
	}
	if _, ok := m["payload"].(map[string]any); !ok || m["v"] != 1.0 {
		return nil, fmt.Errorf("%w: a payload or a version it does not know", errPC)
	}
	return m, nil
}

var pcReaders = map[string]func([]byte) (map[string]any, error){"item": pcReadItem, "facts": pcReadFacts, "entry": pcReadEntry}

// pcFact is the evidence line named name of an item.
func pcFact(item map[string]any, name string) map[string]any {
	evidence, _ := item["evidence"].([]any)
	for _, v := range evidence {
		if f, _ := v.(map[string]any); f["name"] == name {
			return f
		}
	}
	return map[string]any{"name": name, "value": "", "sum": ""}
}

func pcText(m map[string]any, name string) string {
	s, _ := m[name].(string)
	return s
}

// pcRead is every case of a file, read as a phone reads it, by name.
func pcRead(t *testing.T, file, reads string) (byName map[string]map[string]any, hashes map[string]string, cases []pvSealed) {
	t.Helper()
	byName, hashes = map[string]map[string]any{}, map[string]string{}
	for _, c := range pcLoad[pvSealedFile](t, file).Cases {
		b := pcBytes(t, c.Bytes)
		require.Equal(t, c.Hash, pcHash(b), c.Name)
		m, err := pcReaders[reads](b)
		require.NoError(t, err, c.Name)
		var says map[string]any
		require.NoError(t, json.Unmarshal(c.Reads, &says))
		require.Equal(t, says, m, "%s: the bytes say what the file says they do", c.Name)
		require.NotContains(t, byName, c.Name)
		byName[c.Name], hashes[c.Name] = m, c.Hash
		cases = append(cases, c)
	}
	return byName, hashes, cases
}

// Every item, request and entry reads from its bytes alone, one of every kind
// and one request of every kind; a request's facts are of the item they stand
// beside.
func TestPhoneVectors_ReadFromTheBytesAlone(t *testing.T) {
	items, _, _ := pcRead(t, "items.json", "item")
	kinds := map[string]bool{}
	for _, it := range items {
		kinds[pcText(it, "kind")] = true
		require.Equal(t, pcText(it, "kind")+":"+pcText(it, "thing"), pcText(it, "id"))
	}
	require.ElementsMatch(t, needs.Kinds, slices.Collect(maps.Keys(kinds)))

	facts, _, cases := pcRead(t, "facts.json", "facts")
	asked := map[string]bool{}
	for _, c := range cases {
		f, it := facts[c.Name], items[c.Item]
		require.NotNil(t, it, c.Name)
		require.Equal(t, it["thing"], f["id"], c.Name)
		require.Equal(t, it["project"], f["project"], c.Name)
		choices, _ := f["access_choices"].([]any)
		asked[fmt.Sprintf("%s, a choice %t, a tab %t", f["kind"], len(choices) > 0, f["account"] != "")] = true
	}
	require.ElementsMatch(t, []string{"request, a choice false, a tab false", "refresh, a choice false, a tab false", "grant, a choice true, a tab false",
		"grant, a choice false, a tab false", "move, a choice false, a tab false", "grant, a choice false, a tab true"}, slices.Collect(maps.Keys(asked)))
	pcRead(t, "entries.json", "entry")
}

// Every message is built from its members by a phone's own encoder, and every
// signature verifies with the published key, over that message and no other.
func TestPhoneVectors_MessagesAndSignatures(t *testing.T) {
	keys := pcLoad[pvKeyFile](t, "keys.json")
	parsed, err := x509.ParsePKIXPublicKey(pcBytes(t, keys.Transport.PublicKey))
	require.NoError(t, err)
	transport, ok := parsed.(*ecdsa.PublicKey)
	require.True(t, ok)
	approver, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), pcBytes(t, keys.Approver.PublicKey))
	require.NoError(t, err)
	public := map[string]*ecdsa.PublicKey{"transport": transport, "approver": approver}
	for _, k := range []pvKeyJSON{keys.Transport, keys.Approver} {
		sum := sha256.Sum256(pcBytes(t, k.PublicKey))
		require.Equal(t, k.Fingerprint, pcFingerprint(sum[:]))
	}
	require.Equal(t, "sha256:"+keys.Certificate.Leaf, pcHash(pcBytes(t, keys.Certificate.DER)))

	verifies := func(k *ecdsa.PublicKey, msg []byte, sig string) bool {
		sum := sha256.Sum256(msg)
		return ecdsa.VerifyASN1(k, sum[:], pcBytes(t, sig))
	}
	f := pcLoad[pvMessageFile](t, "messages.json")
	last := []byte("no message")
	for tag, group := range map[string]pvMessages{phonemsg.TagPairing: f.Pairing, phonemsg.TagSession: f.Session, phonemsg.TagDecision: f.Decision,
		phonemsg.TagUnlock: f.Unlock} {
		require.Equal(t, tag, group.Tag)
		require.NotEmpty(t, group.Cases)
		for _, c := range group.Cases {
			var members map[string]any
			require.NoError(t, json.Unmarshal(c.Members, &members))
			require.Equal(t, c.Body, pcEncode(members), c.Name)
			msg := []byte(group.Tag + "\x00" + pcEncode(members))
			require.Equal(t, c.Message, phonemsg.Bytes(msg), c.Name)
			require.True(t, verifies(public[group.Key], msg, c.Signature), c.Name)
			require.False(t, verifies(public[group.Key], last, c.Signature), "%s: another message", c.Name)
			if group.Key == "approver" {
				require.NoError(t, approval.VerifyTouchID(pcBytes(t, keys.Approver.PublicKey), msg, pcBytes(t, c.Signature)), "the server's own check")
			}
			if tag == phonemsg.TagPairing {
				require.True(t, verifies(transport, msg, c.TransportSignature), c.Name)
				require.False(t, verifies(approver, msg, c.TransportSignature), "%s: the other key", c.Name)
			}
			last = msg
		}
	}
}

// Every decision a phone signs has a message, of the row's members and no
// other, and each value a phone is to compute it computes: from the item's
// bytes, the request's and the entries'. A decision of the page has none.
func TestPhoneVectors_DecisionsFromWhatWasShown(t *testing.T) {
	items, itemHash, _ := pcRead(t, "items.json", "item")
	facts, factsHash, _ := pcRead(t, "facts.json", "facts")
	entries, entrySum, _ := pcRead(t, "entries.json", "entry")
	byID := map[string][]string{} // an item's cases: one id has two where the tier says otherwise about it
	for name, it := range items {
		byID[pcText(it, "id")] = append(byID[pcText(it, "id")], name)
	}
	sumOf := map[string]string{}
	for name, e := range entries {
		sumOf[pcText(e, "id")] = entrySum[name]
	}
	table := pcLoad[pvDecisionFile](t, "decisions.json")
	rows, seen, accesses := map[string]pvDecisionRow{}, map[string]bool{}, map[string]bool{}
	for _, r := range table.Decisions {
		rows[r.Kind+" "+r.Decision] = r
	}

	for _, c := range pcLoad[pvMessageFile](t, "messages.json").Decision.Cases {
		var m struct {
			Items    []pvItem
			Decision string
			Params   map[string]any
			Bind     map[string]string
		}
		require.NoError(t, json.Unmarshal(c.Members, &m))
		require.NotEmpty(t, m.Items, c.Name)
		var shown []map[string]any
		on := ""
		for _, item := range m.Items {
			i := slices.IndexFunc(byID[item.ID], func(name string) bool { return itemHash[name] == item.Hash })
			require.GreaterOrEqual(t, i, 0, "%s: %s at this hash is an item of the file", c.Name, item.ID)
			on = byID[item.ID][i]
			shown = append(shown, items[on])
		}
		require.True(t, slices.IsSortedFunc(m.Items, func(a, b pvItem) int { return strings.Compare(a.ID, b.ID) }), c.Name)
		it := shown[0]
		kind := pcText(it, "kind")
		require.True(t, len(m.Items) == 1 || kind == needs.Proposed && len(m.Items) <= table.ApprovalsMax, c.Name)

		row, ok := rows[kind+" "+m.Decision]
		require.True(t, ok, c.Name)
		require.Equal(t, needs.PhoneSigns, row.Phone, "%s: a phone signs no decision of the page", c.Name)
		seen[kind+" "+m.Decision] = true
		offered := false
		for _, d := range it["decisions"].([]any) {
			offered = offered || d.(map[string]any)["name"] == m.Decision
		}
		require.True(t, offered, "%s: the item offers it", c.Name)
		require.Len(t, m.Params, len(row.Params), c.Name)
		for _, p := range row.Params {
			require.NoError(t, pcTyped(m.Params, map[string]string{"text": "s", "list": "l"}[p.Form], p.Name), c.Name)
		}
		require.Len(t, m.Bind, len(row.Bind), c.Name)

		own := map[string]func() string{
			"facts": func() string { return factsHash[on] },
			"mark":  func() string { return pcText(it, "mark") },
			"batch": func() string {
				var parts []string
				for _, s := range shown {
					parts = append(parts, `{"hash":`+pcEncode(pcFact(s, "content_hash")["value"])+`,"id":`+pcEncode(s["thing"])+`}`)
				}
				return pcHash([]byte(`{"tasks":[` + strings.Join(parts, ",") + `],"v":1}`))
			},
			"fingerprint": func() string { return pcText(pcFact(it, "fingerprint"), "value") },
			"in_place": func() string {
				if pcText(pcFact(it, "in_place"), "value") == "yes" {
					return "yes"
				}
				return "no"
			},
			"entries": func() string {
				var members []string
				list, _ := m.Params["entries"].([]any)
				require.NotEmpty(t, list, c.Name)
				require.LessOrEqual(t, len(list), table.EntriesMax, c.Name)
				for _, id := range list {
					require.Contains(t, sumOf, id, c.Name)
					members = append(members, id.(string), sumOf[id.(string)])
				}
				return pcSum(members...)
			},
		}
		for _, b := range row.Bind {
			require.Contains(t, m.Bind, b.Name, c.Name)
			compute, can := own[b.Name]
			require.Equal(t, b.From == "phone", can, "%s: where %s is from", c.Name, b.Name)
			if can {
				require.Equal(t, compute(), m.Bind[b.Name], "%s: %s", c.Name, b.Name)
			}
		}
		// A key the answer states is held to the fingerprint the item shows, and
		// only a key device has none.
		if key, has := m.Bind["key"]; has {
			require.Equal(t, pcText(pcFact(it, "device"), "value") == "key", key == "", c.Name)
		}
		if key := m.Bind["key"]; key != "" {
			sum, err := hex.DecodeString(strings.TrimPrefix(key, "sha256:"))
			require.NoError(t, err)
			require.Equal(t, pcFingerprint(sum), m.Bind["fingerprint"], c.Name)
		}
		if a, ok := m.Params["access"].(string); ok {
			f := facts[on]
			choices, _ := f["access_choices"].([]any)
			require.True(t, a == f["access"] || slices.Contains(choices, any(a)), "%s: an access the facts offer", c.Name)
			accesses[fmt.Sprint(f["kind"], " ", a, " of ", len(choices))] = true
		}
	}
	for name, r := range rows {
		require.Equal(t, r.Phone == needs.PhoneSigns, seen[name], "%s: a message for each row a phone signs, and for no other", name)
	}
	require.ElementsMatch(t, []string{"request read-write of 0", "refresh read-write of 0", "grant read-only of 2", "grant read-write of 2",
		"grant read-only of 0", "move read-write of 0", "grant read-write of 0"}, slices.Collect(maps.Keys(accesses)))
}

func TestPhoneVectors_Digests(t *testing.T) {
	f := pcLoad[pvDigestFile](t, "digests.json")
	require.NotEmpty(t, f.Sums)
	seen := map[string]string{}
	for _, s := range f.Sums {
		require.Equal(t, s.Hash, pcSum(s.Members...), s.Name)
		require.NotContains(t, seen, s.Hash, s.Name)
		seen[s.Hash] = s.Name
	}
	require.NotEmpty(t, f.Batches)
	for _, b := range f.Batches {
		require.Equal(t, b.Hash, pcHash([]byte(b.Bytes)), b.Name)
	}
}

// Every input the file says to refuse is refused, each for one fault in bytes
// that are otherwise a good case's.
func TestPhoneVectors_RefusedWhole(t *testing.T) {
	seen := map[string]bool{}
	for _, c := range pcLoad[pvRefusalFile](t, "refuse.json").Cases {
		read, ok := pcReaders[c.Reads]
		require.True(t, ok, c.Name)
		_, err := read(pcBytes(t, c.Bytes))
		require.Error(t, err, "%s %s: %s", c.Reads, c.Name, c.Why)
		require.False(t, seen[c.Reads+c.Name], c.Name)
		seen[c.Reads+c.Name] = true
		for name, sentinel := range map[string]error{"duplicate-member": jcs.ErrDuplicateKey, "duplicate-member-escaped": jcs.ErrDuplicateKey,
			"invalid-utf8": jcs.ErrInvalidUTF8, "overlong-utf8": jcs.ErrInvalidUTF8, "surrogate-in-utf8": jcs.ErrInvalidUTF8,
			"lone-high-surrogate": jcs.ErrLoneSurrogate, "lone-low-surrogate": jcs.ErrLoneSurrogate, "trailing-bytes": jcs.ErrSyntax,
			"number-for-a-string": errPC, "member-unknown": errPC, "version-unknown": errPC} {
			if c.Name == name {
				require.ErrorIs(t, err, sentinel, "%s is refused for its own fault", c.Name)
			}
		}
	}
	for _, name := range []string{"factsduplicate-member", "factsinvalid-utf8", "factslone-high-surrogate", "factstrailing-bytes", "factsnumber-for-a-string"} {
		require.True(t, seen[name], name)
	}
}

// What the item's hash does not notice, the facts' does: another request from
// the same agent, and a project whose isolation was changed, move what the
// daemon says of a request and leave its stored row, and so its item, as it
// was.
func TestPhone_AWarningMovesTheFactsAndNotTheItem(t *testing.T) {
	w := newPVWorld(t)
	thing := w.things["access-move"]
	read := func() (item, facts string) {
		it, ok := w.reader(needs.Tier{PeerAuth: true}).One(t.Context(), pvSources(), needs.ItemID(needs.Access, thing))
		require.True(t, ok)
		b, err := it.Sealed()
		require.NoError(t, err)
		require.Equal(t, it.Hash, phonemsg.Hash(b))
		return it.Hash, phonemsg.Hash(w.facts(thing))
	}
	item, facts := read()

	row, err := store.AccessApprovalByID(t.Context(), w.db, thing)
	require.NoError(t, err)
	_, err = store.CreateAccessApproval(t.Context(), w.db, store.AccessRequest{Project: pvFinance, Kind: store.AccessKindRequest, Lease: time.Hour,
		TTL: approval.RequestTTL, PeerUID: 501, PeerPID: row.PeerPID, ProcessKey: row.ProcessKey, Program: pvClaude}, pvNow)
	require.NoError(t, err)
	sameItem, warned := read()
	require.Equal(t, item, sameItem, "the item does not say it")
	require.NotEqual(t, facts, warned, "the facts do")

	require.NoError(t, store.SetProjectIsolation(t.Context(), w.db, pvVault, core.IsolationConfidential))
	sameItem, changed := read()
	require.Equal(t, item, sameItem)
	require.NotEqual(t, warned, changed)
}

// Detail is not signed. Of what a phone may show beside the sealed bytes,
// these three it can hold to a digest inside them, by the reader's own detail
// and the arithmetic of digests.json: a proposed task's whole body, everything
// a gate holds, and who else a lock is for.
func TestPhone_TheDetailItCanCheckItself(t *testing.T) {
	w := newPVWorld(t)
	read := func(kind, name string) (map[string]any, map[string]needs.Fact) {
		it, ok := w.reader(needs.Tier{PeerAuth: true}).One(t.Context(), pvSources(), needs.ItemID(kind, w.things[name]))
		require.True(t, ok)
		b, err := it.Sealed()
		require.NoError(t, err)
		m, err := pcReadItem(b)
		require.NoError(t, err)
		detail := map[string]needs.Fact{}
		for _, f := range it.Detail {
			detail[f.Name] = f
		}
		return m, detail
	}

	task, detail := read(needs.Proposed, "step-approval-long-body")
	body := pcFact(task, "body")
	require.Equal(t, true, body["cut"])
	require.Equal(t, body["sum"], pcSum(detail["text"].Value))

	gate, detail := read(needs.Gates, "gate")
	holds := pcFact(gate, "holds")
	require.Equal(t, true, holds["cut"])
	require.Len(t, detail["holds"].Values, 6)
	require.Equal(t, holds["sum"], pcSum(detail["holds"].Values...))

	for _, name := range []string{"lock-declaration", "lock-declaration-host"} {
		lock, detail := read(needs.Locks, name)
		text := func(name string) string { return pcText(pcFact(lock, name), "value") }
		slots := text("slots")
		if slots == "" {
			slots = "1"
		}
		var refs, aliases []string
		if list, ok := pcFact(lock, "refs")["values"].([]any); ok {
			for _, r := range list {
				refs = append(refs, r.(string))
			}
		}
		for _, a := range detail["aliases"].Values {
			kind, alias, _ := strings.Cut(a, " ")
			aliases = append(aliases, kind, alias)
		}
		require.NotEmpty(t, detail["projects"].Values)
		require.Equal(t, text("sum"), pcSum(text("lock"), text("name"), text("host"), pcSum(refs...), slots, pcSum(aliases...),
			pcSum(detail["projects"].Values...)), name)
	}
}
