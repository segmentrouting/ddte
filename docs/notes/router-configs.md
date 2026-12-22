# Router configurations

What the lab routers need for DDTE's topology feeds. Each section names the release it was written against. Configuration the lab does not use is not listed.

## IOS XR 25.4.1: Service Layer BGP-LS topology stream

The Service Layer API's `SLBgplsTopo.SLBgplsTopoNotifStream` is how `ddte-collector-slapi` reads BGP-LS topology from a router. In the srv6-labs lab the router is the route reflector xrd25. Two pieces of configuration are needed.

### 1. A gRPC server that offers the SLAPI service

On 25.4.1, `grpc service-layer` alone opened no listener. A separate named server with `services SLAPI` does:

```
grpc
 server my-slapi
  port 57777
  services SLAPI
  ssl-profile-id system_default_profile
 !
!
```

- The name `my-slapi` and port 57777 are lab choices. A named gNMI server on the same router is left as it was.
- The listener speaks TLS. With `system_default_profile` the router presents its own self-signed certificate, so the collector runs with `-sl-tls-skip-verify` (encrypted, not verified; it logs a warning).
- Whether this release allows plaintext on a named server was not tested. The collector's `-sl-insecure` is for that case.

### 2. `lslib-server`

A separate top-level line, outside the `grpc` block, enables the link-state export for the Service Layer API. In the lab's configuration it sits near the end, between `lldp` and the `ssh server` lines:

```
lldp
!
lslib-server
!
ssh server rate-limit 600
ssh server session-limit 100
ssh server v2
ssh server vrf default
ssh server netconf vrf default
```

It takes no options in the lab.

### Credentials

The API takes the router login in call metadata: `username` and `password`, the same account used for SSH or the XR CLI. The collector reads them only from `DDTE_SLAPI_USERNAME` and `DDTE_SLAPI_PASSWORD`, refuses to send them over plaintext off loopback, and never logs them.

### Checking it

From the machine that runs the collector, the port is reachable:

```
nc -vz -w3 <router address> 57777
```

and the stream answers, with the vendored proto:

```
grpcurl -insecure \
  -H 'username: <user>' -H 'password: <password>' \
  -import-path third_party/cisco-service-layer/proto \
  -proto sl_bgpls_topology.proto \
  -d '{}' <router address>:57777 \
  service_layer.SLBgplsTopo/SLBgplsTopoNotifStream
```

A working stream starts with a `Start` message, sends one data message for each BGP-LS entry, then an `End` message, and then live updates.

### Known behavior

After a BGP restart on the router, the stream sent nothing. The collector and adapter must not assume a silent stream is a healthy one (`docs/open-questions.md`).

Captures taken from this configuration are in `lab/datasets/srv6-labs-22/slapi/`; `docs/notes/slapi-bgpls-mapping.md` describes what they contain.
