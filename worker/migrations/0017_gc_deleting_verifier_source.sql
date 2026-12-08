-- foxsync D1 schema v17 (DESIGN section 51).
-- blobs.deleting: the GC marks a blob 1 in the same batch that removes its ownership rows, deletes the R2 object, and only
-- then deletes the row. While 1, uploads of that id answer 503 (try again) and nothing can start owning it (WS-11).
ALTER TABLE blobs ADD COLUMN deleting INTEGER NOT NULL DEFAULT 0;
-- account_keys.verifier_source: how the verifier was set. NULL = at key creation (or by a 0.10 Worker), 'votes' = two
-- devices agreed, 'accept' = the owner accepted one proposal. Only those two can be reset by an admin without force (WS-13).
ALTER TABLE account_keys ADD COLUMN verifier_source TEXT;
