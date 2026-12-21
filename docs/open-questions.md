# Open questions

Implementation questions the HLD and briefs do not answer, waiting for the maintainer. Add one row per question in the PR that raises it, with the options considered. When the maintainer decides, the row moves to `docs/decisions.md` with the decision.

Design questions, whose answers would change the design, are listed in the Open questions section of the component design in `docs/design/` they belong to, or of the HLD for questions that cross components. If an implementation question depends on one, link to it rather than repeating it here.

| Date | Work package | Question | Options considered | Decision |
| --- | --- | --- | --- | --- |
| 2026-12-21 | WP3b | Where does the Service Layer adapter get the domain ID? `InstanceId` is 0 in every entry of the lab capture. | A collector or adapter setting, default 0; derive it from the stream. | |
| 2026-12-21 | WP3b | How is the GoBMP-versus-Service-Layer parity test made meaningful? The recording and the capture are ten months apart, so interface IDs, SIDs, measured delays and labels differ, and the capture has 156 more prefixes and 8 more SIDs. | Capture both feeds from the same router in the same session; compare keys exactly and a fixed list of stable fields on the existing recording. | |
| 2026-12-21 | WP3b | How does the adapter detect a stale topology if a router-side event leaves the stream open and silent? A BGP restart on the router produced no message; a restart of the process serving the API was not tried. | A maximum age for an element not refreshed; periodic resubscribe; rely on the BMP session for the same data in v1.0. | |
| 2026-12-21 | WP3b | Do the Level 2 point-to-point subnet prefixes, the Level 2 `/32`, `/128` and `/48` entries and the 8 Level 1 locator SIDs that appear only in the capture belong in the model? | Carry them like other prefixes and SIDs (path computation already ignores point-to-point subnets by `PrefixClass`); filter them at the adapter. | |
