-- Tab grants (plan dispatcher-hub, DA-T3): the owner's grant of one
-- compartment (or standalone fenced project) to one agent tab of a
-- family-shaped restricted account, whose entry lists the project under
-- grantable. Its request and its grant are the rows a grant's are (kind
-- grant, keyed on the tab's agent process), marked with the account they were
-- filed for.
--
--   access_approvals.account    the restricted account a tab request asks for,
--                               "" for every other request (the owner's).
--   access_grants.account       the same, copied by the approve transaction:
--                               a tab grant. It implies no flow out of its
--                               target (store.HolderFlows); the flows its
--                               approval cleared are recorded rows.
--   access_grants.expiry_recorded_at
--                               when access.expired was recorded for a tab
--                               grant whose end passed with no revocation,
--                               NULL until then: the marker that records it
--                               once, by the gardener's sweep or at the first
--                               judgment after the end, whichever comes first.
--
-- Additive only: three new columns with defaults, which the previous release
-- never reads (its statements name their columns). ADD COLUMN cannot run
-- twice: a database whose migration record was cut back below this one finds
-- the columns there (Present) and moves on.
ALTER TABLE access_approvals ADD COLUMN account TEXT NOT NULL DEFAULT '';
ALTER TABLE access_grants ADD COLUMN account TEXT NOT NULL DEFAULT '';
ALTER TABLE access_grants ADD COLUMN expiry_recorded_at TEXT;

CREATE INDEX IF NOT EXISTS idx_access_grants_tab_expiry
    ON access_grants(expires_at)
 WHERE account <> '' AND revoked_at IS NULL AND expiry_recorded_at IS NULL;
