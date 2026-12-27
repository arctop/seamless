package console

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/approval"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/needs"
	"github.com/arctop/seamless/internal/ownerapi"
	"github.com/arctop/seamless/internal/plans"
	"github.com/arctop/seamless/internal/store"
)

// A finish checks the item against what the phone signed, and only then
// writes. These step in between the two: what changed there is not decided
// under a signature that names the earlier hash.

func insideRow(t *testing.T, kind, decision string) decideRow {
	t.Helper()
	for _, row := range decideRows {
		if row.kind == kind && row.decision == decision {
			return row
		}
	}
	t.Fatalf("no row %s %s", kind, decision)
	return decideRow{}
}

// insideChecked runs every check of a finish of ask, as phone one, and
// returns what the write is handed.
func insideChecked(r *decideRig, ask approval.PhoneAsk) (context.Context, *phoneDecision) {
	r.t.Helper()
	ctx := r.reach(r.one)
	d, err := r.cs.phoneAsked(ctx, r.one.dev, ask, true)
	require.NoError(r.t, err)
	return withPhoneDecider(ctx, r.one.dev.DeviceID, d.credential), d
}

func insideRefused(r *decideRig, ctx context.Context, d *phoneDecision, id string) {
	r.t.Helper()
	_, err := phoneApply[d.key()](r.cs, ctx, d)
	var changed *approval.PhoneChangedError
	require.ErrorAs(r.t, phoneApplyError(err, d.ids()), &changed)
	require.Equal(r.t, []string{id}, changed.Items)
}

func TestPhoneApply_ALockThatGainedARepositoryIsNotApproved(t *testing.T) {
	r := decideNew(t)
	ctx := context.Background()
	declare := func(origin string, projects []string) store.RepoLockDeclared {
		aliases, err := store.RepoLockAliasesFor(store.CWDIdentity{Host: "example-laptop", RepoRoot: "/work/app-in", Origin: origin}, "")
		require.NoError(t, err)
		out, err := store.DeclareRepoLock(ctx, r.db, store.RepoLockDeclaration{Name: "main-in", Aliases: aliases, Projects: projects,
			State: core.RepoLockRequested, RecordAliases: true}, time.Now().UTC())
		require.NoError(t, err)
		return out
	}
	first := declare("git@github.com:example/app-in.git", []string{openSlug})
	id := needs.ItemID(needs.Locks, first.Lock.ID)
	row := insideRow(t, needs.Locks, needs.Approve)
	actx, d := insideChecked(r, r.ask(row, id))

	again := declare("git@github.com:example/other.git", nil)
	require.Equal(t, first.Lock.ID, again.Lock.ID)
	require.NotEmpty(t, again.Added)
	insideRefused(r, actx, d, id)
	waiting, ok, err := store.RepoLockByID(ctx, r.db, first.Lock.ID)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, core.RepoLockRequested, waiting.State, "nothing was written")

	// Asked again, on what it is now, it is approved.
	actx, d = insideChecked(r, r.ask(row, id))
	res, err := phoneApply[d.key()](r.cs, actx, d)
	require.NoError(t, err)
	require.Equal(t, "active", res["state"])
}

func TestPhoneApply_APlanSavedAgainIsNotApproved(t *testing.T) {
	r := decideNew(t)
	id := decideSeedPlan(r)
	row := insideRow(t, needs.Plans, needs.Approve)
	it := r.item(id)
	ctx, d := insideChecked(r, r.ask(row, id))

	row.move(r, it) // the capture hook saves the plan's file again
	insideRefused(r, ctx, d, id)
	status := func() string {
		n, _, ok, err := plans.CompositionIn(context.Background(), r.db, it.Project, it.Value("plan"))
		require.NoError(t, err)
		require.True(t, ok)
		full, err := r.mgr.Store().ReadNote(n.FilePath)
		require.NoError(t, err)
		return plans.StatusFromTags(full.Tags)
	}
	require.NotEqual(t, plans.StatusApproved, status())

	ctx, d = insideChecked(r, r.ask(row, id))
	_, err := phoneApply[d.key()](r.cs, ctx, d)
	require.NoError(t, err)
	require.Equal(t, plans.StatusApproved, status())
}

