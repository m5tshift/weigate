# infra/terraform/openbao: конфигурация OpenBao

Слой Terraform с провайдером `hashicorp/vault` 5.3.0 (SRS INF-2.1, INF-2.4, 4.1.10). Состояние локальное,
вне Git. Слой применяется после init и unseal OpenBao (runbook) и установки OpenBao и ESO через
`weigate-gitops`. Агент только пишет код, применяет слой пользователь.

| Что | Ресурсы |
|---|---|
| KV v2 | mount `secret`; при `seed_kv_secrets = true` — начальные секреты `garage/{core,keys}`, `grafana/admin`, `alertmanager/telegram`, `mongodb/users`, `valkey/users`, `clickhouse/users`, `ci/github`, `anvil/mnemonic`, `payer-keys/anvil` (с `ignore_changes` на последующие ротации) |
| Kubernetes auth | mount `kubernetes`; роли `external-secrets` (SA в `secrets`), `merchant-service`, `webhook-service` (SA в `apps`) |
| JWT auth (GitHub OIDC) | mount `github-actions`, issuer и discovery URL `https://token.actions.githubusercontent.com`; роль `weigate-gitops`: `user_claim = job_workflow_ref`, audience `openbao`, `bound_claims` — `repository_id` репозитория `m5tshift/weigate`, `ref = refs/heads/main`, `job_workflow_ref = m5tshift/weigate/.github/workflows/build.yml@refs/heads/main`, `event_name = push,workflow_dispatch`; токен с политикой `ci-gitops`, TTL 5 мин, одно использование (ADR 0009) |
| Политики | `eso-read`: `secret/data/{garage,grafana,alertmanager,clickhouse,mongodb,valkey,anvil,payer-keys}/*`, `secret/data/ci/github`, `database/static-creds/*`; `ci-gitops`: чтение `secret/data/ci/gitops` (deploy key репозитория `weigate-gitops`, поле `deploy_key`); `merchant-service`: запись `secret/data/webhook/*`, подпись `transit/sign/merchant-jwt`; `webhook-service`: чтение `secret/data/webhook/*` |
| Transit | ключ `merchant-jwt` (ECDSA P-256, не экспортируется) |
| Database | подключения к `merchant-pg` и `invoice-pg` по умолчанию (плюс `ledger-pg` в `full.tfvars.example`), статические роли с ротацией 24 ч; при `manage_vault_admin_secrets = true` Terraform сам создаёт `<кластер>-vault-admin` Secret в `data` и ждёт 15 с синхронизации CNPG |

Значения секретов в Terraform не задаются: Transit-ключ и пароли статических ролей генерирует OpenBao,
`webhook/<merchantId>` записывает `merchant-service`. В state попадает только пароль роли `vault-admin`
(см. ниже), и после ротации он недействителен. Токен провайдера — только в окружении.

## Порядок (пользователь)

1. Применить в `weigate-gitops` managed role `vault-admin` (PR со ссылкой на #54) и создать для каждого
   кластера Secret с паролем (в Git его нет):
   `kubectl -n data create secret generic <кластер>-vault-admin --type=kubernetes.io/basic-auth --from-literal=username=vault-admin --from-literal=password=<пароль>`
   для `merchant-pg` и `invoice-pg`.
2. Пробросить OpenBao: `kubectl -n secrets port-forward svc/openbao 8200:8200`.
3. Задать окружение, не записывая значения в историю оболочки: токен провайдера (переменная `VAULT_TOKEN`)
   и `TF_VAR_vault_admin_passwords='{"merchant-pg":"...","invoice-pg":"..."}'`.
4. `cp terraform.tfvars.example terraform.tfvars`, затем `terraform init` и `terraform apply`.
5. Сразу после apply сменить пароль `vault-admin`, чтобы значение из state стало недействительным:
   `bao write -f database/rotate-root/merchant-pg` и `bao write -f database/rotate-root/invoice-pg`.
6. Проверка: `bao read database/static-creds/merchant-service`, `bao read transit/keys/merchant-jwt`.
7. Начальные значения KV (`garage/core`, `garage/keys`, `grafana/admin`, `alertmanager/telegram`) пользователь
   записывает сам: `bao kv put secret/<путь> ...`.

## Deploy key репозитория `weigate-gitops` для CI

Job `gitops` workflow `build` получает OIDC-токен GitHub с audience `openbao`, входит в `auth/github-actions`
ролью `weigate-gitops` и читает `secret/ci/gitops` (поле `deploy_key`, приватная часть ключа с правом записи
в `weigate-gitops`). ESO этот путь не читает: `eso-read` видит только `ci/github`. Значение пользователь
записывает сам: `bao kv put secret/ci/gitops deploy_key=@<файл ключа>`.

Discovery URL проверяется при записи конфигурации mount, поэтому до apply в кластере должна действовать
политика Cilium `openbao` из `weigate-gitops` (неймспейс `secrets`) с выходом на
`token.actions.githubusercontent.com:443`. Проверка после apply: `bao read auth/github-actions/role/weigate-gitops`,
`bao policy read ci-gitops`, `bao policy read eso-read`.

## Синхронизация state со стендом

Перед любыми изменениями слоя проверьте, что локальный `terraform.tfstate` совпадает со стендом:

1. Пробросьте OpenBao (`kubectl -n secrets port-forward svc/openbao 8200:8200`) и задайте `VAULT_TOKEN` в окружении.
2. Выполните `terraform plan` без `-target`. В плане не должно быть создания (`+`) уже существующих секретов
   (`vault_kv_secret_v2.*`, `kubernetes_secret_v1.vault_admin[*]`) и неожиданного изменения их значений.

> **Предупреждение:** не запускайте `terraform apply` без `-target`, пока `terraform plan` показывает создание
> существующих секретов — иначе Terraform сгенерирует новые пароли и перезапишет действующие значения в OpenBao,
> из-за чего хранилища и сервисы потеряют доступ.

Если секреты уже есть на стенде, но отсутствуют в state, синхронизируйте state без смены значений:

1. Сделайте резервную копию `terraform.tfstate` вне репозитория.
2. Импортируйте существующие `kubernetes_secret_v1.vault_admin["<кластер>"]` (`data/<кластер>-vault-admin`) и
   `vault_kv_secret_v2.<ресурс>[0]` (`secret/data/<путь>`).
3. Зафиксируйте в state локальные ресурсы `random_password.*`, `random_id.*` и `time_sleep.cnpg_roles` через
   `terraform apply -target=...` (у импортированных секретов задан `ignore_changes`, поэтому значения на стенде
   не меняются).
4. Убедитесь, что повторный `terraform plan` без `-target` не предлагает создавать или изменять существующие секреты.

Проверка слоя в CI: `make tf-validate` (`terraform test` с `mock_provider`).
