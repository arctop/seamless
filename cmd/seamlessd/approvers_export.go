package main

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/warrants"
)

// approversExport prints the pinned-keys document warrant executors pin
// (seamless.warrant-keys/1, package warrant): every passkey enrolled under
// the relying party this daemon serves (config.RelyingParty), with its
// credential id, COSE key, SPKI and fingerprint, and the origins an
// assertion may come from. Only out receives the document; what was left
// out, and the fingerprint check the owner makes before pinning, go to
// notes. Touch ID keys are never exported: they sign an access request's
// facts, never a warrant. The export is recorded (warrants.RecordExport),
// so doctor and the console's Approvers page can say when the passkeys have
// changed since: the console's "Export for executors" builds the same
// document and records it the same way.
func approversExport(ctx context.Context, db *sql.DB, cfg config.Config, out, notes io.Writer, now time.Time) error {
	rpID, origins := cfg.RelyingParty()
	exp, err := warrants.ExportKeys(ctx, db, rpID, origins, now)
	if err != nil {
		return err
	}
	keys := exp.Keys
	if _, err := out.Write(exp.Doc); err != nil {
		return err
	}
	if err := warrants.RecordExport(ctx, db, exp, now); err != nil {
		return fmt.Errorf("record the export: %w", err)
	}
	if len(keys.Passkeys) == 0 {
		fmt.Fprintf(notes, "No passkey is enrolled under %s: the document lists none, so an executor that pins it accepts no passkey proof.\n", rpID)
	} else {
		fmt.Fprintf(notes, "Exported %d passkey(s) enrolled under %s, for %s. Before an executor pins this document, "+
			"check each fingerprint against `seamlessd approvers list`, run as the daemon's account:\n", len(keys.Passkeys), rpID, strings.Join(origins, ", "))
		for _, p := range keys.Passkeys {
			fmt.Fprintf(notes, "  %s  %q\n", p.Fingerprint, p.Name)
		}
	}
	if exp.Elsewhere > 0 {
		fmt.Fprintf(notes, "Left out %d passkey(s) enrolled under another relying party: they cannot sign for %s.\n", exp.Elsewhere, rpID)
	}
	if exp.Unrecorded > 0 {
		fmt.Fprintf(notes, "Left out %d passkey(s) enrolled before Seamless recorded relying parties: enroll them again to export them.\n", exp.Unrecorded)
	}
	fmt.Fprintln(notes, "An executor never fetches keys: export again, and re-pin, after adding or removing a passkey.")
	return nil
}
