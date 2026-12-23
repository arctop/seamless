package approval

import (
	"slices"

	"github.com/arctop/seamless/internal/access"
)

// Tree is the part of a kernel-verified process chain a family-shaped
// restricted account's read is recorded against (store.MarkTree): the
// processes that may hold what the caller reads. The daemon picks it from the
// kernel's chain and the kernel's program names alone, for hooks and MCP
// alike; nothing the client sends decides what is marked.
type Tree struct {
	// Hops are the marked processes, the caller first.
	Hops []access.ProcessToken
	// Agent is the hop a session row names as the process running it: the
	// nearest agent program above the caller; with none in the chain, the
	// hop the client's hint names when that hop is marked, else the top one.
	Agent access.ProcessToken
	// NoAgent is whether the chain has no agent program in it: a job that
	// runs seam by itself, or a process that detached itself from the agent
	// that started it. Text answered to such a tree is marked on these hops
	// alone.
	NoAgent bool
}

// Keys returns the whole key of every marked hop (access.ProcessToken.Key).
func (t Tree) Keys() []string {
	out := make([]string, len(t.Hops))
	for i, h := range t.Hops {
		out[i] = h.Key()
	}
	return out
}

// Claimed reports whether hint, the agent process a client named, is the one
// the daemon picked. An empty hint claims nothing.
func (t Tree) Claimed(hint string) bool {
	return hint == "" || hint == t.Agent.AgentID()
}

// TreeOf picks the Tree of chain, the caller first, with name naming each
// hop's program as the kernel reports it (the anchor rule's classify):
//
//   - every hop from the caller up to the outermost agent program, so a shell
//     or a tool an agent started marks that agent, and an agent started
//     inside another agent's shell marks both;
//   - with no agent program in the chain -- a job that runs seam with no
//     agent above it -- every hop up to the topmost one that is not a broad
//     ancestor: a terminal, a multiplexer, an editor, a login, an application
//     or the process manager started many unrelated programs, so a mark
//     there would label them all. A shell is marked: it is what runs a job's
//     commands one after another, and without it the only mark would sit on
//     the caller, which is gone when the answer arrives.
//
// hint is the agent process the client named, and it only chooses Agent among
// the marked hops when no program name does. ok is false when nothing can be
// marked: an empty chain, or one whose every hop is a broad ancestor.
func TreeOf(chain []access.ProcessToken, name func(access.ProcessToken) string, hint string) (Tree, bool) {
	top, nearest := -1, -1
	kinds := make([]program, len(chain))
	for i, t := range chain {
		kinds[i] = classify(name(t))
		if kinds[i].kind == programAgent && t.PID != 1 {
			top = i
			if nearest < 0 {
				nearest = i
			}
		}
	}
	if top < 0 {
		for i, t := range chain {
			if t.PID != 1 && (kinds[i].kind != programBroad || kinds[i].category == broadShell) {
				top = i
			}
		}
	}
	if top < 0 {
		return Tree{}, false
	}
	tree := Tree{Hops: append([]access.ProcessToken(nil), chain[:top+1]...), Agent: chain[top], NoAgent: nearest < 0}
	switch {
	case nearest >= 0:
		tree.Agent = chain[nearest]
	case hint != "":
		for _, t := range tree.Hops {
			if t.AgentID() == hint {
				tree.Agent = t
				break
			}
		}
	}
	return tree, true
}

// TreeFor is TreeOf for the chain of the request's principal who, its hops
// named as the anchor rule names them (programNamer): by programs, this
// daemon's kernel (nil: access.ProgramOf), for this machine's socket, and by
// the relay's own report for a relay's. ok is false for a relay's chain no
// report names, as for a chain with nothing to mark.
func TreeFor(who access.Principal, programs func(access.ProcessToken) string, hint string) (Tree, bool) {
	if !who.Socket || !who.HasProcess || len(who.Chain) == 0 {
		return Tree{}, false
	}
	name, named := namerOf(programs, who, who.Chain)
	if !named {
		return Tree{}, false
	}
	return TreeOf(who.Chain, name, hint)
}

// InChain reports whether the process a session row names, stamped (an agent
// process identity), is a hop of who's kernel-verified chain; false for "".
func InChain(who access.Principal, stamped string) bool {
	return stamped != "" && slices.ContainsFunc(who.Chain, func(t access.ProcessToken) bool { return t.AgentID() == stamped })
}

// KeyInChain is InChain for a process's whole key (access.ProcessToken.Key).
func KeyInChain(who access.Principal, key string) bool {
	return key != "" && slices.ContainsFunc(who.Chain, func(t access.ProcessToken) bool { return t.Key() == key })
}

// StampEnded reports whether the process a session row names, stamped (an
// agent process identity, "<pid>.<start>"), is known to have ended on the
// computer of who's chain: ended (nil: access.Ended) says so of the process
// with that pid and start time in this boot. A process of another computer,
// reported by a relay, is never known to have ended -- only its own kernel
// could say so -- and neither is one stamped names in no form this daemon
// writes.
func StampEnded(who access.Principal, stamped string, ended func(access.ProcessToken) bool) bool {
	if len(who.Chain) == 0 || who.Chain[0].Relay != "" {
		return false
	}
	t, ok := tokenOfStamp(stamped, who.Chain[0])
	if !ok {
		return false
	}
	if ended == nil {
		ended = access.Ended
	}
	return ended(t)
}

// StampKey is the whole key (access.ProcessToken.Key) of the process an agent
// process identity names on the computer of who's chain, this boot; "" when
// stamped is no identity or who has no chain.
func StampKey(who access.Principal, stamped string) string {
	if len(who.Chain) == 0 {
		return ""
	}
	t, ok := tokenOfStamp(stamped, who.Chain[0])
	if !ok {
		return ""
	}
	return t.Key()
}

// tokenOfStamp reads an agent process identity as a token of like's computer
// and boot.
func tokenOfStamp(stamped string, like access.ProcessToken) (access.ProcessToken, bool) {
	var pid int32
	var version uint64
	var dot bool
	for _, r := range stamped {
		switch {
		case r == '.' && !dot:
			dot = true
		case r < '0' || r > '9':
			return access.ProcessToken{}, false
		case !dot:
			if pid > 1<<27 {
				return access.ProcessToken{}, false
			}
			pid = pid*10 + (r - '0')
		default:
			if version > 1<<59 {
				return access.ProcessToken{}, false
			}
			version = version*10 + uint64(r-'0')
		}
	}
	t := access.ProcessToken{PID: pid, Version: version, Boot: like.Boot, Relay: like.Relay}
	if !dot || !t.Valid() || t.AgentID() != stamped {
		return access.ProcessToken{}, false
	}
	return t, true
}
