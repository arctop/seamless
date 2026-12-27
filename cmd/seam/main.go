// Command seam is the headless Seamless CLI. In P2 it speaks JSON-RPC to a
// running seamlessd over /api/mcp for the minimal loop: prime (session_start +
// briefing), remember (memory_write), recall, and status. It reads the config
// file the server's search would find in the same two places -- $SEAMLESS_CONFIG,
// then ~/.config/seamless/seamless.yaml -- so it targets the same address and
// static key. Unlike seamlessd it never reads ./seamless.yaml (config.LoadClient):
// its hooks and bridge run in the agent's repository, which is not the owner's to
// configure from.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"

	mcpclient "github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/client/transport"
	"github.com/mark3labs/mcp-go/mcp"

	"github.com/arctop/seamless/internal/agentproc"
	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/mcp/mcpversion"
)

func main() {
	os.Exit(dispatch(context.Background(), newEnv(), os.Args[1:]))
}

// dispatch resolves argv and returns the process exit code.
//
// Every command is in the table now, so this is the whole of it. The exit codes
// are the parse/execute split the table made free:
//
//	--help, -h, help, <cmd> --help   0, to stdout
//	success                          0
//	handler error                    1, or the error's own seamExitCode(); a
//	                                 seamQuiet error prints no "error:" line
//	unparseable command line         c.usageExit() -- 2, except hook (see spec.go)
//
// A handler error carries its own code only through the unexported
// seamExitCode method, so only an error type in this package can: an
// *exec.ExitError a handler wraps keeps exit 1. seam lock check's refusal is
// one (77, the only code its git hooks refuse on).
//
// --help reaching stdout at 0 is itself a fix: flag.ErrHelp used to fall through
// the same funnel as a real failure, so `seam capture --help` printed
// "error: flag: help requested" and exited 1.
func dispatch(ctx context.Context, e *env, argv []string) int {
	if len(argv) == 0 {
		fmt.Fprint(e.stderr, helpText())
		return 2
	}
	switch argv[0] {
	case "help", "-h", "--help":
		fmt.Fprint(e.stdout, helpText())
		return 0
	case "-v", "--version":
		// The flag spellings are rewritten to the command rather than handled
		// here, so all three reach one handler: seamlessd accepts the same three
		// (main.go's "version", "-v", "--version"), and a second implementation
		// is how the two binaries would drift back apart.
		argv = append([]string{"version"}, argv[1:]...)
	}

	c, _, ok := lookup(commands(), argv)
	if !ok {
		// unknownCommand already names a family's members ("task bogus" lists
		// them), so only a word that belongs to no family earns the whole page.
		fmt.Fprintln(e.stderr, "error:", unknownCommand(commands(), argv))
		if len(familyOf(commands(), argv[0])) == 0 {
			fmt.Fprint(e.stderr, helpText())
		}
		return 2
	}
	p, err := parse(commands(), argv)
	switch {
	case errors.Is(err, flag.ErrHelp):
		fmt.Fprint(e.stdout, commandHelp(*c))
		return 0
	case err != nil:
		fmt.Fprintln(e.stderr, "error:", err)
		fmt.Fprintf(e.stderr, "usage: %s\n", synopsis(*c))
		return c.usageExit()
	}
	if err := p.cmd.run(ctx, e, p.opts, p.pos); err != nil {
		// A quiet error said what it had to on its own (seam lock run passes
		// its command's status through, and prints its own line).
		var quiet interface{ seamQuiet() }
		if !errors.As(err, &quiet) {
			fmt.Fprintln(e.stderr, "error:", err)
		}
		var coded interface{ seamExitCode() int }
		if errors.As(err, &coded) {
			return coded.seamExitCode()
		}
		return 1
	}
	return 0
}

// hostHeader carries this machine's name to the daemon on every MCP request.
// It mirrors internal/mcp.HostHeader; the CLI keeps its own literal for the same
// reason it keeps its own hook client enum -- importing that package would drag
// SQLite into a binary whose job is one HTTP call -- and a test pins the two.
const hostHeader = "X-Seamless-Host"

// agentProcessHeader names the agent process (agentproc.Anchor) that launched
// this CLI. The SessionStart hook names the same process on the ambient session
// it creates, which is how the daemon binds this connection to that session with
// no session_start call. It mirrors internal/mcp.AgentProcessHeader, pinned by a
// test like hostHeader.
const agentProcessHeader = "X-Seamless-Agent-Process"

// seamCLIClient is the name the CLI's MCP client gives the daemon: at
// initialize, and in clientHeader on every request, which a daemon restart
// cannot forget (internal/mcp's ClientHeader). The daemon answers that
// client with counts, never with notices or messages, which the CLI would
// not show. clientHeader mirrors internal/mcp.ClientHeader, pinned by a test
// like hostHeader.
const (
	seamCLIClient = "seam-cli"
	clientHeader  = "X-Seamless-Client"
)

