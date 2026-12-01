# locust

Профиль нагрузки SRS 8.1 и 8.3. Запускается с рабочей машины через VIP, образа нет. Контракты:
`contracts/openapi/merchant-service.yaml` (`POST /api/v1/auth/token`) и `contracts/openapi/invoice-service.yaml`
(`POST /api/v1/invoices`, `GET /api/v1/invoices/{id}`).

```sh
python3 -m venv .venv && .venv/bin/pip install -r testkit/locust/requirements.txt
export WEIGATE_KEYS_FILE=<вне репозитория>/merchant-keys.json   # файл stand-setup
```

Для 8.1 нужен ещё payer-sim: он без аутентификации и доступен только внутри mesh, поэтому с рабочей машины — через
`kubectl port-forward` (отдельный терминал, на время прогона). Адрес — в `PAYER_SIM_URL`:

```sh
kubectl -n apps port-forward svc/payer-sim 18080:8080
export PAYER_SIM_URL=http://127.0.0.1:18080
```

Файл ключей создаёт `stand-setup` (`testkit/stand-setup/README.md`); он лежит вне git.
Сертификат шлюза выпущен cert-manager (`ClusterIssuer weigate-ca`) и имеет единственный SAN `weigate.home.arpa`.
Поэтому нужны две вещи:

- CA шлюза в `WEIGATE_CA_FILE` (PEM, тот же файл, что `-ca-file` у `stand-setup`). Проверка сертификата остаётся
  включённой. `REQUESTS_CA_BUNDLE` не работает: Locust отключает чтение окружения у своей сессии (`trust_env=False`).
- `--host https://weigate.home.arpa`, а не `https://<VIP>`: по адресу имя не совпадёт с SAN. Имя разрешается в VIP
  записью в `/etc/hosts` рабочей машины: `<VIP> weigate.home.arpa`.

```sh
export WEIGATE_CA_FILE=<вне репозитория>/stand-ca.pem
echo '<VIP> weigate.home.arpa' | sudo tee -a /etc/hosts
```

## 8.1: нагрузка

```sh
.venv/bin/locust -f testkit/locust/locustfile.py --headless --host https://weigate.home.arpa \
  -u 60 -r 0.3333 -t 23m --csv <вне репозитория>/locust-8.1 Merchant   # PAYER_SIM_URL задана, port-forward запущен
```

- 60 мерчантов, разгон 3 мин (`-r` = 60/180), затем 20 мин нагрузки: `-t` считается с начала разгона.
- Мерчант — цикл из пяти запросов: один `POST /api/v1/invoices` и четыре `GET /api/v1/invoices/{id}`;
  это ~0,75 счёта/с и ~3 опроса/с на мерчанта, ~225 RPS всего. Опрашиваются счета, созданные этим же мерчантом.
- Токен получается при старте мерчанта (разгон разносит 60 запросов на 3 мин, ~20/мин) и обновляется через
  13 мин плюс до 60 с случайной задержки: в пределах 30 запросов/мин на IP.
- После каждого успешного `POST /api/v1/invoices` мерчант в фоне вызывает `POST $PAYER_SIM_URL/payments
  {"invoiceId": "..."}` (~45 вызовов/с); доли 80 % / 10 % / 10 % задаёт сам payer-sim. Эти вызовы идут мимо шлюза
  и не попадают в статистику Locust (ни отдельной строкой, ни в `Aggregated`): RPS и доля ошибок NFR-01 считаются
  только по запросам к VIP. Итог пишется в конце прогона в лог (`payer-sim: N payments requested, M failed`);
  при `M > 0` Locust завершается с кодом 1.
- `PAYER_SIM_URL` обязательна: без неё `Merchant` не запускается (код 1), чтобы 8.1 не прошёл без платежей.
  Нарушителю (8.3) она не нужна, он не платит: 8.3 проверяет лимит, а его счета исказили бы доли 8.1.
- Один `kubectl port-forward` должен выдержать ~45 вызовов/с: следите за `failed` в логе.
- Любой ответ кроме `201` и `200` считается ошибкой, в том числе `429` и `503`.
- Прогон 8.2а и 8.2г — тот же запуск.

## 8.3: мерчант-нарушитель

Во время 8.2а, отдельным процессом, нужен мерчант `*-extra-*` из файла ключей (`stand-setup -extra 1`):

```sh
.venv/bin/locust -f testkit/locust/locustfile.py --headless --host https://weigate.home.arpa \
  -u 1 -r 1 -t 70s Violator
```

3 счёта/с в течение 1 мин, затем мерчант останавливает прогон. Ответ `429` с `Retry-After` ожидаем и ошибкой не
считается; `429` без `Retry-After` — ошибка.

## Проверка без стенда

```sh
make locust-test
```

Короткий прогон обоих профилей против заглушки API (`test_locustfile.py`): частоты запросов, один токен на
мерчанта, оплата каждого счёта через заглушку payer-sim мимо статистики Locust, отказ без `PAYER_SIM_URL`, `429` с `Retry-After` у нарушителя.
