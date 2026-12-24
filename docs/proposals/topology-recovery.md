# Proposal: topology recovery for the platform's central BMP feed

Status: built (the platform creates the stream; the sweep after a BMP peer-down); open question on the stream's 7 day age in `docs/open-questions.md`. Roadmap sub-project 17; target release: v1.0, the first v1.0 item. `docs/roadmap.md` tracks it; this file is its writeup.

## Scope

The platform's central topology feed is BMP through GoBMP into NATS JetStream. On every start the topology service replays the `goBMP` stream from its first message, and a stored element that the replay no longer produces is never removed (`docs/handoffs/wp3c-service.md`). The v0.1 live lab test and a check of GoBMP's source show why that fails against a real GoBMP: GoBMP creates the stream with interest-based retention and a 15-minute maximum age, so messages published while no consumer exists are discarded, read messages are deleted, and a restarted platform has nothing to replay (`docs/handoffs/v0.1.md`).

The work has two parts, both in the platform:

- **The platform creates the stream.** The platform creates the `goBMP` stream, with limits-based retention and a maximum age of days rather than minutes, before GoBMP does. GoBMP creates the stream only when it does not exist and otherwise merges its subjects and leaves the retention alone, so the platform's settings stand. A restarted platform replays the stream from its first message, as the topology service already does. This was tested against a local NATS server. The compose stack and the Helm chart create the stream at start-up, and the platform creates or corrects it when it starts.
- **Sweep after a BMP peer-down.** GoBMP publishes a peer-state message when a BMP session ends and does not withdraw the routes the peer had sent, and BMP has no end-of-RIB marker. After a peer-down, the elements that peer's source sent are marked; when the peer returns, those it does not re-send within a configurable window are removed, using the shared source tracking with mark and sweep and hold-down of `topology-feeds.md`. This also settles the silent-stream question in `docs/open-questions.md` for the BMP feed.

There is no Kafka and no stored adapter state for now. If replay from the first message becomes too slow, a stored adapter state and a durable consumer can follow. This sub-project does not touch TE agent feeds; the Service Layer feed's Start and End markers are sub-project 1a.

## Depends on

The topology service and its store (WP3) and the shared source tracking with mark and sweep (step 1 of `topology-feeds.md`). GoBMP's NATS connection is sub-project 23.

## Acceptance criteria

A platform restarted more than 15 minutes after its last message rebuilds the same topology from the stream. With GoBMP creating its stream after the platform, the stream keeps the platform's retention. After a BMP peer-down and return in which a link is no longer advertised, the link disappears from the store, and no other element of that peer is removed. A test shows an element removed at the source disappears after the sweep window.
