# Weigate

**English** | [Русский](README.ru.md)

Non-custodial crypto payment gateway: a merchant creates an invoice in USD, the buyer pays in ETH or test ERC-20 USDT, and the merchant receives a signed HMAC webhook once the payment reaches the required number of on-chain confirmations.

> **Test network only (local Anvil).** No mainnet, no real funds.

## Highlights

- **Non-custodial by design:** stores only merchant extended public keys (`xpub`) and derives a unique BIP-32/44 deposit address per invoice.
- **Event-driven & idempotent:** asynchronous communication over Kafka (Strimzi) with CloudEvents, transactional outbox, and deterministic invoice state transitions including chain reorganization handling.
- **Exact integer arithmetic:** amounts in wei / token base units (`*big.Int`, PostgreSQL `NUMERIC(78,0)`) and USD cents (`int64`); deadlines evaluated strictly on block timestamps (chain time).
- **Full Kubernetes stand:** Talos Linux on Hyper-V, Cilium CNI & network policies, HAProxy + Keepalived VIP, Istio (Gateway API, mTLS, rate limiting), OpenBao + External Secrets, VictoriaMetrics / VictoriaLogs / Tempo / Grafana, local Zot OCI registry, and self-hosted ARC runners.

## Services

Single Go module (`github.com/m5tshift/weigate`), independent distroless container images per component:

| Service | Responsibility | Storage |
|---|---|---|
| `merchant-service` | Merchant onboarding, API keys, JWT/JWKS, `xpub`, webhook settings & secret rotation | PostgreSQL |
| `invoice-service` | Invoice API, rate locking, address derivation, confirmation & reorg state machine | PostgreSQL, Valkey |
| `chain-watcher` | EVM block polling, transfer detection (ETH & ERC-20), chain reorganization tracking | MongoDB, Valkey |
| `rate-service` | ETH/USD aggregation (Coinbase & OKX, or `rate-mock`), freshness & divergence checks | Valkey |
| `webhook-service` | Signed HMAC webhook delivery, retry topics with backoff, DLQ, per-endpoint circuit breaker | MongoDB, Valkey, OpenBao |
| `ledger-service` | Double-entry accounting (deposits and 0.5% platform fee), statements API | PostgreSQL |
| `reconciliation-service` | Periodic on-chain balance reconciliation against invoices and ledger postings | MongoDB |
| `reporting-service` | Merchant turnover and conversion analytics API | ClickHouse |

Test stand components live in `testkit/`: `merchant-mock`, `rate-mock`, `payer-sim`, `stand-setup`, `erc20` (Foundry), and `locust` load profiles.

## Repository Layout

```text
services/     Go microservices (cmd/, internal/, migrations/)
pkg/          Shared libraries (money, hdwallet, kafka/CloudEvents, outbox, breaker, leader, telemetry)
contracts/    OpenAPI 3.0.3, AsyncAPI 3.0, and JSON Schemas for events (source for go generate)
charts/       Helm library chart (weigate-lib) and per-component service charts
infra/        Terraform (hyperv, talos, platform, openbao), Talos patches, Ansible (lb, strimzi), karpenter-kwok
testkit/      Mocks, payment simulator, stand bootstrap tool, test ERC-20 contract, Locust profiles
tests/        Testcontainers E2E slice (e2e/) and SRS section 8 acceptance suite & results (acceptance/)
docs/         SRS, ADRs, C4 & architecture diagrams, and operational runbooks
```

## Development & Verification

```sh
make build            # Compile all Go packages
make test             # Unit and property-based tests (-race)
make test-integration # Integration tests via Testcontainers (requires Docker)
make lint             # golangci-lint
make generate-check   # Verify generated code matches contracts/
make helm-lint        # Lint and template all Helm charts
make tf-validate      # Validate and test Terraform layers
make policy           # Policy checks (no secrets, private IPs, or disallowed images)
```

See the `Makefile` for additional targets (`ansible-lint`, `ansible-test`, `ci-check`, `erc20-test`, `locust-test`, `acceptance-test`, `runbook-check`).

## CI/CD & GitOps

- **Pull requests** (`.github/workflows/pr.yml`) run code, contract, chart, IaC, C4, and security checks on GitHub-hosted runners.
- **Merges to `main`** (`.github/workflows/build.yml`) run on self-hosted ARC runners (rootless BuildKit), rebuild only affected container images and OCI Helm charts, push them to the in-cluster Zot registry, and commit updated tags/versions to [`weigate-gitops`](https://github.com/m5tshift/weigate-gitops), which Argo CD syncs automatically.

## Documentation

Most documentation is written in Russian:

- **Specification (SRS):** [docs/SRS.md](docs/SRS.md)
- **Architecture (C4, sequences, ER, MongoDB, events):** [docs/architecture/README.md](docs/architecture/README.md)
- **Architecture Decision Records:** [docs/adr/](docs/adr/)
- **Runbooks (deploy from scratch, OpenBao unseal, alerts):** [docs/runbooks/README.md](docs/runbooks/README.md)
- **Acceptance Test Protocol:** [tests/acceptance/protocol.md](tests/acceptance/protocol.md)
- **GitOps Repository:** [m5tshift/weigate-gitops](https://github.com/m5tshift/weigate-gitops)