// mcpHeaders is the header set every MCP client in this CLI sends: the bearer
// key, plus the machine the caller is on and the agent process that launched it.
// One constructor so `seam mcp-headers` and dial cannot drift apart; the proxy
// bridge sets the same two identity headers per request.
func mcpHeaders(cfg config.Config) map[string]string {
	h := map[string]string{"Authorization": "Bearer " + cfg.MCP.APIKey}
	if host := config.Hostname(); host != "" {
		h[hostHeader] = host
	}
	if proc, ok := agentproc.Anchor(); ok {
		h[agentProcessHeader] = proc
	}
	return h
}

// agentProcessCallKey carries, on one call's context, an agent process
// identity that call names in place of the connection's own (withAgentProcess).
type agentProcessCallKey struct{}

// withAgentProcess returns ctx for a call that names proc as the agent process
// instead of the one mcpHeaders named for the connection. The daemon reads the
// header on every request, so one connection can ask as several processes;
// `seam lock check` (lcList) and `seam lock run` (lrAsAgent) do, walking up
// agentproc.Chain.
func withAgentProcess(ctx context.Context, proc string) context.Context {
	return context.WithValue(ctx, agentProcessCallKey{}, proc)
}

// callAgentProcess is the transport's per-request header hook: the identity
// withAgentProcess put on the request's context, if any.
func callAgentProcess(ctx context.Context) map[string]string {
	if proc, _ := ctx.Value(agentProcessCallKey{}).(string); proc != "" {
		return map[string]string{agentProcessHeader: proc}
	}
	return nil
}

// dial loads config (config.LoadClient, never ./seamless.yaml) and returns an
// initialized MCP client plus the base URL.
func dial(ctx context.Context) (*mcpclient.Client, config.Config, error) {
	cfg, err := config.LoadClient()
	if err != nil {
		return nil, cfg, err
	}
	return dialWith(ctx, cfg)
}

// dialWith is dial against an already-loaded config: the one place an MCP
// client is built, so every command -- and `seam call` -- sends the same headers
// (mcpHeaders) over the same connection path (cfg.HTTPClient, which dials the
// peer_auth socket when server_url names one). Tests aim it at a stand-in
// daemon instead of loading a config file.
func dialWith(ctx context.Context, cfg config.Config) (*mcpclient.Client, config.Config, error) {
	// No whole-request deadline: a tool call may wait on the embeddings
	// provider (recall) and be legitimately slow. The dial timeout inside
	// httpClient is what makes a down daemon fail fast.
	hc, err := cfg.HTTPClient(0)
	if err != nil {
		return nil, cfg, err
	}
	hc.CheckRedirect = config.RefuseRedirect
	hc.Transport = statusTransport{hc.Transport}
	// clientHeader goes on this client's requests alone: mcpHeaders is also
	// what `seam mcp-headers` hands an agent's own MCP client, which must
	// never pass for the CLI.
	headers := mcpHeaders(cfg)
	headers[clientHeader] = seamCLIClient
	cli, err := mcpclient.NewStreamableHttpClient(cfg.ServerURL()+"/api/mcp",
		transport.WithHTTPHeaders(headers),
		transport.WithHTTPHeaderFunc(callAgentProcess),
		transport.WithHTTPBasicClient(hc))
	if err != nil {
		return nil, cfg, err
	}
	if err := cli.Start(ctx); err != nil {
		return nil, cfg, err
	}
	var initReq mcp.InitializeRequest
	initReq.Params.ProtocolVersion = mcpversion.Client
	initReq.Params.ClientInfo = mcp.Implementation{Name: seamCLIClient, Version: "0"}
	if _, err := cli.Initialize(ctx, initReq); err != nil {
		return nil, cfg, fmt.Errorf("connect to seamlessd at %s: %w", cfg.DaemonAddress(), err)
	}
	return cli, cfg, nil
}

// callTool invokes a tool and returns its decoded JSON result.
func callTool(ctx context.Context, cli *mcpclient.Client, name string, args map[string]any) (map[string]any, error) {
	out, _, err := callToolNotices(ctx, cli, name, args, nil)
	return out, err
}

// taskRowsMetaKey is the _meta key by which a command asks tasks_list and
// tasks_ready for tasks without their bodies (internal/mcp's TaskRowsMetaKey;
// call_catalog_test holds the two equal).
const taskRowsMetaKey = "seamless/task_rows"

// callTaskRows is callTool for a command that prints no body: a plan's bodies
// can be megabytes.
func callTaskRows(ctx context.Context, cli *mcpclient.Client, name string, args map[string]any) (map[string]any, error) {
	out, _, err := callToolNotices(ctx, cli, name, args, map[string]any{taskRowsMetaKey: true})
	return out, err
}

// pendingNoticesMetaKey is the _meta key under which the daemon says how many
// notices wait for the session a call identified (internal/mcp's
// PendingNoticesMetaKey; call_catalog_test holds the two equal). The seam CLI
// never takes a notice: only the agent's own prompt or tool call does.
const pendingNoticesMetaKey = "seamless/pending_notices"

// pendingMessagesMetaKey is the _meta key under which the daemon says how
// many message board messages wait for that session (internal/mcp's
// PendingMessagesMetaKey). They are among the notices counted under
// pendingNoticesMetaKey too.
const pendingMessagesMetaKey = "seamless/pending_messages"

