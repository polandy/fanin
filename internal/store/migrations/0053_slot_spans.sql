-- Per-task times, the spans a run really holds a slot (model.HoldsSlot) and the slot-seconds they hold per hour,
-- project and class (SCENARIOS SF-30 to SF-33). queued_by_kind is a JSON object of wait kind to seconds.

ALTER TABLE task_facts ADD COLUMN working_seconds INTEGER NOT NULL DEFAULT 0;
ALTER TABLE task_facts ADD COLUMN gating_seconds INTEGER NOT NULL DEFAULT 0;
ALTER TABLE task_facts ADD COLUMN return_slot_wait_seconds INTEGER NOT NULL DEFAULT 0;
ALTER TABLE task_facts ADD COLUMN slot_waits INTEGER NOT NULL DEFAULT 0;
ALTER TABLE task_facts ADD COLUMN queued_seconds INTEGER NOT NULL DEFAULT 0;
ALTER TABLE task_facts ADD COLUMN queued_by_kind TEXT NOT NULL DEFAULT '{}';
ALTER TABLE task_facts ADD COLUMN pr_opened_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE task_facts ADD COLUMN pr_open_seconds INTEGER NOT NULL DEFAULT 0;

-- ended_at 0 means the run still holds the slot.
CREATE TABLE slot_spans (
    run_id     TEXT    NOT NULL,
    task_id    TEXT    NOT NULL,
    project    TEXT    NOT NULL,
    host       TEXT    NOT NULL,
    class      TEXT    NOT NULL,
    started_at INTEGER NOT NULL,
    ended_at   INTEGER NOT NULL,
    PRIMARY KEY (run_id, started_at)
) STRICT;

CREATE INDEX slot_spans_task ON slot_spans (task_id);
CREATE INDEX slot_spans_ended ON slot_spans (ended_at);

CREATE TABLE slot_class_hourly (
    hour         INTEGER NOT NULL,
    project      TEXT    NOT NULL,
    class        TEXT    NOT NULL,
    busy_seconds INTEGER NOT NULL,
    PRIMARY KEY (hour, project, class)
) STRICT;

ALTER TABLE slot_hourly ADD COLUMN peak_workers INTEGER NOT NULL DEFAULT 0;
