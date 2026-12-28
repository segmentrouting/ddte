-- Reservations the registry released without the holder asking. The bandwidth
-- registry writes a row in the same transaction that preempts a reservation, so
-- no preemption is lost if the registry stops before anyone is told; the stream
-- that notifies holders' agents (WatchPreemptions) reads from this table.
-- reason is a ddte.common.v1alpha1.Reason value: 5 (preempted) now, and 7
-- (lease expired) when end_time expiry arrives.
CREATE TABLE reservation_events (
    id                  bigserial PRIMARY KEY,
    owner_kind          text NOT NULL CHECK (owner_kind IN ('sr_policy', 'path_class')),
    owner_key           text NOT NULL CHECK (owner_key <> ''),
    preempting_priority smallint CHECK (preempting_priority BETWEEN 0 AND 7),
    link_keys           text[] NOT NULL,
    reason              smallint NOT NULL,
    changed_by          text NOT NULL DEFAULT '',
    created_at          timestamptz NOT NULL
);
