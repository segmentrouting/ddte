# Open questions

Implementation questions the HLD and briefs do not answer, waiting for the maintainer. Add one row per question in the PR that raises it, with the options considered. When the maintainer decides, the row moves to `docs/decisions.md` with the decision.

Design questions, whose answers would change the design, are listed in the Open questions section of the component design in `docs/design/` they belong to, or of the HLD for questions that cross components. If an implementation question depends on one, link to it rather than repeating it here.

| Date | Work package | Question | Options considered | Decision |
| --- | --- | --- | --- | --- |
| 2026-12-21 | WP3b | Where does the Service Layer adapter get the domain ID? `InstanceId` is 0 in every entry of the lab capture. | A collector or adapter setting, default 0; derive it from the stream. | |
| 2026-12-21 | WP3b | How is the GoBMP-versus-Service-Layer parity test made meaningful? `srv6-labs-22` and the Service Layer capture `capture-2026-12-22.jsonl` were taken within two hours and match on every node, link, prefix and SID (`lab/tools/slapicompare/compare.py`); the open part is which fields the automated test compares, since interface IDs and measured delays change between sessions. | Compare keys exactly and a fixed list of stable fields, using the same-session pair as the baseline. | |
| 2026-12-21 | WP3b | How does the adapter detect a stale topology if a router-side event leaves the stream open and silent? A BGP restart on the router produced no message; a restart of the process serving the API was not tried. | A maximum age for an element not refreshed; periodic resubscribe; rely on the BMP session for the same data in v1.0. | |
| 2026-12-21 | WP3b | Do the Level 2 point-to-point subnet prefixes, the Level 2 `/32`, `/128` and `/48` entries and the 8 Level 1 locator SIDs, which `srv6-labs-22` now contains, belong in the model? | Carry them like other prefixes and SIDs (path computation already ignores point-to-point subnets by `PrefixClass`); filter them at the adapter. | |
| 2026-12-23 | Deploy | When does goBMP's NATS client use mutual TLS, so the plain-client option can be removed? | Ask goBMP's maintainer to add TLS options to its NATS client; front it with a proxy that adds them. | |
