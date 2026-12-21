# Security policy

## Reporting a vulnerability

Please report suspected vulnerabilities privately, not in a public issue or pull request.

Use the repository's **Security** tab and choose **Report a vulnerability** (GitHub private vulnerability reporting). Include what you found, how to reproduce it, the version or commit, and the impact as you understand it.

The maintainers will acknowledge the report, keep you informed while they investigate, and credit you in the fix if you wish.

## Supported versions

DDTE is pre-release. Only the latest `main` is supported; there are no released versions yet.

## Scope and expectations

- **Dev mode is not a production configuration.** It authenticates with static tokens, binds to loopback unless told otherwise, and logs a warning at startup. A finding that depends on running dev mode on an exposed interface is a configuration problem, though a way to make dev mode unsafe by default is in scope.
- **In scope:** the Go components in this repository, their API definitions, container images and Helm chart in `deploy/`, and the build and CI workflows.
- **Out of scope:** third-party software DDTE depends on or talks to (report it to its own project), and the lab datasets, which are recordings of a lab network.
- Please do not test against systems you do not own, and do not include credentials or other people's data in a report.
