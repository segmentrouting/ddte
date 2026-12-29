# DDTE design: Intent templates and their CEL environment

Part of the project's design. The [overview](../hld.md) sets the goals, principles, phasing and architecture this document works within, and lists the other component designs. It covers DDTE ([DDTE HLD](../ddte-hld.md)).

An intent template is DDTE's name for a TE intent, a term from the DDTE draft: a named, operator-defined set of constraints the TE agent applies when it computes a path, such as which routers and links it may use and what it should minimise. A router headend asks for a template by SR Policy color, through the color map; a host or other endpoint names it. `ddte-registry` holds the templates and the color map ([ddte-registry](registry.md)).

Intent templates are written in [CEL](https://github.com/google/cel-go). The environment is built from the built-in fields below and, when the platform is deployed, the operator attributes registered in its attribute registry (`pkg/constraints`). An expression that names an unknown attribute, or uses one with the wrong type, is refused when the intent template is created; with no platform, an expression that names any operator attribute is refused. This page is the reference for what an expression can see and what happens when data is missing.

## Where an expression is used

| Intent template field | Sees | Must return | Effect |
| --- | --- | --- | --- |
| `node_filter` | `node` | `bool` | A router for which it is false is removed from the topology, with its links. The request's source and destination are never removed. |
| `link_filter` | `link` | `bool` | A link for which it is false is removed. |
| `cost` | `link` | `int`, `uint` or `double` | The link's cost. Empty means the metric of the algorithm. A double is rounded to the nearest integer. A negative, infinite or NaN result removes the link. |

`flex_algo` selects the algorithm whose topology the path is computed in (0 is the default). An intent template with a `flex_algo` cannot also set `cost`: a Flex-Algo's metric is fixed by its definition, and the routers forward by it. `waypoint_node_keys` are routers the path must pass through, in order. Avoiding a router is a `node_filter`.

An intent template with no filters, no cost and no waypoints is natural routing: the encoder returns one uN, and the routers choose among their equal-cost paths.

## Variables and fields

`node` and `link` are the topology's `Node` and `Link`, with these fields. A field marked *optional* may be unreported.

**`node`**: `key` string, `name` string, `asn` uint, `igp_router_id` string, `srv6_capable` bool, `max_sid_depth` uint (optional), `sr_algorithms` list<uint>.

**`link`**: `key`, `local_node_key`, `remote_node_key` string; `igp_metric` uint; `te_metric`, `delay_us`, `delay_min_us`, `delay_max_us`, `delay_variation_us` uint (optional); `max_bandwidth_bps`, `reservable_bandwidth_bps` uint (optional); `srlgs` list<uint>; `admin_group` uint (optional).

**`node.attributes.<name>`** and **`link.attributes.<name>`**: the operator-registered attributes that apply to that element kind. Types: `string`, `int`, `double`, `bool`, and `list<string>` (for example the countries a link traverses). Only attributes registered for nodes appear on `node`, and likewise for links.

## Missing and stale data

A missing measurement is absent, never zero. CEL itself reads an unset field as zero, so the engine adds these rules:

1. A value is **stale** when its provenance has a TTL and `collected_at + ttl` is not after the evaluation time. A value with a TTL but no `collected_at` cannot be shown to be fresh, so it is stale. A value with no TTL never expires. The clock is injected, so evaluation is deterministic.
2. A missing or stale attribute is **absent**, and so is an optional built-in field the collector did not report (`link.delay_us` with no delay).
3. **Fail-closed attributes** (compliance, such as sovereignty): an element that lacks the attribute is excluded if the expression mentions it at all, even under `has()`. `!has(link.attributes.countries) || ...` therefore cannot let an unlabelled link through.
4. **Fail-open attributes** (optimisation, such as carbon): `has()` works as written. An expression that reads an absent value without `has()` excludes the element. Intent template creation warns about that case.
5. An absent optional built-in field read without `has()` excludes the element (or removes the link, in a `cost`). Guard it with `has()` to give it a default: `has(link.delay_us) ? link.delay_us : 1000u`.
6. An expression that fails to evaluate (division by zero, for example) excludes the element and is counted.

The engine counts exclusions for absent data and evaluation errors, so an operator can see an intent template removing links because of missing data.

A list attribute that is empty is a value, but CEL's `has()` reports an empty list as not set. Use `.size()` if the difference matters.

## Examples

| Intent | Expression |
| --- | --- |
| Keep links whose every country is allowed (fail closed) | `link.attributes.countries.all(c, c in ["POL", "UKR", "ROM", "FRA"])` |
| Keep links that avoid a country | `!link.attributes.countries.exists(c, c == "BEL")` |
| Avoid a router | `node_filter: !(node.name in ["xrd03"])` |
| Minimise delay | `cost: link.delay_us` (links with no delay are removed) |
| Minimise delay, default 1 ms for unmeasured links | `cost: has(link.delay_us) ? link.delay_us : 1000u` |
| Prefer low carbon, unlabelled links allowed | `link_filter: !has(link.attributes.carbon) \|\| link.attributes.carbon < 100.0` |
| Only links with spare capacity | `link_filter: has(link.reservable_bandwidth_bps) && link.reservable_bandwidth_bps > 1000000000u` |
| A node attribute | `node_filter: node.attributes.secure` |

## Not in the environment

Operator attributes on BGP nodes, peering links and prefixes can be registered, but path computation runs over the IGP topology, so only `node` and `link` are available. Time of day, the requesting tenant and the requested bandwidth are not variables; if an intent template needs them they will be added here.
