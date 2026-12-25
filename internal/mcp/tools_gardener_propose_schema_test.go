package mcp

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/gardener"
)

// The schema of one gardener_propose operation is the agent's manual, and
// nothing validates it but the handler: so it must BE the handler's tables.
// The op enum is the gardener's list, the kind enum the canonical kinds, and
// the declared fields exactly the ones some operation takes.
func TestGardenerProposeSchemaIsTheHandlersTables(t *testing.T) {
	tool := gardenerProposeTool()
	prop, err := propSchema(tool.InputSchema, "ops")
	require.NoError(t, err)
	require.Equal(t, []string{"ops"}, tool.InputSchema.Required)
	item, ok := prop["items"].(map[string]any)
	require.True(t, ok, "ops declares its item schema")
	require.Equal(t, "object", item["type"])
	require.Equal(t, []string{"op"}, item["required"])
	fields, ok := item["properties"].(map[string]any)
	require.True(t, ok)

	enum := func(name string) []string {
		p, ok := fields[name].(map[string]any)
		require.True(t, ok, name)
		got, declared, err := enumValues(p, name)
		require.NoError(t, err)
		require.True(t, declared, "%s declares an enum", name)
		return got
	}
	require.Equal(t, gardener.OpNames, enum("op"), "the op enum is the gardener's own list")
	require.Equal(t, asStrings(core.MemoryKinds), enum("kind"), "the kind enum is the canonical set")

	// Every operation the gardener files has a field table, and no other.
	ops := make([]string, 0, len(proposeOpFields))
	for op := range proposeOpFields {
		ops = append(ops, op)
	}
	require.ElementsMatch(t, gardener.OpNames, ops)

	// The schema declares op plus every field some operation takes: a field
	// the handler reads and the schema hides could never be sent, and one the
	// schema offers and no operation takes would always be refused.
	want := []string{"op"}
	for _, taken := range proposeOpFields {
		for _, f := range taken {
			if !slices.Contains(want, f) {
				want = append(want, f)
			}
		}
	}
	declared := make([]string, 0, len(fields))
	for name, spec := range fields {
		declared = append(declared, name)
		desc, _ := spec.(map[string]any)["description"].(string)
		require.NotEmpty(t, desc, "%s says what it is", name)
	}
	require.ElementsMatch(t, want, declared)

	// The nested objects of a split declare exactly what the handler reads.
	nested := func(name string) []string {
		p, ok := fields[name].(map[string]any)
		require.True(t, ok, name)
		if items, ok := p["items"].(map[string]any); ok {
			p = items
		}
		props, ok := p["properties"].(map[string]any)
		require.True(t, ok, name)
		out := make([]string, 0, len(props))
		for k := range props {
			out = append(out, k)
		}
		return out
	}
	require.ElementsMatch(t, proposeProjectFields, nested("children"))
	require.ElementsMatch(t, proposeProjectFields, nested("shared"))
	require.ElementsMatch(t, proposeAssignmentFields, nested("assignments"))

	// The description names every operation with the fields it takes, and
	// its example is a call the handler reads.
	for op, taken := range proposeOpFields {
		for _, f := range taken {
			if f == "reason" {
				continue // said once, for every operation but split
			}
			require.Regexp(t, op+` \{[^}]*\b`+f+`\b[^}]*\}`, tool.Description, "the description says %s takes %s", op, f)
		}
	}
	_, example, found := strings.Cut(tool.Description, "Example: ")
	require.True(t, found)
	var call struct {
		Request string           `json:"request"`
		Ops     []map[string]any `json:"ops"`
	}
	require.NoError(t, json.Unmarshal([]byte(strings.TrimSuffix(example, ".")), &call), "the example is one JSON object")
	require.NotEmpty(t, call.Request)
	require.Len(t, call.Ops, 2)
	for _, op := range call.Ops {
		name, _ := op["op"].(string)
		require.NoError(t, proposeKnownFields(op, append([]string{"op"}, proposeOpFields[name]...), name))
	}
	require.NotContains(t, strings.ToLower(tool.Description), "read-only")
}

// A restricted account is told the tool is not for it, in the words it reads
// for the two request tools, and the owner's list is untouched.
func TestGardenerProposeRestrictedText(t *testing.T) {
	tools := Catalog()
	shown := restrictedToolText(tools, false)
	for i, tool := range tools {
		switch tool.Name {
		case "gardener_propose", "gardener_request", "gardener_split":
			require.Equal(t, restrictedGardenerPlanDesc, shown[i].Description, tool.Name)
			require.NotEqual(t, restrictedGardenerPlanDesc, tool.Description, "the shared list is copied, never written through")
		case "gardener_proposals", "gardener_apply":
			require.Equal(t, tool.Description, shown[i].Description, tool.Name)
		}
	}
}
