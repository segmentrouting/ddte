# Contributing to DDTE

Thank you for helping. DDTE is an open-source SRv6 SDN control system; the [README](README.md) describes it and the [high-level design](docs/hld.md) explains how the pieces fit. This page covers how to propose and land a change.

## Before you start

- Read [AGENTS.md](AGENTS.md). Its rules apply to every contributor, human or not: licensing, security, architecture, code conventions, and where questions and decisions are recorded.
- For anything beyond a small fix, open an issue first and agree the approach. Larger changes start from a short design proposal in `docs/proposals/`.
- If the HLD, the brief and the protos disagree, or a requirement is ambiguous, ask in the issue. Do not guess product behavior.
- Do not include confidential or third-party proprietary material in an issue, a comment or a change. The same goes for credentials, private keys and customer data, test data included.

## Set up

You need Go (the version in `go.mod`), `make`, and for the API `buf`. Docker is needed for the Compose quickstart and containerlab for `make e2e`.

```
make tools      # pinned buf and golangci-lint into ./bin
make build
make test       # no network, no external services
make lint
```

The [quickstart](docs/quickstart.md) runs the whole stack on one machine.

## Make a change

- **One logical change per pull request**, small enough to review in one sitting.
- **API changes first.** A change under `api/` is its own pull request and lands, reviewed, before code that uses it. It must pass `buf lint` and `buf breaking`.
- **Tests ship with the change.** Tests are deterministic (no wall-clock sleeps, no unseeded randomness), table-driven where it fits, and `make test` needs no network. Bug fixes come with a test that fails without the fix.
- **Run `make lint test` before you push.** Code is `gofmt`, `goimports` and `golangci-lint` clean.
- **Every source file** starts with `// SPDX-License-Identifier: Apache-2.0` and `// Copyright 2026 The DDTE Authors` (or the equivalent comment for shell and YAML). `make test` checks this.
- **Dependencies:** allowed licenses are Apache-2.0, MIT, BSD-2-Clause, BSD-3-Clause, ISC and MPL-2.0. Ask before adding anything else, and before adding a new major dependency.

## Commits and pull requests

- Commit subject in the imperative, under 72 characters, then a body that explains why.
- Describe in the pull request what changed, how you tested it, and any open questions.
- Add the changelog entry for anything users or API consumers will notice (`CHANGELOG.md`, `api/CHANGELOG.md`).

## Sign your commits (DCO)

DDTE uses the [Developer Certificate of Origin](https://developercertificate.org/) instead of a contributor license agreement. By signing off you certify that you wrote the change or have the right to submit it under the project's Apache-2.0 license. Add a `Signed-off-by` line to every commit with:

```
git commit -s
```

The line reads `Signed-off-by: Your Name <you@example.com>` and must match the commit's author. To add it to commits you already made: `git rebase --signoff main`, then force-push your branch.

A CI check, `dco (signed-off-by)` (`.github/workflows/dco.yml`), fails a pull request if any of its commits lacks a `Signed-off-by` line naming that commit's author. Merge commits are skipped, and so are pull requests opened by Dependabot. A line quoted in the middle of a message does not count: it must be in the trailer block at the end. To run the same check before you push:

```
.github/scripts/check-dco.sh main HEAD
```

## Using AI coding tools

You may use them. You remain the author: read and understand what you submit, make sure it meets the rules above, and sign off the commits yourself. A tool or another person never adds your sign-off on its own. You may tell a tool to add it, after you have reviewed the change; the sign-off is still your certification, and the commit's author must be you.

## Reporting security problems

Do not open a public issue. Follow [SECURITY.md](SECURITY.md).

## Conduct

Everyone taking part follows the [Code of Conduct](CODE_OF_CONDUCT.md).
