package main

// `seamlessd update --check` on a client computer (role: client): after the
// release list and the mode, whether this computer follows its server by
// itself, the release the server runs, what the follower last did, when it
// tries next, and its log. The facts are doctor's client.update row's
// (clientFollowView); this says them as rows.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/arctop/seamless/internal/update"
)

// cliClientFollowView is the follower's view `update --check` prints for the
// config at configPath (or the one the search finds), through deps; nil when
// that config does not load or is not a client's.
func cliClientFollowView(ctx context.Context, configPath string, deps func() followDeps) *clientFollowView {
	cfg, path, err := loadAttendedConfig(configPath)
	if err != nil || !cfg.IsClient() {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, serverReleaseTimeout)
	defer cancel()
	v := loadClientFollowView(ctx, cfg, path, deps())
	return &v
}

// clientFollowRows prints the follower's rows under `update --check`.
func clientFollowRows(w io.Writer, v clientFollowView) {
	if v.off != "" {
		fieldRowTo(w, "follows", yellow("no")+dim(" -- "+v.off))
		if v.byHand {
			fmt.Fprintf(w, "%s%s\n", fieldCont, dim(v.byHandWords()))
		}
	} else {
		fieldRowTo(w, "follows", "yes"+dim(" -- a session start installs the server's release when it is newer"))
	}

	if v.serverErr != nil {
		fieldRowTo(w, "server", yellow("unknown")+dim(" -- "+v.serverErr.Error()))
	} else {
		fieldRowTo(w, "server", "v"+v.server.String()+dim(" -- the release this computer follows, and seamlessd update installs here"))
	}

	r := v.rec
	switch {
	case errors.Is(v.recErr, update.ErrClientRecordCorrupt):
		fieldRowTo(w, "last", yellow("unreadable")+dim(" -- the record does not decode; the next update replaces it"))
	case v.recErr != nil:
		fieldRowTo(w, "last", yellow("unreadable")+dim(" -- "+v.recErr.Error()))
		return
	case r.StartedAt.IsZero():
		fieldRowTo(w, "last", dim("none recorded"))
	case v.running():
		fieldRowTo(w, "last", fmt.Sprintf("v%s -> v%s, running since %s (%s ago)", r.From, r.To,
			r.StartedAt.Local().Format(timeLayout), humanDuration(v.now.Sub(r.StartedAt))))
	case !r.Finished():
		fieldRowTo(w, "last", yellow(fmt.Sprintf("v%s -> v%s, started %s and never finished", r.From, r.To, r.StartedAt.Local().Format(timeLayout))))
	case r.OK:
		fieldRowTo(w, "last", fmt.Sprintf("v%s -> v%s, installed %s (%s ago)", r.From, r.To,
			r.FinishedAt.Local().Format(timeLayout), humanDuration(v.now.Sub(r.FinishedAt))))
	default:
		text := yellow(fmt.Sprintf("v%s -> v%s, failed at %s %s (%s ago), %s in a row", r.From, r.To, r.Stage,
			r.FinishedAt.Local().Format(timeLayout), humanDuration(v.now.Sub(r.FinishedAt)), update.Plural(int64(r.Failures), "failure")))
		if e := v.recordError(); e != "" {
			text += dim(": " + e)
		}
		fieldRowTo(w, "last", text)
	}

	if v.off == "" {
		if next := v.nextRow(); next != "" {
			fieldRowTo(w, "next", next)
		}
	}
	if v.dir != "" {
		if _, err := os.Stat(v.logPath()); err == nil {
			fieldRowTo(w, "log", tildePath(v.logPath()))
		}
	}
}

// nextRow is when the follower runs next, for a computer that follows its
// server: "" while one runs, or when the server's release is not known and
// no backoff holds.
func (v clientFollowView) nextRow() string {
	r := v.rec
	switch {
	case v.running():
		return ""
	case v.due():
		return fmt.Sprintf("at the next session start, for v%s", v.server)
	case v.behind():
		return v.heldUntil() + dim(" -- "+v.heldWhy())
	case v.serverErr == nil:
		return dim("nothing due: this computer runs the server's release or a newer one")
	case !r.NextTry.IsZero() && v.now.Before(r.NextTry):
		return v.heldUntil() + dim(" -- "+v.heldWhy()+", for a release no newer than v"+r.To.String())
	default:
		return ""
	}
}
