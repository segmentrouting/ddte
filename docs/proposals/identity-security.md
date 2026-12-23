# Proposal: Identity and security

Status: scope only. Roadmap sub-project 12; target release: v1.1. `docs/roadmap.md` tracks it; this file is its writeup.

## Scope

Production identity for v1.1, for the platform and for DDTE's mTLS: DDTE alone uses mTLS identities and the basic policy file in `ddte-registry` (sub-project 20); this sub-project adds the platform's identity-provider plugins, tenants and security groups beyond them: mTLS between components with SPIFFE identities, OIDC for the operator API, the Envoy API gateway configuration, and tests that prove tenant isolation.

## Depends on

WP5.

## Acceptance criteria

Components refuse plaintext and unauthenticated connections outside dev mode; tenant comes only from the caller's identity; isolation tests show one tenant cannot see or affect another's paths, leases or attributes; credentials and certificates never appear in logs; the gateway configuration is committed and tested.
