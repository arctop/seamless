package access

import (
	"context"
	"fmt"
	"slices"
)

// Board conversations (plan dispatcher-hub, DA-T4): who may ask the owner for
// a conversation with a session in another project. The ask names the
// project, never a session the asker may not see, so it is metadata about the
// project: the asker must be able to name the project at all.

// ConversationAsks reports whether v may ask the owner for a board
// conversation into project: the owner's own socket view with a
// kernel-verified chain, for any project; a restricted account's socket view
// with a chain, for a project its entry lists under control or grantable;
// any other view, and the global scope, never. Whether the project exists,
// and whether it is the asker's own unit, are the approval service's to
// judge.
func (v View) ConversationAsks(project string) bool {
	if project == "" || !v.who.Socket || !v.who.HasProcess {
		return false
	}
	switch v.who.Kind {
	case KindOwner:
		return true
	case KindRestricted:
		rule, known := v.rule()
		return known && (slices.Contains(rule.control, project) || slices.Contains(rule.grantable, project))
	}
	return false
}

// ConversationNotAskable is the refusal of a conversation request for a
// project the asker may not name, in words that are the same whether the
// project exists or not.
func ConversationNotAskable(account, project string) error {
	who := "this agent"
	if account != "" {
		who = "account " + account
	}
	return &RefusalError{msg: fmt.Sprintf("%s asks for no conversation into project %s: an agent asks only about "+
		"projects its owner lets it name (project_list shows them) -- keep to those", who, project)}
}

// ConversationAsks is View.ConversationAsks for the View in ctx; no View asks
// for nothing.
func ConversationAsks(ctx context.Context, project string) bool {
	v, ok := FromContext(ctx)
	return ok && v.ConversationAsks(project)
}
