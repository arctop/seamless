package main

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/warrant"
)

// approversExport prints the pinned-keys document warrant executors pin
// (seamless.warrant-keys/1, package warrant): every passkey enrolled under
// the relying party this daemon serves (config.RelyingParty), with its
// credential id, COSE key, SPKI and fingerprint, and the origins an
// assertion may come from. Only out receives the document; what was left
// out, and the fingerprint check the owner makes before pinning, go to
// notes. Touch ID keys are never exported: they sign an access request's
// facts, never a warrant.
func approversExport(ctx context.Context, db *sql.DB, cfg config.Config, out, notes io.Writer, now time.Time) error {
	rpID, origins := cfg.RelyingParty()
	creds, err := store.ApproverCredentials(ctx, db, store.ApproverPasskey)
	if err != nil {
		return err
	}
	keys := warrant.NewKeys(rpID, origins, now)
	var elsewhere, unrecorded int
	for _, c := range creds {
		switch c.RPID {
		case rpID:
			if err := keys.AddPasskey(c.Name, c.CredentialID, c.PublicKey); err != nil {
				return fmt.Errorf("passkey %s: %w", c.ID, err)
			}
		case "":
			unrecorded++
		default:
			elsewhere++
		}
	}
	doc, err := keys.Marshal()
	if err != nil {
		return err
	}
	if _, err := out.Write(doc); err != nil {
		return err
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
	if elsewhere > 0 {
		fmt.Fprintf(notes, "Left out %d passkey(s) enrolled under another relying party: they cannot sign for %s.\n", elsewhere, rpID)
	}
	if unrecorded > 0 {
		fmt.Fprintf(notes, "Left out %d passkey(s) enrolled before Seamless recorded relying parties: enroll them again to export them.\n", unrecorded)
	}
	fmt.Fprintln(notes, "An executor never fetches keys: export again, and re-pin, after adding or removing a passkey.")
	return nil
}
