package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"weak"

	"github.com/arctop/seamless/internal/config"
)

// The optional features as a live caller reads them: the last good override,
// per handle.
//
// Every surface resolves the optional features per request: the file/env base
// with the console's stored override over it (FeaturesConfig), so a toggle
// needs no restart. A read of that row can fail: past a hook's 500 ms behind a
// long statement, on a request that ended, on a row that does not decode. A
// caller that then answered the file/env base turned off, for that request, a
// feature the owner turned on only in the console: a Bash command ran without
// its tool-time rules, a write went unscreened, a briefing left out its lock
// lines.
//
// So a live caller reads through LiveFeaturesConfig. For each handle it keeps
// the override row as the last read that succeeded found it, or the last save
// through that handle (SetFeaturesConfig, ClearFeaturesConfig) left it. A read
// that fails answers that row over the caller's base, and only a handle with
// nothing read or saved yet answers the base. A read that succeeds replaces
// the row, and so does a save, so the owner's off applies at once, even to a
// request whose own read then fails. What is kept is the row, not an answer:
// each caller lays it over its own base, as a read would.
//
// "Per handle" is per *sql.DB: the daemon's main handle, shared by the hooks,
// the MCP server, the briefing, the gardener, write screening and warrants (and
// the console's saves), and each filtered view the console reads through under
// peer_auth (store.Views), which keeps its own. The handle is the key, held
// weakly: an entry goes with its handle (runtime.AddCleanup), so the handles a
// test suite opens by the hundred are not kept.
//
// Who fails closed instead. A caller for which a feature on OPENS something
// must never let a failed read open it with a remembered on: peer_auth's
// family_fences check (cmd/seamlessd storeLeasesWith, and doctor's
// familyFencesOn), which is what lets a family-shaped restricted account reach
// any project at all, reads FeaturesConfig and takes a failed read as off.
// Every other live caller keeps the last good row: what it then answers is the
// owner's own last choice, which a fall back to the file would undo.

// featuresRow is the stored override row as a read found it or a save left
// it. found false is no row: the base alone.
type featuresRow struct {
	found bool
	raw   string
}

// over lays the row over base: absent fields keep their base value, so a row
// written before a feature existed keeps that feature's default.
func (r featuresRow) over(base config.Features) (config.Features, bool, error) {
	if !r.found || strings.TrimSpace(r.raw) == "" {
		return base, false, nil
	}
	cfg := base
	if err := json.Unmarshal([]byte(r.raw), &cfg); err != nil {
		return base, false, fmt.Errorf("store.FeaturesConfig: decode: %w", err)
	}
	return cfg, true, nil
}

// readFeaturesRow reads the override row through the read pool (readHandle):
// a hook asks on every call, and behind a long statement on the writer the
// read ran out of the hook's time.
func readFeaturesRow(ctx context.Context, db *sql.DB) (featuresRow, error) {
	raw, found, err := GetSetting(ctx, readHandle(db), SettingFeaturesConfig)
	if err != nil {
		return featuresRow{}, err
	}
	return featuresRow{found: found, raw: raw}, nil
}

// featuresMemo is one handle's last good row.
type featuresMemo struct {
	// saving serializes the handle's saves, so two saves record their rows in
	// the order they committed them. Reads never take it.
	saving sync.Mutex

	mu  sync.Mutex
	row featuresRow
	set bool // a read or a save has set row
	// gen counts the saves: a read records its row only when no save landed
	// while it ran, so a read that began before the owner's off never puts the
	// on back.
	gen uint64
}

// begin returns the save count a read starts at.
func (m *featuresMemo) begin() uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.gen
}

// read records the row a read that began at gen found, unless a save landed
// since (the save's row is the newer).
func (m *featuresMemo) read(gen uint64, row featuresRow) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.gen == gen {
		m.row, m.set = row, true
	}
}

// saved records the row a save committed.
func (m *featuresMemo) saved(row featuresRow) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.row, m.set = row, true
	m.gen++
}

// last returns the row, and whether a read or a save has set it.
func (m *featuresMemo) last() (featuresRow, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.row, m.set
}

// featuresMemos maps each handle that has read or saved the override to its
// memo, keyed weakly so the entry goes with the handle.
var featuresMemos = struct {
	mu sync.Mutex
	m  map[weak.Pointer[sql.DB]]*featuresMemo
}{m: map[weak.Pointer[sql.DB]]*featuresMemo{}}

// memoOf returns db's memo, making it on first use.
func memoOf(db *sql.DB) *featuresMemo {
	key := weak.Make(db)
	featuresMemos.mu.Lock()
	defer featuresMemos.mu.Unlock()
	if m, ok := featuresMemos.m[key]; ok {
		return m
	}
	m := &featuresMemo{}
	featuresMemos.m[key] = m
	runtime.AddCleanup(db, dropFeaturesMemo, key)
	return m
}

// dropFeaturesMemo forgets a handle the collector reclaimed.
func dropFeaturesMemo(key weak.Pointer[sql.DB]) {
	featuresMemos.mu.Lock()
	defer featuresMemos.mu.Unlock()
	delete(featuresMemos.m, key)
}

// LiveFeaturesConfig is FeaturesConfig for a caller that resolves the features
// live, per request or per pass: on success it answers as FeaturesConfig does
// and keeps the row as db's last good. On a failed read it answers that row
// over base (or base, with nothing read or saved through db yet), with an
// error that says which, for the caller to log: the answer is always the one
// to use. A caller that must fail closed reads FeaturesConfig instead (see
// above).
func LiveFeaturesConfig(ctx context.Context, db *sql.DB, base config.Features) (cfg config.Features, overridden bool, err error) {
	memo := memoOf(db)
	gen := memo.begin()
	row, err := readFeaturesRow(ctx, db)
	if err == nil {
		if cfg, overridden, err = row.over(base); err == nil {
			memo.read(gen, row)
			return cfg, overridden, nil
		}
	}
	if last, ok := memo.last(); ok {
		if kept, keptOverridden, derr := last.over(base); derr == nil {
			return kept, keptOverridden, fmt.Errorf("store.LiveFeaturesConfig: kept the last good override: %w", err)
		}
	}
	return base, false, fmt.Errorf("store.LiveFeaturesConfig: none read yet, using the file/env config: %w", err)
}
