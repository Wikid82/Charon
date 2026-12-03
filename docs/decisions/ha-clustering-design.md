# High Availability and Clustering — Design Proposal

**Status:** Proposed (issue #36, post-beta / enterprise)
**Applies to:** optional HA deployments. The default single-container deployment stays unchanged.
**Related:** [ARCHITECTURE.md](../../ARCHITECTURE.md) → Deployment Architecture / High Availability Considerations

## Context

Charon currently ships as one container: React frontend, Go backend, embedded Caddy,
SQLite, CrowdSec data and certificates all live together. This is deliberate — the
default experience is "one binary, no external dependencies". The limitation is a
single point of failure: if the container, its host, or its disk disappears, the
proxy and the management UI disappear with it.

Issue #36 asks for multiple Caddy instances with shared configuration, automatic
failover and no downtime during updates. That is a different deployment class from
the default, so it must be **opt-in** and must not add dependencies to the standard
install.

## Goals and non-goals

### Goals

- Two or more Charon nodes serve the same host configuration.
- A configuration change made in one node is applied by every healthy node.
- Loss of a node does not interrupt proxied traffic.
- Certificates remain valid and are never served from a partially written store.
- A node that is isolated from the cluster cannot make conflicting changes.

### Non-goals

- Multi-region active-active replication.
- Changing the default SQLite / single-container deployment.
- Making the embedded Caddy admin API reachable over the network.
- A built-in load balancer that replaces an operator's existing edge LB.

## Proposed architecture

```mermaid
graph TB
    Client[Client traffic] --> LB[L4 load balancer / VIP]
    LB -->|HTTP/HTTPS| Caddy1[Charon node A + Caddy]
    LB -->|HTTP/HTTPS| Caddy2[Charon node B + Caddy]

    Admin[Administrator] --> AdminLB[Management LB / UI]
    AdminLB --> NodeA[Charon UI A]
    AdminLB --> NodeB[Charon UI B]

    NodeA -->|read/write| PG[(PostgreSQL primary)]
    NodeB -->|read/write| PG
    NodeA -->|apply config| LocalCaddyA[Local Caddy admin socket]
    NodeB -->|apply config| LocalCaddyB[Local Caddy admin socket]
    NodeA -->|ACME DNS-01| CA[ACME provider]
    NodeB -->|ACME DNS-01| CA
```

The database is the single source of truth. Nodes do not synchronise files with each
other; they converge on the same database revision and each applies it to its own
Caddy through the existing local admin socket. This keeps Caddy's admin API
unreachable from the network, as documented in ARCHITECTURE.md.

## Data model additions

All new tables are GORM models in `backend/internal/models` and joined the existing
AutoMigrate list. IDs stay UUIDs and every exposed struct keeps `json:"snake_case"`
tags.

| Table | Key fields | Purpose |
| --- | --- | --- |
| `cluster_nodes` | `id`, `name`, `api_url`, `last_heartbeat_at`, `config_revision`, `status` | Membership and convergence state |
| `cluster_config_revisions` | `revision` (monotonic), `caddy_config_hash`, `author_id`, `created_at` | One row per generated Caddy config |
| `cluster_leaders` | `lease_name`, `holder_node_id`, `fencing_token`, `expires_at` | Leader election for singleton jobs |
| `cluster_certificate_leases` | `certificate_id`, `holder_node_id`, `expires_at` | Prevents two nodes renewing the same certificate |

The existing `Host`, `Certificate` and settings tables remain authoritative; the
cluster tables only coordinate *application* of that state.

## Configuration synchronisation

1. A write to hosts / settings starts a database transaction. On commit, a new
   `cluster_config_revisions` row is inserted with `revision = previous + 1` and a
   SHA-256 hash of the rendered Caddy JSON.
2. Each node watches revisions (short poll is acceptable for v1; a LISTEN/NOTIFY
   channel can be added later). A node applies revision *N* only if it has applied
   *N-1*, and records the resulting hash in `cluster_nodes.config_revision`.
3. Applying is idempotent: the node compares the hash of its last applied config and
   skips the Caddy `ApplyConfig` call when unchanged.
4. A node that fails to apply a revision keeps its old Caddy config, marks itself
   `degraded` in `cluster_nodes`, and is removed from the load-balancer pool. It
   never partially applies a config.
5. Updates that change the Caddy admin socket path or TLS material use the existing
   atomic config reload path; no node is restarted in the middle of a request.

## Load balancing and health

- An external L4 load balancer terminates nothing: it forwards HTTP/HTTPS to each
  node's Caddy on 80/443. This preserves the existing TLS chain and avoids
  double-termination.
- Each node exposes `GET /healthz` (unauthenticated, loopback-facing in the
  default deployment) reporting: database reachable, Caddy admin reachable,
  `config_revision` applied, and heartbeat age. The LB uses it for active checks.
- `CHARON_TRUSTED_PROXIES` must contain the LB addresses; forwarded headers from
  any other peer stay ignored (see `docs/configuration/trusted-proxies.md`).
- Management traffic can go through the same LB or a separate one. Sessions are
  stored server-side in the shared database, so an administrator is not pinned to
  a node.

## Shared certificate storage

Two phases, both keeping the ACME private account key out of the repository and
out of images:

1. **DNS-01 per node (v1):** each node requests its own certificate using a shared
   ACME account key stored as an encrypted secret in the database. Nodes lease a
   certificate before renewing it (`cluster_certificate_leases`) so only one node
   talks to the CA at a time. Certificates are written atomically (temp file +
   rename) in each node's own `data/caddy/`; nothing is shared through a writable
   network filesystem.
2. **Shared store (v2):** an optional S3-compatible bucket or Kubernetes secret
   holds the certificate bundle. Nodes only read it; the leader writes it under a
   lease. Caddy reloads from the local atomic copy after a version change. The
   manifest/checksum pattern already used by BackupService is reused rather than
   inventing a second format.

HTTP-01 remains supported when the LB can route challenge traffic to every node,
but DNS-01 is the recommended HA path because it works with a wildcard domain and
does not depend on challenge affinity.

## Health monitoring, failover and split-brain

- **Heartbeat:** every node updates `cluster_nodes.last_heartbeat_at` every 5 s.
  A node is `unhealthy` after 15 s without a heartbeat or when its applied revision
  is behind by more than a configurable threshold.
- **Failover:** entirely LB-driven. An unhealthy node is drained; the remaining
  nodes already hold the same Caddy config, so no config push is needed during
  failover.
- **Singleton jobs** (certificate renewal, scheduled backups, CrowdSec hub refresh,
  notification delivery) run only on the lease holder. Leases carry a monotonically
  increasing fencing token; a holder whose lease expired or whose token is stale
  stops before writing.
- **Split-brain prevention:** PostgreSQL is the arbiter. A node that cannot reach
  the database primary refuses management writes and stops refreshing its lease.
  Because config revisions are monotonic and compared with a hash, a returning node
  can never overwrite a newer config with an older one. Two database primaries are
  out of scope — operators must use a proper PostgreSQL HA setup (streaming
  replication with a single writable primary).

## Zero-downtime updates

- Rolling restart: drain one node from the LB, stop it, replace the image, wait for
  `/healthz` and for `config_revision` to match the cluster, then rejoin.
- A schema migration that is not backward compatible requires a two-step release:
  first release accepts both shapes, second release drops the old one.
- Caddy config changes are applied before the node is marked healthy, so a restarted
  node never serves stale routes.

## Deployment sketch

```yaml
services:
  db:
    image: postgres:17-alpine
    environment:
      POSTGRES_DB: charon
      POSTGRES_USER: charon
      POSTGRES_PASSWORD_FILE: /run/secrets/db_password
    volumes: ["pgdata:/var/lib/postgresql/data"]

  charon-a:
    image: ghcr.io/wikid82/charon:latest
    environment:
      CHARON_DB_DSN: postgres://charon@db:5432/charon
      CHARON_CLUSTER_NODE_NAME: charon-a
      CHARON_CLUSTER_ADVERTISE_URL: http://charon-a:8080
      CHARON_ENCRYPTION_KEY_FILE: /run/secrets/encryption_key
    depends_on: [db]

  charon-b:
    image: ghcr.io/wikid82/charon:latest
    environment:
      CHARON_DB_DSN: postgres://charon@db:5432/charon
      CHARON_CLUSTER_NODE_NAME: charon-b
      CHARON_CLUSTER_ADVERTISE_URL: http://charon-b:8080
      CHARON_ENCRYPTION_KEY_FILE: /run/secrets/encryption_key
    depends_on: [db]
```

The external LB (not shown) points at ports 80/443 of `charon-a` and `charon-b`.
`CHARON_DB_DSN` is new: today `internal/config` only supports SQLite via
`CHARON_DB_PATH`. Adding it is the first implementation step and must leave the
SQLite path untouched when the variable is absent.

## Phasing and acceptance criteria mapping

| Phase | Deliverable | Issue task covered |
| --- | --- | --- |
| 0 | This design doc + explicit non-goals | Design distributed architecture |
| 1 | PostgreSQL storage backend behind `CHARON_DB_DSN`; cluster tables; migration tests | Shared config foundation |
| 2 | Revision/watch loop + idempotent Caddy apply | Implement config synchronization |
| 3 | `/healthz`, membership, leader leases | Cluster health monitoring |
| 4 | External LB guidance + trusted-proxy docs | Add load balancer support |
| 5 | ACME DNS-01 with lease; v2 shared store | Shared certificate storage |
| 6 | LB-driven failover + rolling update runbook | Automatic failover, no downtime |
| 7 | Fencing tokens + stale-revision refusal tests | Split-brain prevention |
| 8 | HA deployment guide in `docs/guides/` | Document HA deployment |

Issue #36 acceptance criteria are met only after phases 1–8. This document alone
does not claim them; it is the design gate for the enterprise feature.

## Open questions for the maintainer

1. Is PostgreSQL acceptable as the first HA storage backend, despite the
   "no external dependencies" principle applying only to the default deployment?
2. Should the management UI be served by the same LB, or is a separate admin
   endpoint preferred to keep certificate renewal traffic isolated?
3. Which certificate store should ship in v2 — S3-compatible object storage,
   Kubernetes secrets, or both behind one interface?
4. What revision lag should mark a node `degraded` (suggested: 3 revisions)?
