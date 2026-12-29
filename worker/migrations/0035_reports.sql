-- Problem reports people sent (design section 122). body is exactly what arrived; words is its beginning, for the list.
-- Kept 90 days.
CREATE TABLE problem_reports (
  number      TEXT    NOT NULL PRIMARY KEY,
  account_id  TEXT    NOT NULL,
  device_id   TEXT    NOT NULL,
  device_name TEXT    NOT NULL,
  version     TEXT    NOT NULL,
  words       TEXT    NOT NULL,
  body        TEXT    NOT NULL,
  at          INTEGER NOT NULL,
  done_at     INTEGER
);
CREATE INDEX problem_reports_at ON problem_reports (at);
CREATE INDEX problem_reports_account ON problem_reports (account_id, at);
CREATE INDEX problem_reports_device ON problem_reports (device_id, at);
