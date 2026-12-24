# DDTE API (v1alpha1 draft)

Protobuf definitions for DDTE. Draft for review; not yet compiled or linted (WP1 in the v0.1 brief).

| Package | File | Surface |
| --- | --- | --- |
| `ddte.common.v1alpha1` | `proto/ddte/common/v1alpha1/common.proto` | Shared types: destinations, capabilities, instructions, factored form, results, errors, attributes |
| `ddte.endpoint.v1alpha1` | `proto/ddte/endpoint/v1alpha1/endpoint.proto` | Endpoint API: session stream plus unary forms |
| `ddte.topology.v1alpha1` | `proto/ddte/topology/v1alpha1/topology.proto` | Internal: normalized topology model, snapshots, change stream |
| `ddte.operator.v1alpha1` | `proto/ddte/operator/v1alpha1/operator.proto` | Operator API subset: attribute registry |
| `ddte.registry.v1alpha1` | `proto/ddte/registry/v1alpha1/{bandwidth,group,template,policy,views}.proto` | `ddte-registry`: bandwidth registry, group registry, intent templates and the color map, basic policy distribution, operator views |
| `ddte.agentinternal.v1alpha1` | `proto/ddte/agentinternal/v1alpha1/relay.proto` | Internal: TE agent to TE agent (association relay) |

## Build

```
buf lint
buf breaking --against '../.git#branch=main,subdir=api'
buf generate
```

Run these from `api/`, or through the root Makefile. Generated Go code goes to `gen/go/` under the module `github.com/segmentrouting/ddte/api` and is committed.

## Compatibility

`v1alpha1` packages may change incompatibly; note every breaking change in `CHANGELOG.md`. The first stable package will be `v1`.
