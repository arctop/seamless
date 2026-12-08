-- Task approval (plan family-fences-board-warrants, step FF5): a task filed
-- through a restricted account's control view is a real task in its plan,
-- held for the owner's approval.
--
-- approval_state is '' (native: written where it lives, which needs no
-- approval), 'proposed' (held: not ready and not claimable, listed in its
-- own group) or 'approved' (the owner approved its content). Approval
-- records the content hash it was given at -- "sha256:<hex>" over the RFC
-- 8785 form of {"v":1,"project","title","body","depends_on"} -- with when
-- and by whom (approved_hash, approved_at, approved_by). A later content
-- change returns the task to 'proposed' and keeps that record of the
-- approval it lost.
--
-- Every row written before this migration, and every row a previous release
-- inserts, is native. Additive only: a previous release ignores the columns
-- (so after a downgrade a proposed task reads as an ordinary one).
ALTER TABLE tasks ADD COLUMN approval_state TEXT NOT NULL DEFAULT ''
    CHECK (approval_state IN ('', 'proposed', 'approved'));
ALTER TABLE tasks ADD COLUMN approved_hash  TEXT NOT NULL DEFAULT '';
ALTER TABLE tasks ADD COLUMN approved_at    TEXT;
ALTER TABLE tasks ADD COLUMN approved_by    TEXT NOT NULL DEFAULT '';