// noticesWithheldMetaKey is the _meta key under which the daemon says that it
// leaves those counts out, the session the call names being another agent's
// (internal/mcp's NoticesWithheldMetaKey).
const noticesWithheldMetaKey = "seamless/notices_withheld"

// seamCLIMetaKey is the _meta key under which the daemon marks a result it
// answered as the CLI's (internal/mcp's SeamCLIMetaKey).
const seamCLIMetaKey = "seamless/seam_cli"

// pendingCounts is what a result's _meta says waits for the session the call
// identified: notices (board messages among them) and board messages. cli
// is whether the daemon marked the result as the CLI's: without the mark
// the counts are unsaid, not zero. withheld is whether the daemon said that
// they are left out, which one older than that mark never says.
type pendingCounts struct {
	notices, messages int
	cli, withheld     bool
}

// callToolNotices is callTool that also returns what the daemon says waits
// for the session it credited the call to: zeros when it says nothing, and
// from a daemon that predates the counts.
func callToolNotices(ctx context.Context, cli *mcpclient.Client, name string, args, meta map[string]any) (map[string]any, pendingCounts, error) {
	res, text, err := callToolMeta(ctx, cli, name, args, meta)
	if err != nil {
		return nil, pendingCounts{}, err
	}
	var out map[string]any
	if text != "" {
		// Every successful tool result is marshalled JSON, so unreadable text means
		// something other than seamlessd answered. Propagate rather than returning a
		// nil map, which callers would render as a confident empty result.
		if err := json.Unmarshal([]byte(text), &out); err != nil {
			return nil, pendingCounts{}, fmt.Errorf("unreadable %s response from seamlessd: %w", name, err)
		}
	}
	return out, pendingCounts{notices: pendingNotices(res), messages: pendingMessages(res),
		cli: marked(res, seamCLIMetaKey), withheld: marked(res, noticesWithheldMetaKey)}, nil
}

// marked reports whether res's _meta carries the daemon's mark key: that it
// answered the call as the CLI's, or left the counts out.
func marked(res *mcp.CallToolResult, key string) bool {
	if res == nil || res.Meta == nil {
		return false
	}
	is, _ := res.Meta.AdditionalFields[key].(bool)
	return is
}

// pendingNotices reads the count under pendingNoticesMetaKey, 0 when the
// result carries none or something that is not a whole positive number.
func pendingNotices(res *mcp.CallToolResult) int { return metaCount(res, pendingNoticesMetaKey) }

// pendingMessages reads the count under pendingMessagesMetaKey, as
// pendingNotices reads its own.
func pendingMessages(res *mcp.CallToolResult) int { return metaCount(res, pendingMessagesMetaKey) }

// metaCount reads a whole positive count under key in res's _meta, 0 for
// anything else.
func metaCount(res *mcp.CallToolResult, key string) int {
	if res == nil || res.Meta == nil {
		return 0
	}
	n, ok := res.Meta.AdditionalFields[key].(float64)
	if !ok || n < 1 || n != float64(int(n)) {
		return 0
	}
	return int(n)
}

// callToolRaw invokes a tool and returns its result text exactly as the daemon
// sent it, or the tool's error text as the error. callTool decodes it; --json
// and `seam call` print it untouched, so no field the daemon added is lost to a
// client that predates it.
//
// args is passed to the transport as-is: `seam call` hands it any JSON object,
// the commands hand it their own map.
func callToolRaw(ctx context.Context, cli *mcpclient.Client, name string, args any) (string, error) {
	_, text, err := callToolResult(ctx, cli, name, args)
	return text, err
}

// callToolResult invokes a tool and returns its result and first text, or the
// tool's error text as the error.
func callToolResult(ctx context.Context, cli *mcpclient.Client, name string, args any) (*mcp.CallToolResult, string, error) {
	return callToolMeta(ctx, cli, name, args, nil)
}

// callToolMeta is callToolResult for a call that carries _meta fields. A tool
// error the daemon marked as its own failure is a fault (daemon_fault.go).
func callToolMeta(ctx context.Context, cli *mcpclient.Client, name string, args any, meta map[string]any) (*mcp.CallToolResult, string, error) {
	params := mcp.CallToolParams{Name: name, Arguments: args}
	if len(meta) > 0 {
		params.Meta = mcp.NewMetaFromMap(meta)
	}
	res, err := cli.CallTool(ctx, mcp.CallToolRequest{Params: params})
	if err != nil {
		return nil, "", err
	}
	text := firstText(res)
	if res.IsError {
		err := fmt.Errorf("%s", text)
		if res.Meta != nil && res.Meta.AdditionalFields[retryableMetaKey] == true {
			err = &faultError{err}
		}
		return nil, "", err
	}
	return res, text, nil
}

func firstText(res *mcp.CallToolResult) string {
	if res == nil {
		return ""
	}
	for _, c := range res.Content {
		if tc, ok := c.(mcp.TextContent); ok {
			return tc.Text
		}
	}
	return ""
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func num(v any) float64 {
	f, _ := v.(float64)
	return f
}
