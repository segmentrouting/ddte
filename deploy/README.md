# deploy

| Path | What it is |
| --- | --- |
| `docker/Dockerfile` | One Dockerfile for every binary (`--build-arg CMD=dsdn-platform`) |
| `compose/` | The v0.1 stack on one machine with Docker Compose; see `compose/README.md` |
| `helm/dsdn/` | The Helm chart for the v0.1 stack; see `helm/README.md` |
| `dev/gen-dev-config.sh` | Makes the dev tokens, policy and NATS certificates the stack needs; nothing secret is committed |
| `dev/policy.example.yaml` | An example dev-mode policy file |

