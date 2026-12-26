-- The auto-merge settings fanind switched off on bot PRs while a ci or release hold stands (SCENARIOS MG-38).
CREATE TABLE bot_holds (
    project TEXT NOT NULL,
    pr      INTEGER NOT NULL,
    method  TEXT NOT NULL,
    subject TEXT,
    body    TEXT,
    held_at INTEGER NOT NULL,
    PRIMARY KEY (project, pr)
) STRICT;
