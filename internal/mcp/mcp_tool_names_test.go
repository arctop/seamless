package mcp_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/core"
	mcpserver "github.com/arctop/seamless/internal/mcp"
)

// core.MCPToolNames stands in for the catalog where the mcp package cannot be
// imported (the gardener's mishap-trigger pass): it is exactly Catalog's
// names, in its order, then the warrant tools.
func TestMCPToolNames_MatchTheCatalog(t *testing.T) {
	var names []string
	for _, tool := range mcpserver.Catalog() {
		names = append(names, tool.Name)
	}
	names = append(names, mcpserver.WarrantTools()...)
	require.Equal(t, names, core.MCPToolNames)
}
