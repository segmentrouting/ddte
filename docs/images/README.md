# DDTE diagrams

Diagrams in DDTE's documents are hand-written SVG files in this directory, built from one kit so they look like one set. SVG renders on GitHub, scales without blurring, and diffs as text in pull requests.

| File | What it shows |
| --- | --- |
| `ddte-diagram-kit.svg` | The kit: palette, components and flows, with the class name for each |
| `ddte-architecture.svg` | The architecture overview: DDTE (TE agents and `ddte-registry`) and the optional platform (HLD, Architecture overview) |
| `ddte-data-collection.svg` | TE agent feeds and the platform's central collection (Topology and data collection design) |

## Making a new diagram

1. Copy `ddte-data-collection.svg`, which already carries the kit's `<style>` and `<defs>` blocks, or copy those two blocks from `ddte-diagram-kit.svg` into a new file.
2. Copy shapes from the kit and change their positions and text. Use the classes; do not add colors inline.
3. Draw in this order: background, boundaries, components, flows, then flow labels and group labels, then the legend. Labels drawn after lines get a halo that covers the line under them.
4. Add a legend for the flow types the diagram uses, and only those.
5. Check it renders: `rsvg-convert -w 1600 file.svg -o /tmp/check.png`, then open the PNG. Every label should be readable, and no line should cross a label without its halo.
6. Embed it with a relative link and alternative text: `![DDTE data collection: TE agent feeds and the platform's central collection](./images/ddte-data-collection.svg)`.

## Conventions

**Canvas.** 1280 px wide; height as needed (about 800 to 900). Title at the top left (22 px, bold, navy), a one-line subtitle under it (13 px, slate grey). Font: Helvetica Neue, Helvetica, Arial, sans-serif.

**Palette.** Ten colors and their roles:

| Color | Hex | Used for |
| --- | --- | --- |
| Navy | `#0D2040` | App agents, titles, topology flows to the platform |
| Blue | `#0173A6` | Platform services, platform-to-agent flows |
| Mid blue | `#4B82DA` | Topology collectors, API request flows |
| Cyan | `#06B6F0` | Topology flows straight to agents, telemetry collector outlines |
| Teal | `#0B5C8B` | Data stores, southbound programming, emphasized labels |
| Slate | `#3D4656` | The bus, body text |
| Slate grey | `#65748B` | Route reflectors and PCEs, router outlines, flows inside a boundary |
| Grey | `#8A94A2` | Telemetry flows, network links, outside-DDTE outlines |
| Mist | `#DBE5F6` | The network (cloud), with a `#A5C1ED` outline |
| Ice | `#F0FAFE` | Boundaries such as the platform cluster or a site |

Supporting tints: `#93E4FE` (telemetry collector fill), `#0088B4` (store top), `#A9B2C3` (router fill), `#DCF6FD` (sub-labels on dark fills), `#D4D9E1` (legend outline).

**Components.** One shape per kind of thing:

| Kind | Shape | Class |
| --- | --- | --- |
| Boundary (cluster, site, domain) | Rounded rectangle, radius 14, label top left | `.boundary` |
| Platform service | Rounded rectangle, radius 8, white label, optional sub-label | `.service` |
| API gateway | Rounded rectangle, pale cyan with a blue outline, navy label | `.gateway` |
| App agent | Rounded rectangle, radius 8, white label, mode as sub-label | `.agent` |
| Topology collector | Pill, white label | `.collector-topo` |
| Telemetry collector | Pill, navy label | `.collector-tele` |
| Bus | Wide bar, radius 6 | `.bus` |
| Data store | Cylinder | `.store-body`, `.store-top` |
| Router | Small circle; highlight one with `.router-hl` | `.router`, `.net-link` |
| Route reflector or PCE | Larger circle with its role | `.rr` |
| Network | Cloud: overlapping circles drawn twice, outlines first (`.cloud-edge`), fills on top (`.cloud-fill`) | `.cloud-edge`, `.cloud-fill` |
| Endpoint | White rounded rectangle, slate outline | `.endpoint` |
| Outside DDTE (operator, GUI, external system) | White rounded rectangle, dashed outline | `.external` |

**Flows.** The line style says what kind of flow it is; the label says what it carries.

| Flow | Style | Class and marker |
| --- | --- | --- |
| Topology to the platform | Navy, solid | `.e-central`, `#a-central` |
| Topology straight to an agent | Cyan, solid, heavier | `.e-direct`, `#a-direct` |
| Platform to agent (snapshots, changes, attributes) | Blue, solid | `.e-platform`, `#a-platform` |
| Telemetry | Grey, dashed | `.e-telemetry`, `#a-telemetry` |
| Inside a boundary | Slate grey, thin | `.e-internal`, `#a-internal` |
| Endpoint or operator API | Mid blue, arrows at both ends | `.e-request`, `#a-request` |
| Southbound programming | Teal, dash-dot | `.e-southbound`, `#a-southbound` |

Arrows point the way data flows. Labels are short and name what flows (`BMP`, `snapshot + changes`), in `.edge-label`; use `.edge-label-strong` for at most one point the diagram is about.

**Words.** Labels follow the HLD's names for components (Topology service, TE agent, NATS JetStream). Diagrams in this repository never show or name a vendor product's internal architecture; vendor interfaces appear only as the public protocols and APIs DDTE uses.
