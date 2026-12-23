# SRv6 traffic accounting on IOS XR: notes for the demand work

Status: findings and open questions about IOS XR, the starting point for the v1.0 telemetry design (`docs/proposals/telemetry-measured-attributes.md`, roadmap sub-project 4). Ideas, not code.

## The source

IOS XR exposes per-locator forwarding counters in the operational model `Cisco-IOS-XR-fib-common-oper`, under `cef-accounting`:

```
cef-accounting/vrfs/vrf[vrf-name]/afis/afi[afi-type=ipv6]/pfx/srv6locs/srv6loc
```

Each `srv6loc` entry is one SRv6 locator in the router's forwarding table (for example a /48 such as `fccc:cc00:1::/48`), with:

| Field | Meaning |
| --- | --- |
| `ipv6-prefix`, `ipv6-prefix-length` | The locator |
| `accounting-information[]` | One entry per forwarding path: `path-index`, `outgoing-interface`, `nexthop-addr`, `number-of-tx-packets`, `number-of-tx-bytes` |
| `total-number-of-packets-switched`, `total-number-of-bytes-switched` | Totals across the paths |

An abridged example, with illustrative values:

```json
{
  "ipv6-prefix": "fccc:cc00:1::",
  "ipv6-prefix-length": 48,
  "accounting-information": [
    { "path-index": 0, "outgoing-interface": "Bundle-Ether1201", "nexthop-addr": "fe80::2/128",
      "number-of-tx-packets": "1500000", "number-of-tx-bytes": "378000000" },
    { "path-index": 1, "outgoing-interface": "TenGigE0/0/0/22", "nexthop-addr": "fe80::2/128",
      "number-of-tx-packets": "1000000", "number-of-tx-bytes": "252000000" }
  ],
  "total-number-of-packets-switched": "2500000",
  "total-number-of-bytes-switched": "630000000"
}
```

## What it measures

Every router counts the traffic it forwards toward each locator, per outgoing interface. Taken across all routers, that is **per-destination link load**: how much of each link's traffic is heading to each node's locator. That alone is useful to WAN TE: it shows which destinations make a link busy, which is what a utilization-aware or reservation-aware path change needs to know.

## From link loads to a demand matrix

A demand matrix (traffic from each ingress node to each egress locator) follows from flow conservation, if every router in the domain reports these counters. This is the method of the Deterministic Demand Matrix (DDM) draft, [draft-williams-srv6ops-srv6-ddm](https://datatracker.ietf.org/doc/draft-williams-srv6ops-srv6-ddm/), which also subtracts SR Policy traffic using per-segment-list headend counters, reads counters periodically (for example with YANG-Push), and uses intervals of a few minutes:

- Traffic toward locator L that **leaves** router R is R's total for L.
- Traffic toward L that **enters** R is the sum, over R's neighbors N, of N's counter for L on its interface toward R.
- What R **originates** toward L, its demand, is leaves minus enters. At L's own node, enters minus zero is the traffic delivered.

So the counters already present on every router give the matrix without separate ingress accounting, subject to the caveats below.

## Caveats to design for

- **Counters are cumulative.** Rates come from differences between samples. Counters reset on reboot or line-card restart; the normalizer must detect resets.
- **Sampling must line up.** Flow conservation compares counters from different routers, so samples must be timestamped and aligned (same interval, rates over the same window). Misaligned samples show up as small negative or spurious demands; clamp and smooth.
- **Interfaces must map to links.** `outgoing-interface` and `nexthop-addr` (link-local) have to be matched to topology links. BGP-LS link descriptors carry interface addresses and link IDs, not names; the mapping may need the interface's IPv6 address or ifIndex from telemetry.
- **Locators are per algorithm.** A node has one locator per Flex-Algo block, so demand is per node and per algorithm; summing across algorithms gives per-node demand.
- **Format details.** Counters arrive as strings (64-bit integers in JSON); the example shows leading spaces in prefix strings, which the normalizer should trim.
- **Only locators.** These counters are per locator, not per uSID function, so traffic toward a uA or a service SID counts under its node's locator.

## How it fits DDTE

- **Collection:** Telegraf or gnmic subscribes to the path in sample mode (interval to be decided, for example 30 seconds) and publishes to NATS; this is central collection, like other telemetry.
- **Normalization:** a small normalizer computes rates, maps interfaces to links, and writes per-locator per-link rates to VictoriaMetrics, plus a derived demand matrix per interval.
- **Use:** per-destination link load informs utilization-aware path choice and reservation calibration in v1.0; the demand matrix feeds auto-bandwidth and tactical optimization in v2.

## Open questions for SR Eng

1. Which IOS XR release and configuration enable SRv6 locator accounting, and does it cost forwarding performance?
2. Is there a per-uSID-function view, or only per locator?
3. Can the path be streamed with gNMI on change or only sampled, and at what minimum interval?
4. Does IOS XR expose the per-segment-list headend counters (the DDM draft's POL.SL.INT.E) and support YANG-Push for these paths, as the draft expects?
5. How do the counters behave on bundle members and across line-card restarts?
