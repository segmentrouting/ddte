# lab

Datasets, the dataset generator, containerlab topologies and the end-to-end tests.

| Path | Contents | Work package |
| --- | --- | --- |
| `datasets/` | Recorded and generated BGP-LS datasets, for example `srv6-labs-22/` | WP2 |
| `preflight.sh` | Checks that this machine can run the lab | WP0 |
| `e2e/` | The minimal lab: containerlab topology, params, node image, generated node scripts (`nodes/`), shared constants and checks | WP8 |
| `labgen/`, `tools/genlab/` | Generate each lab node's setup script from the topology, params and dataset plan | WP8 |

## What the lab needs

The lab's transit nodes forward uSID, so the machine needs:

- A Linux kernel 6.6 or later with `CONFIG_IPV6_SEG6_LWTUNNEL`. Per the maintainer, End with NEXT-C-SID arrived in 6.1 and End.X with NEXT-C-SID in 6.6.
- An iproute2 that supports `flavors next-csid`, in the host and in the lab node images.
- Docker, and containerlab (the e2e workflow installs a pinned version; it is not needed for the preflight). The pinned version is **0.83.0**; see "Containerlab version" below.
- Root, or passwordless `sudo`.

## The preflight decides

```sh
lab/preflight.sh      # or: make e2e
```

It installs one End and one End.X `next-csid` route in a throwaway network namespace and stops with a clear message if the tool or the kernel refuses. Exit status 0 means the machine can run the lab, 1 means it cannot, 2 means the check could not run (not Linux, no root, missing tools). `make e2e` and the e2e CI job run it first. The versions above are guidance; if the preflight and this page disagree, the preflight is right.

## Where it runs

| Where | What runs | Notes |
| --- | --- | --- |
| Any machine, including macOS | `make test`, `make lint` | Pure Go and buf. No Docker, no root. |
| GitHub-hosted `ubuntu-24.04` | The e2e job: the preflight, then the five-router lab and its traffic test (`make e2e-lab`) | Runs on pull requests that touch `cmd/`, `internal/`, `pkg/`, `api/` or `lab/`, and on `main`. |
| A Linux machine | `make e2e`, `make e2e-lab` | Natively, given the kernel above. The lab test also needs containerlab, Docker, a Postgres and a NATS (see `lab/e2e/README.md`). |
| macOS | `make e2e` inside a Linux VM | See below. |
| The maintainer's Ubuntu VM | The XRd nightly | A self-hosted runner. It never runs pull-request code. XRd images need a Cisco account and are not redistributable. |

### macOS

**Docker Desktop cannot run the lab.** Its Linux VM kernel was built without `CONFIG_IPV6_SEG6_LWTUNNEL`: on Docker Desktop with kernel 7.0.14 (linuxkit) the preflight fails with `lwt encapsulation type not supported`, so a newer kernel number does not help.

Use a Linux VM instead, and let the preflight confirm it:

1. **OrbStack**, if the preflight passes on its kernel.
2. **Lima with an Ubuntu 24.04 VM** as the fallback, which has a known kernel. Ubuntu 24.04 ships iproute2 6.1, which may be too old for `flavors next-csid`; the preflight will say so, and the fix is a newer iproute2 in the VM.

Neither has been tried yet. Replace this paragraph with the working steps once one has.

## Containerlab version

The e2e workflow (`.github/workflows/e2e.yml`) installs containerlab **0.83.0**, the linux amd64 release tarball, and checks its SHA-256 (`1ee43b8f…08cfe2c`, from the release's `checksums.txt`) before unpacking it. To upgrade, change the version and the checksum in the workflow and the version here, in one change. On your own machine, install the same version (a different one may behave differently from CI). The XRd nightly does not install containerlab; it uses whatever is on the self-hosted runner, which should be the same version.

## The minimal lab (`e2e/`)

Five Linux routers, two hosts. host-a reaches host-b either through r2 (IGP best, cost 20, 10 ms) or through r3 and r4 (cost 30, 1.5 ms). Algorithm 128 minimizes delay.

Everything is generated from `e2e/topology.yaml` and `e2e/params.yaml`; regenerate after changing either:

```sh
go run ./lab/tools/gendataset -topology lab/e2e/topology.yaml -params lab/e2e/params.yaml -out lab/datasets/srv6-labs-5-node
go run ./lab/tools/genlab -topology lab/e2e/topology.yaml -params lab/e2e/params.yaml -out lab/e2e/nodes
```

Tests fail if the committed files differ from the generator's output. Each node runs its script at start (`exec: sh /setup.sh`).
