# RateLimiterErrors

Уровень: warning. Не из SRS 4.5.4: добавлен, потому что при `failure_mode_deny: false` сбой Envoy RLS пропускает трафик без лимитов (SRS 4.1.8). Назад: [список runbook](README.md).

## Признаки

Обращения шлюза к Envoy RLS заканчиваются ошибкой: ошибки Redis или сервиса в метриках RLS, сбои соединения или таймауты кластера `envoy-rls` на шлюзе. Ответов `429` нет, лимиты не действуют.

## Диагностика

Только чтение.

- Дашборд Grafana: Gateway and Rate Limiter.
- Состояние RLS: `kubectl -n istio-system get pods -l app.kubernetes.io/name=envoy-rls`, `kubectl -n istio-system logs deploy/envoy-rls --since=15m`.
- Состояние Valkey: `kubectl -n data get pods -l app.kubernetes.io/name=valkey`.
- События: `kubectl -n istio-system get events --sort-by=.lastTimestamp`.

## Действия

1. Если под RLS не готов, найдите причину в логах и событиях (ошибка конфигурации лимитов, пароль Valkey из Secret `envoy-rls-valkey`).
2. Если RLS жив, а `redis_error` растёт, проверьте Valkey и сетевые политики между `istio-system` и `data`.
3. Исправление манифестов и лимитов — через Git (ArgoCD).

## Эскалация

Если за 30 минут причина не найдена или действие не помогло, передайте алерт дежурному владельцу компонента.
