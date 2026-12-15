package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	"github.com/arctop/seamless/internal/core"
)

// SettingReachLists is the settings key holding the restricted entries'
// audited lists (ReachLists) as the last serve start read them from the
// config. Each start compares the config's lists against it and records
// access.reach_changed for every list that differs (ReachChanges), then
// stores the config's. It describes this install's config file, which a
// restore leaves alone, so a restore keeps the row too (RestoreKeptSettings).
const SettingReachLists = "peer_auth_reach_lists"

// ReachAuditedLists are the restricted entry lists access.reach_changed
// audits: the ones that let an account's agent into a project's content or
// talk with a session there.
var ReachAuditedLists = []string{"control", "converse", "grantable"}

// ReachLists is the restricted entries' audited lists: by account name (a
// relay's account as "<name>@<relay>"), by list name, the slugs. An account
// or list with nothing in it is left out (NormalizeReachLists).
type ReachLists map[string]map[string][]string

// NormalizeReachLists returns l with every list sorted and deduplicated, and
// empty lists and accounts left out, so two ReachLists with the same slugs
// compare equal.
func NormalizeReachLists(l ReachLists) ReachLists {
	out := ReachLists{}
	for account, lists := range l {
		for name, slugs := range lists {
			if len(slugs) == 0 || !slices.Contains(ReachAuditedLists, name) {
				continue
			}
			s := slices.Clone(slugs)
			slices.Sort(s)
			s = slices.Compact(s)
			if out[account] == nil {
				out[account] = map[string][]string{}
			}
			out[account][name] = s
		}
	}
	return out
}

// RecordedReachLists returns the lists the last serve start stored, and
// whether a row exists. A row that does not decode is an error.
func RecordedReachLists(ctx context.Context, db *sql.DB) (ReachLists, bool, error) {
	raw, ok, err := GetSetting(ctx, db, SettingReachLists)
	if err != nil || !ok || raw == "" {
		return ReachLists{}, false, err
	}
	var l ReachLists
	if err := json.Unmarshal([]byte(raw), &l); err != nil {
		return ReachLists{}, false, fmt.Errorf("store.RecordedReachLists: decode: %w", err)
	}
	return NormalizeReachLists(l), true, nil
}

// SetRecordedReachLists stores l as the lists this serve start read.
func SetRecordedReachLists(ctx context.Context, db *sql.DB, l ReachLists) error {
	raw, err := json.Marshal(NormalizeReachLists(l))
	if err != nil {
		return fmt.Errorf("store.SetRecordedReachLists: %w", err)
	}
	return SetSetting(ctx, db, SettingReachLists, string(raw))
}

// ReachChanges returns one access.reach_changed event for every account and
// audited list whose slugs differ between prev and cur, by account and then
// list. Its payload names the entry's account (entry_account), the list, the
// slugs before and after (old, new) and, when baseline is set, baseline: there
// was no earlier record, so the change is from nothing. The slugs stay in the
// local event log; the feed carries them only as keyed hashes.
func ReachChanges(prev, cur ReachLists, baseline bool) []core.Event {
	prev, cur = NormalizeReachLists(prev), NormalizeReachLists(cur)
	accounts := slices.Sorted(maps.Keys(prev))
	for a := range cur {
		if _, ok := prev[a]; !ok {
			accounts = append(accounts, a)
		}
	}
	slices.Sort(accounts)
	var out []core.Event
	for _, a := range accounts {
		for _, list := range ReachAuditedLists {
			old, nw := prev[a][list], cur[a][list]
			if slices.Equal(old, nw) {
				continue
			}
			payload := map[string]any{
				"entry_account": a, "list": list,
				"old": nonNilSlugs(old), "new": nonNilSlugs(nw),
			}
			if baseline {
				payload["baseline"] = true
			}
			out = append(out, core.Event{Kind: core.EventAccessReachChanged, Payload: payload})
		}
	}
	return out
}

// nonNilSlugs is slugs, or an empty list for none, so the payload records [].
func nonNilSlugs(slugs []string) []string {
	if slugs == nil {
		return []string{}
	}
	return slugs
}
