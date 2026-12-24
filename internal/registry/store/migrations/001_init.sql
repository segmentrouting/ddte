-- ddte-registry: the small durable state TE agents share. Tables only; the
-- packages that use them arrive one at a time.

-- One row per link the registry has been told about. capacity_bps is the
-- latest reservable capacity an agent reported (the BGP-LS maximum reservable
-- bandwidth); NULL means no agent has reported one, which is never the same as
-- zero or unlimited.
CREATE TABLE links (
    link_key             text PRIMARY KEY,
    capacity_bps         bigint CHECK (capacity_bps >= 0),
    capacity_changed_at  timestamptz,
    capacity_reported_by text NOT NULL DEFAULT '',
    capacity_changes     bigint NOT NULL DEFAULT 0
);

-- A reservation belongs to an SR Policy or a path class, not to an agent.
-- Priorities run 0 (highest) to 7 (lowest); the hold priority is never weaker
-- than the setup priority, so it is numerically no larger.
CREATE TABLE reservations (
    id              bigserial PRIMARY KEY,
    owner_kind      text NOT NULL CHECK (owner_kind IN ('sr_policy', 'path_class')),
    owner_key       text NOT NULL CHECK (owner_key <> ''),
    setup_priority  smallint NOT NULL CHECK (setup_priority BETWEEN 0 AND 7),
    hold_priority   smallint NOT NULL CHECK (hold_priority BETWEEN 0 AND 7),
    start_time      timestamptz,
    end_time        timestamptz,
    revision        bigint NOT NULL DEFAULT 1,
    last_changed_by text NOT NULL DEFAULT '',
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    UNIQUE (owner_kind, owner_key),
    CHECK (hold_priority <= setup_priority),
    CHECK (end_time IS NULL OR start_time IS NULL OR end_time > start_time)
);
CREATE INDEX reservations_end_time ON reservations (end_time) WHERE end_time IS NOT NULL;

CREATE TABLE reservation_links (
    reservation_id bigint NOT NULL REFERENCES reservations (id) ON DELETE CASCADE,
    link_key       text NOT NULL REFERENCES links (link_key),
    bandwidth_bps  bigint NOT NULL CHECK (bandwidth_bps >= 0),
    PRIMARY KEY (reservation_id, link_key)
);
CREATE INDEX reservation_links_link ON reservation_links (link_key);

-- The designated TE agent of an association group. A designation whose
-- expires_at has passed can be taken by the next agent to ask.
CREATE TABLE association_groups (
    tenant           text NOT NULL,
    type             smallint NOT NULL,
    id               text NOT NULL CHECK (id <> ''),
    designated_agent text NOT NULL,
    designated_at    timestamptz NOT NULL,
    expires_at       timestamptz NOT NULL,
    PRIMARY KEY (tenant, type, id)
);

-- Intent templates are stored as the serialized IntentTemplate message.
CREATE TABLE intent_templates (
    name       text PRIMARY KEY,
    template   bytea NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- The color map. A template a color uses cannot be deleted.
CREATE TABLE color_entries (
    color         bigint PRIMARY KEY CHECK (color > 0 AND color <= 4294967295),
    template_name text NOT NULL REFERENCES intent_templates (name) ON DELETE RESTRICT,
    entry         bytea NOT NULL,
    updated_at    timestamptz NOT NULL DEFAULT now()
);
