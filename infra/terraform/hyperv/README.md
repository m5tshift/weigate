# infra/terraform/hyperv: VM Hyper-V

Слой «VM» (SRS 6.1, 6.4, ADR 0008): External vSwitch, динамические VHDX и VM второго поколения на ПК стенда
(провайдер `taliesins/hyperv` 1.2.1, WinRM по HTTPS). ISO на ПК стенда скачивает Terraform: `terraform_data`
с `remote-exec` выполняет `Invoke-WebRequest` по WinRM. Агент запускает только `init -backend=false`, `validate`
и `test`; применение запускает пользователь.

## Файлы

| Файл | Назначение |
|---|---|
| `versions.tf`, `providers.tf`, `.terraform.lock.hcl` | версия провайдера и подключение по WinRM |
| `variables.tf` | входные переменные и их проверки |
| `host.tf` | каталоги, скачивание ISO Talos, подготовка базового VHDX из образа Debian |
| `scripts/prepare-debian-image.ps1` | исполняется на хосте: скачивает и проверяет образ Debian, собирает из него базовый VHDX |
| `seed.tf` | seed NoCloud (ISO `CIDATA`) для VM из cloud-образа |
| `network.tf`, `disks.tf`, `vms.tf` | vSwitch, VHDX, VM |
| `outputs.tf` | `vm_names`, `vm_macs`, `iso_files`, `seed_files` |
| `minimal.tfvars.example`, `full.tfvars.example` | минимальный (SRS 6.4) и полный (SRS 6.1, с `lb-1`, `lb-2`) стенд |
| `tests/vms.tftest.hcl` | `terraform test` с `mock_provider`: хост не нужен |

## Переменные

`winrm_host` и `winrm_password` задаются только в `terraform.tfvars` (в Git не попадает). Остальное: `winrm_port`
(5986), `winrm_user`, `winrm_insecure` (по умолчанию `true`: самоподписанный сертификат), `switch_name`,
`net_adapter_name`, `vm_path`, `vhd_path`, `iso_dir`.

- `vms`: имя VM, `vcpu`, `ram_gb` (статическая память), `disks` (ГБ, первый системный), `mac` (12 символов
  A-F0-9 без разделителей, префикс `02`, уникальный).
- `iso_urls`: ссылка на ISO узлов Talos (Image Factory, адрес узла вшит в ISO, ADR 0008). Файл
  `iso_urls.auto.tfvars.json` пишет пользователь из вывода `iso_urls` слоя `infra/terraform/talos` (runbook, шаг 1).
- `cloud_init`: VM, которые грузятся из cloud-образа Debian без установщика (`lb-*`): `ssh_public_key`, `user` (`debian`),
  `gateway`, `dns` (по умолчанию шлюз), `prefix_length` (24) и `addresses` (IPv4 по имени VM; MAC берётся из `vms`).
  Ключи `iso_urls` и `cloud_init.addresses` вместе совпадают с ключами `vms` и не пересекаются. Для стенда без таких VM — `null`.
- `debian_image`: `url`, `sha512` и `disk_gb` образа Debian 13 genericcloud (`.tar.xz` с raw). По умолчанию закреплён
  датированный выпуск. Первый диск каждой VM из `cloud_init` должен быть равен `disk_gb` (10): системный диск — копия базового VHDX.
- `iso_sha256`: необязательная контрольная сумма по URL; если задана, после скачивания проверяется.

Debian не публикует VHD/VHDX, только raw и qcow2. Поэтому `scripts/prepare-debian-image.ps1` на хосте скачивает `.tar.xz`,
сверяет SHA512, достаёт `disk.raw` и записывает его в пустой Dynamic VHDX (`<iso_dir>\<имя образа>.vhdx`) через
`\\.\PhysicalDrive<N>`: `Convert-VHD` из raw с footer даёт ошибку `0xC03A001A`. Готовый VHDX повторно не собирается.
Системный диск `lb-N` — `hyperv_vhd` с `source` (копия базового VHDX); seed собирает `hyperv_iso_image` из `user-data`,
`meta-data` и `network-config` (ISO с меткой `CIDATA`, Joliet) и кладёт его как `<iso_dir>\lb-N-seed.iso` в DVD-привод.
Провайдер `hashicorp/archive` пакует файлы seed в zip, который принимает `hyperv_iso_image`.
У VM из `cloud_init` `checkpoint_type = "Disabled"`: автоматический checkpoint переносит диск в `.avhdx` и ломает план.

ISO Talos сохраняется как `<iso_dir>\<хеш URL>.iso`: одинаковые URL качаются один раз, смена URL даёт новый файл,
старые файлы не удаляются.

## Запуск (пользователь)

```sh
cd infra/terraform/hyperv
cp minimal.tfvars.example terraform.tfvars   # поправить; добавить winrm_host и winrm_password
terraform init
terraform plan
terraform apply
terraform output vm_macs                      # для резерва адресов в роутере
```

State локальный (`terraform.tfstate`), в Git не попадает; в нём есть пароль WinRM.

## Порядок загрузки

Диск, затем DVD. Пока диск Talos пуст, VM грузится с ISO; после установки на диск загружается диск, ISO вынимать
не нужно. У `lb-*` диск загрузочный сразу, DVD с seed читает cloud-init при первой загрузке.

## Особенности

- Память статическая (`static_memory`; `dynamic_memory` с ним несовместим). Secure Boot выключен, автозапуск при
  старте Windows (`Start`), остановка `ShutDown`. Если Talos не реагирует на сигнал Hyper-V и Windows ждёт при
  выключении, переключить `automatic_stop_action` на `Save`.
- `wait_for_ips = false`: у Talos нет интеграционных сервисов Hyper-V, адрес через провайдер не виден.
- vCPU, память и диски существующей VM меняются только при выключенной VM; размер готового VHDX ресурс не меняет.
- Провайдер последний раз выпущен в феврале 2024. Если повторный `terraform plan` сразу после применения
  показывает изменения в `vm_firmware` или `dvd_drives`, это дрейф провайдера. Для `vm_firmware` и `vm_processor`
  задан `ignore_changes` (провайдер читает их иначе, чем записывает): на создание VM они действуют, на изменение нет.
- Смена seed (адрес, ключ) cloud-init на уже загруженной VM не применяет: VM пересоздаётся
  (`terraform apply -replace='hyperv_machine_instance.vm["lb-1"]' -replace='hyperv_vhd.disk["lb-1-0"]'`), по одной.
