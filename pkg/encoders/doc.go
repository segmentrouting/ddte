// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Package encoders turns an abstract path into what an endpoint programs. The
// SRv6 uSID encoder applies the encoding rules of the v0.1 brief: the fewest
// SIDs that make the routers follow the path, uN where the routers'
// own shortest paths reproduce it and uA only where they cannot, packed into
// F3216 carriers. It never truncates a path to fit an endpoint: if the
// endpoint cannot hold the encoding it returns a CapabilityError.
package encoders
