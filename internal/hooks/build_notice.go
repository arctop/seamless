package hooks

// The build headers at the session start (plan:client-updates). The answer
// names the daemon's release (update.ServerBuildHeader), which a client
// computer's seam follows (owner decision D-1). A main session's briefing
// says when the seam its hooks run (update.SeamBuildHeader), or the relay its
// request came through (update.RelayBuildHeader), is an older release than
// the daemon (decisions C and D-2).
//
// Only parsed versions reach the text (constraint
// update-surfaces-render-parsed-versions-only): a header's value is read
// through update.ParseBuild, which takes a published release's bare version
// and nothing else, and the notice prints update.Version's String(), never
// what the header said. A source build on either side -- the daemon's or the
// caller's -- parses to nothing, and nothing is compared or said.

import (
	"context"
	"fmt"
	"net/http"

	"github.com/arctop/seamless/internal/devices"
	"github.com/arctop/seamless/internal/update"
)

// setServerBuild names the daemon's release on a session-start answer
// (update.ServerBuildHeader): its bare version, rendered from the parsed
// one. A source build sets nothing, since its token names no release a
// client could follow. It runs before any part of the answer is written.
func (h *Handler) setServerBuild(w http.ResponseWriter) {
	if h.release {
		w.Header().Set(update.ServerBuildHeader, h.build.String())
	}
}

// injectBuildNotices adds to a main session's briefing a notice for each
// build its request names that is an older release than the daemon
// (buildNotices), at the head of the briefing as injectNotice puts every
// notice. The caller skips a subagent's start: the child shares its
// parent's hooks and transport, and the parent's start already said it.
// Both of a main session's starts call it, the briefing's (sessionStart) and
// a locked project's notice (lockedStart), each before it injects the notices
// about the session's own work, which then read first.
func (h *Handler) injectBuildNotices(ctx context.Context, briefing string, hdr http.Header, host string) string {
	notices := h.buildNotices(ctx, hdr, host)
	// injectNotice puts each one first: the last injected reads first.
	for i := len(notices) - 1; i >= 0; i-- {
		briefing = injectNotice(briefing, notices[i])
	}
	return briefing
}

// buildNotices are the notices for the builds a session start's request
// names, in reading order: the seam its hooks run, then the relay it came
// through, each only when it is an older release than this daemon. A daemon
// that is no release says nothing.
//
// The relay's header is read only on a request a paired relay's credential
// authenticated. The device edge already removes every other copy (the
// header's contract), and this check keeps that true here even where
// another path reached the route.
func (h *Handler) buildNotices(ctx context.Context, hdr http.Header, host string) []string {
	if !h.release {
		return nil
	}
	cred, device := devices.CredentialOf(ctx)
	var out []string
	if seam, ok := update.ParseBuild(hdr.Get(update.SeamBuildHeader)); ok && seam.Compare(h.build) < 0 {
		out = append(out, seamBehindNotice(seam, h.build, device || !h.sameHost(host)))
	}
	if device && cred.Kind == devices.KindRelay {
		if relay, ok := update.ParseBuild(hdr.Get(update.RelayBuildHeader)); ok && relay.Compare(h.build) < 0 {
			out = append(out, relayBehindNotice(relay, h.build))
		}
	}
	return out
}

// seamBehindNotice tells the owner, through the agent, that the seam a
// computer's hooks run is an older release than the daemon, and how to bring
// it up. client is a request from another computer: a paired device's (a
// relay or a key device), or one whose hook named another host than this
// daemon's, as a client of the server's own key does. Such a computer's seam
// follows the server by itself at a session start (decision D-1). This
// computer's own hooks may run a copy the daemon's updates never touch -- the
// owner's own beside their seamlessd, root's under peer_auth, one on PATH --
// so the fix is that copy, or hooks pointed at a current one.
func seamBehindNotice(seam, daemon update.Version, client bool) string {
	if client {
		return fmt.Sprintf("This computer's seam (v%s) is older than the server (v%s). Owner action, not a task for this "+
			"session: `seamlessd update` here installs the server's release now; an installer-made macOS or Linux install "+
			"also follows it at a session start unless update.auto or update.check is false.", seam, daemon)
	}
	return fmt.Sprintf("The seam this computer's hooks run (v%s) is older than the daemon (v%s). Owner action, not a task "+
		"for this session: update that copy of seam, or point the hooks at a current one with "+
		"`seamlessd install-hooks --seam <path>`.", seam, daemon)
}

// relayBehindNotice tells the owner that the relay a request came through
// runs an older release than the server. The relay runs root's own copy of
// seamlessd, which the owner updates with `seamlessd relay upgrade` there, in
// their own terminal (decision D-2), never an agent's shell -- unless the
// owner handed the relay its binary, and then it follows the server itself
// (relay_self_serve.go) within the hour, or doctor says why it has not.
func relayBehindNotice(relay, server update.Version) string {
	return fmt.Sprintf("This computer's relay (v%s) is older than the server (v%s). Owner action, not a task for this "+
		"session: run `seamlessd relay upgrade` on this computer from the owner's own terminal; a relay that updates "+
		"itself catches up within the hour (see `seamlessd doctor` there).", relay, server)
}
