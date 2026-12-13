-- 0002_audit_action_result_time_index.sql: composite index for the filtered,
-- newest-first audit page (SearchAuditPage's action+result filters with
-- ORDER BY timestamp DESC, id DESC). PR-14 EXPLAIN evidence: on a 100,000-row
-- audit log the filtered page plan went from SEARCH via ix_audit_logs_result
-- (scanning every 'success' row) + USE TEMP B-TREE FOR ORDER BY (49.9 ms
-- median) to SEARCH USING COVERING INDEX on this index (0.17 ms median).
-- The pre-PR-14 single-column action/result indexes stay (they serve
-- action-only / result-only filters and distinct-value dropdowns).
CREATE INDEX ix_audit_logs_action_result_time ON audit_logs (action, result, timestamp DESC, id DESC);
