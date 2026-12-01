# 0009. Deploy key GitOps-репозитория из OpenBao по OIDC GitHub Actions

## Контекст

Job `gitops` workflow `build` пушит новый тег образа и версию чарта в `main` репозитория `weigate-gitops`.
SRS 4.1.11 требует, чтобы это делал отдельный deploy key с правом записи только в этот репозиторий и чтобы
ключ хранился в OpenBao. До этого решения ключ лежал в секрете репозитория `GITOPS_DEPLOY_KEY`.

Ограничения:

- self-hosted раннеры ARC эфемерные, работают в неймспейсе `ci` без прав на кластер: токен service account
  в под не монтируется (`automountServiceAccountToken: false`);
- сеть раннеров ограничена GitHub, Zot, `proxy.golang.org` и `sum.golang.org` (SRS 4.1.11);
- на тех же раннерах идут все job workflow `build`, в том числе сборка образов по `Dockerfile` из репозитория;
- секреты в кластер доставляет ESO с политикой `eso-read`; `secret/ci/github` (токен ARC) читается через
  `dataFrom.extract`, то есть целиком.

## Решение

Job `gitops` получает OIDC-токен GitHub Actions и сам читает ключ из OpenBao (вариант (b)).

- В job `gitops` (и только в нём) `permissions: id-token: write`. Скрипт `.github/scripts/openbao-gitops-key.sh`
  запрашивает токен с audience `openbao`, входит в OpenBao (`auth/github-actions`, роль `weigate-gitops`)
  и читает `secret/ci/gitops`, поле `deploy_key`. JWT, токен OpenBao и строки ключа маскируются в логе.
- Mount `github-actions` — JWT auth с issuer и discovery URL `https://token.actions.githubusercontent.com`:
  OpenBao проверяет подпись токена по JWKS GitHub.
- Роль `weigate-gitops` принимает токен, только если совпадают все claims: `repository_id` репозитория
  `weigate`, `ref = refs/heads/main`, `job_workflow_ref = m5tshift/weigate/.github/workflows/build.yml@refs/heads/main`,
  `event_name` — `push` или `workflow_dispatch`. Выданный токен OpenBao с политикой `ci-gitops` (чтение
  только `secret/data/ci/gitops`) живёт 5 мин и годен на одно обращение.
- Политика ESO `eso-read` сужена с `secret/data/ci/*` до `secret/data/ci/github`: ключ не попадает
  в Kubernetes Secret.
- Перед изменениями job проверяет право записи ключа: `git push --dry-run` в `main` `weigate-gitops`.
- На время перехода, если OpenBao недоступен или отказал во входе, job берёт ключ из `GITOPS_DEPLOY_KEY`
  и пишет в лог источник ключа. После проверки на стенде секрет и прежний ключ удаляются.

Конфигурацию OpenBao ведёт слой Terraform `infra/terraform/openbao`, сетевые политики — `weigate-gitops`.

### Отступление от SRS 4.1.11

SRS ограничивает сеть раннеров GitHub, Zot и прокси Go. Решение добавляет два направления:

- раннеры → OpenBao внутри кластера (`secrets`, TCP 8200);
- OpenBao → `token.actions.githubusercontent.com:443` (discovery и JWKS для проверки токенов).

Раннеру OpenBao выдаёт только то, что разрешает роль по claims подписанного GitHub токена; без
`id-token: write` и без совпадения claims вход отклоняется.

## Рассмотренные варианты

| Вариант | Где ключ | Кто может его прочитать | Изменения |
|---|---|---|---|
| (a) ESO синхронизирует ключ в Secret `ci`, Secret монтируется в под раннера | Kubernetes Secret | Любой job на любом раннере, включая сборку образов | Values ARC, `eso-read` |
| (a') То же, но отдельный scale set только для job `gitops` | Kubernetes Secret | Любой workflow, указавший этот scale set в `runs-on` | Второй scale set и listener, values ARC, `eso-read` |
| (b) OIDC GitHub → JWT auth OpenBao | Только OpenBao | Job `gitops` workflow `build.yml` в `main` при push или ручном запуске | JWT auth, роль и политика в Terraform; две сетевые политики |
| (c) Kubernetes auth OpenBao с токеном service account раннера | Только OpenBao | Любой job на раннере: роль привязана к service account пода, а не к workflow | Монтирование токена SA в под раннера |

(a) и (a') проще всего, но ключ хранится в Kubernetes Secret и доступен коду, который выполняется
на раннере, а не конкретному job. (c) отклонён: раннерам пришлось бы вернуть токен service account, что
противоречит «без прав на кластер», а привязка к поду не отличает job `gitops` от сборки образа.
(b) — единственный вариант, где право на ключ привязано к конкретному workflow, ветке и событию, а ключ
не покидает OpenBao до запуска job.

## Последствия

- Ключ есть только в OpenBao; ESO его не читает, в Kubernetes Secret он не попадает.
- Переименование `build.yml`, перенос job в другой workflow или смена основной ветки требуют правки роли
  `weigate-gitops` (`job_workflow_ref`, `ref`).
- Job `gitops` зависит от доступности OpenBao; на время перехода — резервный `GITOPS_DEPLOY_KEY`.
- Workflow проверок PR идут на раннерах GitHub, сети до OpenBao у них нет, а claims не совпадут с ролью.
- Discovery URL проверяется при записи конфигурации mount: сетевая политика OpenBao должна действовать
  до `terraform apply` слоя `openbao`.

## Статус

Принято, 02.12.2026.
