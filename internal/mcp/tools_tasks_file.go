package mcp

// tasks_file (plan dispatcher-hub, S2): a warrant executor whose config entry
// has a file_tasks block asks Seamless to create exactly the task a warrant it
// claimed asks for. The tool takes one argument, the warrant's id: the task's
// project, title, body and plan come from the warrant's own params, byte for
// byte, never from the executor (warrants.Service.FileTask judges the rest).
//
// The tool is not part of the catalog (Catalog, ToolCount): a server
// registers it only while some executor's entry has file_tasks
// (Config.OfferTasksFile, with a warrants service), and offers it -- tools/list
// and tools/call alike (warrantFilter) -- only to such an executor, while the
// warrants feature is on. Every other install's tool surface, doctor lines and
// documented catalog are exactly as before, and no requester, restricted
// account or owner's agent ever sees it.
//
// Its tool.call event keeps no arguments and no result (withholdCallText),
// and its answer carries ids, the label and the content hash, never the
// task's title or body: the executor holds those in the warrant already.

import (
	"context"
	"errors"

	"github.com/mark3labs/mcp-go/mcp"

	"github.com/arctop/seamless/internal/access"
	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/warrants"
)

// TasksFileTool is the tool's name.
const TasksFileTool = "tasks_file"

func tasksFileTool() mcp.Tool {
	return mcp.NewTool(TasksFileTool, hintAdd(),
		mcp.WithDescription("File the task a warrant you claimed asks for (an executor whose entry has file_tasks only). "+
			"Seamless creates the task from the warrant's own params -- project, title, body and plan -- byte for byte: "+
			"you pass the warrant's id and nothing else, so you may file or refuse a request, never change it. The task "+
			"shows \"filed via <your label> for <the requesting session's id>\", carries the requesting conversation's "+
			"provenance stamps, and lands proposed (held for the owner's approval) where file_tasks.proposed says so. A "+
			"warrant files one task, once. Filing sends no receipt: send warrant_receipt outcome=executed afterwards, "+
			"citing the task's id in refs. Refused, each with its reason code: not_claimed (not a warrant you claimed), "+
			"receipted (you already sent its receipt), expired (the warrant's expiry has passed: file before it does), "+
			"not_filing_action (its action is not one of file_tasks.actions), "+
			"already_filed, params (its params are not a task), size (title or body over the limit), destination (a "+
			"project file_tasks.into does not list, or one that is locked, fenced or a fenced family's member now), "+
			"no_valid_chain (file_tasks.under names a scope action and no valid signed scope warrant of it covers the "+
			"project) and converse (the requesting session's agent tab talked with a project through its converse list "+
			"since it asked)."),
		mcp.WithString("warrant", mcp.Required(), mcp.Description("the id of the warrant you claimed")),
	)
}

// offersTasksFile reports whether the server registers tasks_file: a
// warrants service, and an executor whose entry has file_tasks.
func (s *Server) offersTasksFile() bool { return s.cfg.Warrants != nil && s.cfg.OfferTasksFile }

func (s *Server) handleTasksFile(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	const tool = TasksFileTool
	withholdCallText(ctx)
	ctx = access.WithLockRequester(ctx, nil)
	// The tool filter already hides it from everyone else; this is the same
	// rule, held where the write is made.
	if !s.warrantsOn(ctx) {
		return errResult(tool, errors.New("not available: warrants are off"))
	}
	id := argString(req, "warrant")
	if id == "" {
		return errResult(tool, errors.New("warrant is required: the id of the warrant you claimed"))
	}
	f, err := s.cfg.Warrants.FileTask(ctx, id)
	if err != nil {
		return errResult(tool, err)
	}
	return jsonResult(tasksFileJSON(f))
}

// tasksFileJSON is tasks_file's answer: the task's id, project, plan ("" for
// none), status and approval state (native or proposed), its content hash,
// the warrant, the label and the requesting session, and what to do next. A
// fixed set of keys, and no title or body.
func tasksFileJSON(f warrants.Filed) map[string]any {
	t := f.Task
	return map[string]any{
		"id": t.ID, "project": t.ProjectSlug, "plan": t.PlanSlug, "status": string(t.Status),
		"approval": t.Approval.State.Word(), "hash": f.Hash, "warrant": f.Warrant.ID,
		"filed_via": t.Filed.Via, "filed_for": t.Filed.For,
		"next": "send warrant_receipt id=" + f.Warrant.ID + " outcome=executed refs={\"task\":\"" + t.ID +
			"\"}: filing sends no receipt",
	}
}

// filedJSON is a filed task's filing as taskJSON shows it: the label, the
// requesting session's id ("" once edited), the warrant, whether its title or
// body changed since the filing, and the line the console shows.
func filedJSON(f core.TaskFiling) map[string]any {
	return map[string]any{"via": f.Via, "for": f.For, "warrant": f.Warrant, "edited": f.Edited(), "line": f.Line()}
}