func TestPhoneApply_AClaimRenewedIsNotReleased(t *testing.T) {
	r := decideNew(t)
	id := decideSeedLapsed(r)
	ctx, d := insideChecked(r, r.ask(insideRow(t, needs.Lapsed, needs.Release), id))
	r.exec(`UPDATE tasks SET lease_expires_at = ? WHERE id = ?`, core.FormatTime(time.Now().UTC().Add(10*time.Minute)), decideThing(id))
	before, err := store.TaskByID(context.Background(), r.db, decideThing(id))
	require.NoError(t, err)
	_, err = phoneApply[d.key()](r.cs, ctx, d)
	require.Error(t, err)
	after, err := store.TaskByID(context.Background(), r.db, decideThing(id))
	require.NoError(t, err)
	require.Equal(t, before, after)
}

// `seamlessd devices revoke` is another process: this daemon sees the phone's
// row change and nothing else. The stream the phone holds ends before it is
// told what began to wait after that.
func TestOwnerAPI_AStreamEndsWithItsPhone(t *testing.T) {
	s := newAPIServer(t)
	one, two := s.pair("phone-one"), s.pair("phone-two")
	open := func(p *apiPhone) <-chan string {
		req, err := http.NewRequest(http.MethodGet, s.srv.URL+ownerapi.Prefix+"/stream", nil)
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+p.token)
		resp, err := s.srv.Client().Do(req)
		require.NoError(t, err)
		t.Cleanup(func() { _ = resp.Body.Close() })
		require.Equal(t, http.StatusOK, resp.StatusCode)
		lines := make(chan string, 64)
		go func() {
			defer close(lines)
			buf := make([]byte, 4096)
			for {
				n, err := resp.Body.Read(buf)
				if n > 0 {
					lines <- string(buf[:n])
				}
				if err != nil {
					return
				}
			}
		}()
		return lines
	}
	// until reads lines up to one that holds want, or to the stream's end.
	until := func(lines <-chan string, want string) (string, bool) {
		var got strings.Builder
		deadline := time.After(20 * time.Second)
		for want == "" || !strings.Contains(got.String(), want) {
			select {
			case l, ok := <-lines:
				if !ok {
					return got.String(), false
				}
				got.WriteString(l)
			case <-deadline:
				t.Fatalf("neither %q nor the end within 20s: %q", want, got.String())
			}
		}
		return got.String(), true
	}
	revoked, stays := open(one), open(two)
	_, ok := until(revoked, "event: open")
	require.True(t, ok)
	_, ok = until(stays, "event: open")
	require.True(t, ok)

	_, _, err := store.RevokeDeviceEndingAccess(context.Background(), s.lc.db, one.id, store.DeviceByTerminal, time.Now().UTC())
	require.NoError(t, err)
	gate := opTask(t, s.lc.db, openSlug, "sign the vendor renewal", func(k *core.Task) {
		k.Kind, k.Gate = core.TaskKindGate, core.TaskGate{Who: "owner", What: "sign", Decision: "renew?"}
	})
	_, err = s.lc.rec.Record(context.Background(), core.Event{Kind: core.EventTaskTransition, ProjectSlug: openSlug, ItemID: gate,
		Payload: map[string]any{"to": "open", "created": true}})
	require.NoError(t, err)

	told, ok := until(revoked, "")
	require.False(t, ok)
	require.NotContains(t, told, gate)
	end, err := json.Marshal("session")
	require.NoError(t, err)
	require.Contains(t, told, "event: end")
	require.Contains(t, told, string(end), fmt.Sprintf("%q", told))
	_, ok = until(stays, gate)
	require.True(t, ok, "the phone that stays paired is told")
}
