-- When a link's reported capacity first fell below the bandwidth held on it,
-- and has stayed below since. NULL when the link fits. The sweep preempts only
-- once the shortfall has lasted the configured hold-down, and keeping the time
-- here means a registry restart does not restart the hold-down.
ALTER TABLE links ADD COLUMN oversubscribed_since timestamptz;

-- The sweep deletes events older than the retention in bounded batches.
CREATE INDEX reservation_events_created_at ON reservation_events (created_at);
