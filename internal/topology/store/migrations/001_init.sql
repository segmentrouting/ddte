-- SPDX-License-Identifier: Apache-2.0
-- Copyright 2026 The DDTE Authors

-- Authoritative current state, the append-only change log and operator values.
-- The AGE graph is not written in v0.1 (deferred to v1.0, docs/decisions.md,
-- 2026-12-22); nothing reads it.

-- One row. sequence is the last sequence assigned, incremented in the same
-- transaction as the writes it numbers, so sequences have no gaps (a Postgres
-- SEQUENCE would skip numbers on rollback). oldest_retained is the first
-- sequence still in the change log. published is the last sequence the bus
-- publisher has confirmed.
CREATE TABLE topology_meta (
    id              boolean PRIMARY KEY DEFAULT true CHECK (id),
    sequence        bigint NOT NULL,
    oldest_retained bigint NOT NULL,
    published       bigint NOT NULL
);
INSERT INTO topology_meta (id, sequence, oldest_retained, published) VALUES (true, 0, 1, 0);

-- The current merged element (collector fields plus operator attributes).
-- hash covers the merged form, so an upsert that changes nothing is a no-op.
CREATE TABLE topology_elements (
    kind        text NOT NULL,
    key         text NOT NULL,
    layers      smallint[] NOT NULL,
    hash        bytea NOT NULL,
    element     bytea NOT NULL,
    updated_seq bigint NOT NULL,
    PRIMARY KEY (kind, key)
);
CREATE INDEX topology_elements_layers ON topology_elements USING gin (layers);

-- Every change, in order. A delete is a tombstone that keeps the removed
-- element, so a consumer can tell what disappeared.
CREATE TABLE topology_changes (
    sequence    bigint PRIMARY KEY,
    op          smallint NOT NULL,
    kind        text NOT NULL,
    key         text NOT NULL,
    layers      smallint[] NOT NULL,
    element     bytea NOT NULL,
    observed_at timestamptz,
    recorded_at timestamptz NOT NULL,
    source      text NOT NULL
);
CREATE INDEX topology_changes_recorded ON topology_changes (recorded_at);

-- Operator-assigned attribute values, keyed by element key and independent of
-- whether the element exists yet. A collector re-advertisement never touches
-- this table, and setting a value never touches collector fields.
CREATE TABLE operator_attribute_values (
    element_key text NOT NULL,
    attribute   text NOT NULL,
    value       bytea NOT NULL,
    PRIMARY KEY (element_key, attribute)
);
