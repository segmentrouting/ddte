# DDTE API (v1alpha1 draft)

Protobuf definitions for DDTE. Draft for review; not yet compiled or linted (WP1 in the v0.1 brief).

| Package | File | Surface |
| --- | --- | --- |
| `ddte.common.v1alpha1` | `proto/ddte/common/v1alpha1/common.proto` | Shared types: destinations, capabilities, instructions, factored form, results, errors, attributes |
| `ddte.endpoint.v1alpha1` | `proto/ddte/endpoint/v1alpha1/endpoint.proto` | Endpoint API: session stream plus unary forms |
| `ddte.topology.v1alpha1` | `proto/ddte/topology/v1alpha1/topology.proto` | Internal: normalized topology model, snapshots, change stream |
| `ddte.operator.v1alpha1` | `proto/ddte/operator/v1alpha1/operator.proto` | Operator API subset: attribute registry, constraint profiles |

## Build

```
buf lint
buf breaking --against '../.git#branch=main,subdir=api'
buf generate
```

Run these from `api/`, or through the root Makefile. Generated Go code goes to `gen/go/` under the module `github.com/segmentrouting/ddte/api` and is committed.

## Compatibility

`v1alpha1` packages may change incompatibly; note every breaking change in `CHANGELOG.md`. The first stable package will be `v1`.
