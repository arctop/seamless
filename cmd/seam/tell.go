package main

// seam tell -- point another live session at a note you left for it: the
// session_tell tool of the tell optional feature. The note carries the
// message; the recipient is told once, at its next prompt or Seamless tool
// call, with the note's id and never its text. A server with tells switched
// off does not list the tool, and the command says so in those words.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"strings"

	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/mcp"
)

var tellCmd = spec("tell", groupAgentLoop, "point another live session at a note you left for it (the tell feature)",
	exactly(1, "session").withHint("name the note with --note: seam tell <session> --note <note id>"),
	bindTell, runTell).withLong(`Calls session_tell. Write the message in a note first (notes_create, or a note
you both can read), then name the session -- the cc/<id> or cx/<id> on its
briefing's 'Seam session' line, a sess/... name, or its ULID -- and the note.
The session is told once, at its next prompt or Seamless tool call, with the
note's id and project, never its text; it reads the note and answers there.

The server refuses a note you cannot read, a session that is not found, not
active or another account's, a session whose project you may not write into
or whose project may not read the note's, and a session with as many tells
waiting as the server holds for one (its refusal names the number). Tells are
an optional feature, off by default: while it is off on the server, this
command says so and exits 1.`)

// tellToolName is the tool seam tell calls, and the one a server lists only
// while the tell feature is on.
const tellToolName = "session_tell"

// errTellNotServed is a server whose tools/list holds no session_tell.
var errTellNotServed = errors.New("this server does not offer session_tell: tells are switched off there " +
	"-- turn them on in its console under Settings -> Features, or with features.tell: true in its config -- " +
	"or the server predates them")

type tellOpts struct {
	note    *string
	session *string
}

func bindTell(fs *flag.FlagSet) *tellOpts {
	return &tellOpts{
		note:    fs.String("note", "", "the `ID` of the note the message is in (required)"),
		session: actorSessionFlag(fs),
	}
}

func runTell(ctx context.Context, e *env, o *tellOpts, pos []string) error {
	note := strings.TrimSpace(*o.note)
	if note == "" {
		return errors.New("--note is required: the id of the note your message is in (write it first with notes_create)")
	}
	cli, _, err := e.dial(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = cli.Close() }()
	out, err := callTool(ctx, cli, tellToolName, map[string]any{"to": pos[0], "note": note, "session": *o.session})
	if err != nil {
		if off := tellServed(ctx, cli); off != nil {
			return off
		}
		return err
	}
	fmt.Fprintf(e.stdout, "told %s about note %s: it is told once, at its next prompt or Seamless tool call\n",
		str(out["to"]), str(out["note"]))
	return nil
}

// tellServed returns errTellNotServed when the server lists no session_tell,
// nil when it does or when the list cannot be read (the call's own error
// stands).
func tellServed(ctx context.Context, cli *mcpclient.Client) error {
	res, err := cli.ListTools(ctx, mcp.ListToolsRequest{})
	if err != nil {
		return nil
	}
	for _, t := range res.Tools {
		if t.Name == tellToolName {
			return nil
		}
	}
	return errTellNotServed
}
