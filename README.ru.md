# Weigate

[English](README.md) | **Русский**

Некастодиальный шлюз приёма криптоплатежей: мерчант выставляет счёт в USD, покупатель оплачивает его в ETH или тестовом ERC-20 USDT, а мерчант получает подписанный HMAC-вебхук после набора необходимого числа подтверждений в блокчейне.

> **Только тестовая сеть (локальный Anvil).** Основная сеть и реальные средства не используются.

## Ключевые особенности

- **Некастодиальность:** хранятся только расширенные публичные ключи мерчантов (`xpub`), уникальный адрес для каждого счёта выводится по BIP-32/44 без хранения приватных ключей.
- **Событийная архитектура и идемпотентность:** асинхронное взаимодействие через Kafka (Strimzi) в формате CloudEvents, transactional outbox и детерминированный конечный автомат счёта с обработкой реорганизаций цепочки.
- **Точная целочисленная арифметика:** суммы в wei / минимальных единицах токена (`*big.Int`, PostgreSQL `NUMERIC(78,0)`) и центах USD (`int64`); сроки действия считаются строго по `timestamp` блоков (времени цепочки).
- **Полный Kubernetes-стенд:** Talos Linux на Hyper-V, Cilium CNI и сетевые политики, HAProxy + Keepalived VIP, Istio (Gateway API, mTLS, rate limiting), OpenBao + External Secrets, VictoriaMetrics / VictoriaLogs / Tempo / Grafana, локальный OCI-реестр Zot и self-hosted раннеры ARC.

## Сервисы

Единый Go-модуль (`github.com/m5tshift/weigate`), независимые distroless-образы для каждого компонента:

| Сервис | Ответственность | Хранилища |
|---|---|---|
| `merchant-service` | Регистрация мерчантов, API-ключи, JWT/JWKS, `xpub`, настройки вебхуков и ротация секретов | PostgreSQL |
| `invoice-service` | API счетов, фиксация курса, вывод адресов, автомат подтверждений и реорганизаций | PostgreSQL, Valkey |
| `chain-watcher` | Чтение блоков EVM, поиск переводов (ETH и ERC-20), отслеживание реорганизаций | MongoDB, Valkey |
| `rate-service` | Агрегация курса ETH/USD (Coinbase и OKX либо `rate-mock`), контроль свежести и расхождения | Valkey |
| `webhook-service` | Доставка подписанных HMAC-вебхуков, retry-топики с backoff, DLQ, circuit breaker на endpoint | MongoDB, Valkey, OpenBao |
| `ledger-service` | Учёт по двойной записи (поступления и комиссия платформы 0,5 %), API выписок | PostgreSQL |
| `reconciliation-service` | Периодическая сверка балансов в блокчейне со счетами и проводками леджера | MongoDB |
| `reporting-service` | Отчёты мерчанту по оборотам и конверсии | ClickHouse |

Тестовые компоненты стенда находятся в `testkit/`: `merchant-mock`, `rate-mock`, `payer-sim`, `stand-setup`, `erc20` (Foundry) и нагрузочные профили `locust`.

## Структура репозитория

```text
services/     Go-микросервисы (cmd/, internal/, migrations/)
pkg/          Общие пакеты (money, hdwallet, kafka/CloudEvents, outbox, breaker, leader, telemetry)
contracts/    OpenAPI 3.0.3, AsyncAPI 3.0 и JSON Schema событий (источник для go generate)
charts/       Library chart (weigate-lib) и Helm-чарты компонентов
infra/        Terraform (hyperv, talos, platform, openbao), патчи Talos, Ansible (lb, strimzi), karpenter-kwok
testkit/      Заглушки, симулятор оплат, подготовка стенда, тестовый ERC-20, профили Locust
tests/        Сквозной тест на Testcontainers (e2e/) и приёмочные испытания SRS раздел 8 (acceptance/)
docs/         ТЗ (SRS), ADR, C4-модель и диаграммы, runbook'и
```

## Разработка и проверки

```sh
make build            # Сборка всех пакетов Go
make test             # Unit и property-based тесты (-race)
make test-integration # Интеграционные тесты на Testcontainers (нужен Docker)
make lint             # golangci-lint
make generate-check   # Проверка актуальности сгенерированного кода по contracts/
make helm-lint        # Линтинг и рендеринг Helm-чартов
make tf-validate      # Валидация и тесты слоёв Terraform
make policy           # Проверки политик (без секретов, приватных IP и запрещённых образов)
```

Дополнительные цели (`ansible-lint`, `ansible-test`, `ci-check`, `erc20-test`, `locust-test`, `acceptance-test`, `runbook-check`) описаны в `Makefile`.

## CI/CD и GitOps

- **Pull Request'ы** (`.github/workflows/pr.yml`) проверяются на раннерах GitHub: код, контракты, чарты, IaC, модель C4 и политики безопасности.
- **Слияния в `main`** (`.github/workflows/build.yml`) запускаются на self-hosted раннерах ARC (rootless BuildKit), пересобирают только затронутые образы и OCI-чарты, публикуют их в локальный Zot и обновляют теги/версии в [`weigate-gitops`](https://github.com/m5tshift/weigate-gitops), после чего Argo CD автоматически выкатывает изменения в кластер.

## Документация

- **Техническое задание (SRS):** [docs/SRS.md](docs/SRS.md)
- **Архитектура (C4, sequence, ER, MongoDB, события):** [docs/architecture/README.md](docs/architecture/README.md)
- **Архитектурные решения (ADR):** [docs/adr/](docs/adr/)
- **Runbook'и (развёртывание с нуля, unseal OpenBao, алерты):** [docs/runbooks/README.md](docs/runbooks/README.md)
- **Протокол приёмочных испытаний:** [tests/acceptance/protocol.md](tests/acceptance/protocol.md)
- **GitOps-репозиторий:** [m5tshift/weigate-gitops](https://github.com/m5tshift/weigate-gitops)
