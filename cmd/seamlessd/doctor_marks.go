package main

import (
	"context"
	"fmt"

	"github.com/arctop/seamless/internal/store"
)

// treeMarksChecks is doctor's row on the marks restricted accounts' process
// trees leave (store.MarkTree): how many there are and how many processes they
// name, so an owner can watch how fast the table grows. Two numbers and no
// name. No row where nothing was ever marked, or the schema is not this
// binary's.
func treeMarksChecks(ctx context.Context, d doctorDB) []check {
	const name = "tree_marks"
	if d.current == nil {
		return nil
	}
	marks, processes, err := store.CountTreeMarks(ctx, d.current)
	switch {
	case err != nil:
		return []check{{statusWarn, name, "not counted: " + err.Error()}}
	case marks == 0:
		return nil
	}
	return []check{{statusInfo, name, fmt.Sprintf("rows=%d processes=%d", marks, processes)}}
}
