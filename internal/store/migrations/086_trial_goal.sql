-- What a lab is investigating (lab_open's goal). A lab is no row of its own,
-- only the label its trials carry, so the goal rides on a trial too: the first
-- one recorded after lab_open named it, or one that names it itself. The lab's
-- goal is the newest a reader may see, which puts it behind the same fence, in
-- the same archives and through the same project moves as the trial that
-- carries it.
--
-- '' is a trial that names none, as every trial from before this column is.
ALTER TABLE trials ADD COLUMN goal TEXT NOT NULL DEFAULT '';
