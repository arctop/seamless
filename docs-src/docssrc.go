// Package docssrc holds the guide pages the console's Help shows, as the files
// they are written in. It only embeds: go:embed cannot leave its own folder,
// so the package sits beside the pages, and cmd/docsgen, which reads this
// folder's .md files and nav.yaml, never notices it. The console renders them
// (internal/console/help_pages.go).
//
// What is in: the console reference, the glossary, the quickstart, the first
// prompts, every concept, and the guides that a screen, the console reference
// or one of these pages links to. What is out goes to the documentation
// website: the other references (the CLIs, the configuration, the hooks, the
// MCP tools), the install and client pages, the changelog and the internals.
// Every byte here is a byte of the binary (TestHelpPages_WhatIsEmbedded holds
// the sum).
package docssrc

import "embed"

// Help is the guide pages, by their path under docs-src ("concepts/memory.md").
//
//go:embed quickstart.md first-prompts.md concepts/*.md
//go:embed reference/console.md reference/glossary.md
//go:embed guides/coordinate-agents.md guides/data.md guides/family-fences.md
//go:embed guides/message-board.md guides/network-install.md guides/peer-auth.md
//go:embed guides/plan-mode.md guides/research-trials.md guides/troubleshooting.md
//go:embed guides/warrants.md guides/write-good-memories.md guides/write-screening.md
//go:embed guides/your-phone.md
var Help embed.FS
