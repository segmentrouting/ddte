# Proposal: topology recovery without full replay

Status: scope only. Roadmap sub-project 17; target release: v1.0, the first v1.0 item. `docs/roadmap.md` tracks it; this file is its writeup. It was exit item 7 of the v0.1 checklist.

## Scope

On every start the topology service replays the GoBMP stream from its first message, so the stream must keep every message, and a stored element that the replay no longer produces is never removed (`docs/handoffs/wp3c-service.md`). The v0.1 live lab test showed the cost: GoBMP creates its stream with a maximum message age of 15 minutes, so a platform restart after that window loses the topology until the routers resend it, for example by restarting the BMP session (`docs/handoffs/v0.1.md`).

The work gives each topology source a resync that removes what the source no longer holds, and bounds how much of the stream the platform must keep:

- GoBMP: a BMP session restart is the resync point.
- Service Layer feed: its Start and End markers delimit the resync, with mark and sweep per source.
- Adapter state is stored, so stream retention can be bounded and a restart does not start from the first message.
- The silent-stream case: a router-side event can leave the Service Layer stream open and silent while the topology it described is gone, so the adapter has no Start to mark and sweep on. The open question is in `docs/open-questions.md`.

## Depends on

WP3 (the topology service and its store). The Service Layer part depends on sub-project 1a. The shared source tracking with mark and sweep is also step 1 of `topology-feeds.md`.

## Acceptance criteria

Each source supports a resync with mark and sweep (the Service Layer feed's Start and End markers, a BMP session restart for GoBMP). Adapter state is stored, so stream retention can be bounded. A test shows that an element removed at the source disappears from the store after a resync.
