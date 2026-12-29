-- A session's face (internal/face): the number its pixel portrait is drawn
-- from. It is chosen once, when the session starts, to look unlike the faces
-- of the sessions open at that moment, and kept for good, so two agents at
-- work together are told apart at a glance and each is the same on every
-- screen for as long as it is kept.
--
-- 0 is a session with none stored, as every session from before this column
-- is: it is drawn the face its id picks (face.FromString), which is as stable
-- and may look like another's.
ALTER TABLE sessions ADD COLUMN face INTEGER NOT NULL DEFAULT 0;
