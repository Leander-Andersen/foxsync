-- foxsync D1 schema v28: indexes for filtering the audit log (0.13). Additive only.

CREATE INDEX audit_action_id ON audit_log (action, id);
CREATE INDEX audit_target ON audit_log (target, id);
CREATE INDEX audit_at ON audit_log (at);
