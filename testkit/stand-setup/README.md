# stand-setup

Подготовка стенда (SRS 8.1): регистрация мерчантов в `merchant-service`, загрузка xpub, URL вебхука
`merchant-mock` и допуск. Запускается с рабочей машины, образа нет. Контракт:
`contracts/openapi/merchant-service.yaml`.

```sh
kubectl -n istio-system get secret weigate-gateway-tls -o jsonpath='{.data.ca\.crt}' | base64 -d > <вне репозитория>/stand-ca.pem
kubectl -n apps port-forward svc/merchant-mock 18081:8080 &

go run ./testkit/stand-setup/cmd/stand-setup \
  -base-url https://weigate.home.arpa \
  -resolve weigate.home.arpa=<VIP> \
  -ca-file <вне репозитория>/stand-ca.pem \
  -mnemonic-file <вне репозитория>/mnemonic.txt \
  -keys-file <вне репозитория>/merchant-keys.json \
  -webhook-url 'http://merchant-mock.apps.svc.cluster.local:8080/webhook/{name}' \
  -mock-url http://127.0.0.1:18081
```

- `-ca-file` — PEM с CA, выпустившим сертификат шлюза (cert-manager, `ClusterIssuer weigate-ca`); он добавляется
  к системным корневым сертификатам, проверка сертификата остаётся включённой. Аналог `REQUESTS_CA_BUNDLE`
  у Locust. `-resolve host=ip` подключает хост к IP без DNS и без правки `/etc/hosts`.
- Вебхук. `merchant-mock` слушает `http` внутри mesh (Istio даёт mTLS, SRS 4.1.9, 4.1.10), а `merchant-service`
  принимает `http` только для хостов из `WEBHOOK_HTTP_HOSTS` (на стенде — `merchant-mock.apps.svc.cluster.local`);
  для остальных URL нужен `https`. `{name}` в `-webhook-url` заменяется именем мерчанта в нижнем регистре:
  у каждого мерчанта свой endpoint и свой секрет подписи.
- `-mock-url` — control API `merchant-mock` (через port-forward). Первую версию секрета подписи никто не видит,
  поэтому для каждого мерчанта, чьей версии у мока нет, программа один раз вызывает ротацию секрета
  и передаёт новый секрет моку (`PUT /control/endpoints/{endpoint}/secret`). Мок хранит состояние в памяти:
  после его рестарта запустите `stand-setup` снова, секреты выпустятся заново. Без `-mock-url` мок не проверяет подписи
  и отвечает `404`.
- По умолчанию 60 мерчантов (профиль 8.1) и 1 дополнительный (8.3): `-merchants`, `-extra`;
  допуск — `-tolerance-bps` (по умолчанию 100, максимум 500).
- xpub мерчанта номер `i` (с нуля) — `m/44'/60'/(i+1)'` тестовой мнемоники; адрес с индексом `n` — `m/44'/60'/(i+1)'/0/n`.
  Аккаунт 0 пропущен: его адреса `m/44'/60'/0'/0/n` — пополненные счета Anvil, и счёт на адрес с готовым балансом
  сверка всегда находит расхождением.
  Мнемоника читается из файла и в логи не попадает. Файл мнемоники и файл ключей должны лежать вне
  git-репозитория, иначе программа не стартует.
- API-ключи пишутся в `-keys-file` (режим 0600) сразу после регистрации: ключ показывается один раз.
- Повторный запуск идемпотентен: мерчанты из файла ключей не регистрируются заново, настройки,
  которые уже совпадают, не пишутся. Если мерчант из файла потерян на стороне сервиса (ключ не принят),
  запуск завершается ошибкой.
- Лимит регистрации 5 запросов/мин с IP: ответ `429` программа переждёт по `Retry-After`,
  поэтому 61 мерчант регистрируется около 13 минут.

Интеграционный тест (`make test-integration`) поднимает образ из `MERCHANT_SERVICE_IMAGE`
и без него пропускается: `merchant-service` в репозитории ещё нет.

## Тестовый USDT (FR-10)

Контракт из `testkit/erc20` разворачивается в Anvil, на счета payer-sim выпускается USDT и выставляется ETH:

```sh
go run ./testkit/stand-setup/cmd/stand-setup deploy-usdt \
  -rpc-url http://<anvil>:8545 \
  -deployer-key-file <вне репозитория>/deployer.key \
  -payer-keys-file <вне репозитория>/payer-keys.txt
```

- Адрес контракта печатается в stdout строкой `USDT_CONTRACT_ADDRESS=0x...`: его подставляют в конфигурацию.
- `-deployer-key-file` — hex-ключ счёта Anvil с ETH на комиссию (берётся первый). `-payer-keys-file` — тот же
  файл, что читает payer-sim (по ключу на строку): токены выпускаются на его адреса. Дополнительно можно
  передать `-recipients 0x..,0x..`. Файлы с ключами должны лежать вне git-репозитория.
- `-eth` — ETH на каждый счёт и получателя через `anvil_setBalance` (по умолчанию 10000, `0` — не выставлять): ключи payer-sim приходят из секрета и не совпадают со счетами мнемоники Anvil, у них баланс 0.
- `-amount` — минимальных единиц на счёт (по умолчанию 10^12 = 1 000 000 USDT, `decimals` = 6).
- Каждый запуск разворачивает новый контракт; после выпуска балансы проверяются `balanceOf`.
- Байткод лежит в `internal/usdt/TestUSDT.bin` (вывод `forge build`). После правки контракта обновите его:
  `jq -r .bytecode.object testkit/erc20/out/TestUSDT.sol/TestUSDT.json | sed 's/^0x//' > testkit/stand-setup/internal/usdt/TestUSDT.bin`;
  тест `TestBytecodeMatchesForgeBuild` сверяет файл со сборкой, если `out/` есть.
