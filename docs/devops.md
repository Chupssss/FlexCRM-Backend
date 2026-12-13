# DevOps

## Что здесь происходит

```mermaid
flowchart LR
  A[Push / Pull request] --> B[Go vet + tests + build]
  A --> C[Docker build + migrations + smoke test]
  B --> D[GHCR image with commit tag]
  C --> D
  D --> E[SSH deploy to VPS]
  E --> F[PostgreSQL backup]
  F --> G[Migrations]
  G --> H[Start app + readiness check]
  H --> I[Prometheus]
  I --> J[Grafana]
```

CI проверяет изменения: анализ кода, тесты с реальной PostgreSQL, сборку и запуск всего стенда. CD доставляет проверенный образ на VPS. Образ — упакованное приложение, контейнер — запущенный экземпляр образа. Compose управляет несколькими контейнерами вместе.

Каждый опубликованный образ получает полный SHA коммита вместо `latest`. По этому тегу можно понять, какой код запущен, и выбрать прошлую версию. PostgreSQL хранит данные в отдельном Docker volume, поэтому пересоздание контейнера приложения не стирает базу.

Публикация запускается после успешных проверок при push в `develop` и `feature/devops` или вручную через Run workflow. Для PR выполняются только проверки. До включения `DEPLOY_ENABLED` workflow заканчивается публикацией образа. После включения push в `develop` и ручной запуск могут запускать деплой через SSH. Push в `feature/devops` сам по себе на VPS ничего не меняет.

## Локальный запуск

Нужен Docker Desktop с Linux containers и Compose V2. Go на компьютере для этого способа не нужен.

```powershell
Copy-Item .env.example .env
```

В `.env` замени `DB_PASSWORD`, `JWT_SECRET` и `GRAFANA_ADMIN_PASSWORD`. Пароли не коммить. Для `DB_PASSWORD` используй длинную строку из букв и цифр: адрес мигратора собирается как URL. Не меняй пароль PostgreSQL в `.env` после создания базы без отдельного изменения пароля внутри PostgreSQL. `DB_USER` и `DB_NAME` также задаются при первом создании volume.

```powershell
docker compose -f compose.yaml -f compose.monitoring.yaml up -d --build --wait --wait-timeout 180
docker compose -f compose.yaml -f compose.monitoring.yaml ps -a
```

Первый запуск скачает образы и соберёт Go. Сначала становится готова база, затем мигратор применяет SQL по порядку, затем стартует API. Сервис `migrate` в состоянии `Exited (0)` означает успех.

| Адрес | Что открыть |
| --- | --- |
| http://localhost:8080/api/health | Проверка HTTP-сервера |
| http://localhost:8080/api/ready | Проверка связи приложения с базой |
| http://localhost:9090/targets | Состояние сбора метрик, `flexcrm` должен быть UP |
| http://localhost:9090/alerts | Правила оповещений |
| http://localhost:3000 | Grafana, пользователь `admin`, пароль из `.env` |

В Grafana открой Dashboards → FlexCRM → FlexCRM. Источник данных и дашборд создаются автоматически. Для графиков отправь несколько запросов к API и подожди примерно минуту. p95 — время, быстрее которого закончились 95% запросов; при отсутствии запросов график может быть пустым.

```powershell
1..30 | ForEach-Object { Invoke-WebRequest http://localhost:8080/api/ready | Out-Null }
docker compose logs -f --tail=100 app
docker compose -f compose.yaml -f compose.monitoring.yaml down
```

`down` сохраняет данные. `down -v` удаляет volumes вместе с базой и подходит только для сброса ненужного тестового стенда. Для запуска без мониторинга достаточно `docker compose up -d --build --wait`.

## Метрики и остановка

Приложение отдаёт `http_requests_total` по методу и HTTP-статусу, `http_request_duration_seconds` и стандартные метрики Go/процесса. URL, UUID и токены не попадают в labels. Это ограничивает число временных рядов и не раскрывает данные клиентов. Метрики находятся на отдельном порту `9091`, который Compose не публикует на хост.

Prometheus опрашивает приложение каждые 15 секунд и хранит данные 7 дней. `BackendDown` срабатывает после минуты недоступности метрик, `HighErrorRate` — после пяти минут с долей ответов 5xx больше 5%. Правила видны в интерфейсе Prometheus; доставка уведомлений не подключена. Недоступность только базы отражается в `/api/ready` и Docker health status; отдельного правила для неё пока нет.

При остановке контейнер получает SIGTERM. Приложение прекращает фоновое обслуживание подписок и даёт HTTP-запросам до 15 секунд на завершение. Docker ждёт 20 секунд. Политика restart перезапускает завершившийся процесс; статус `unhealthy` сам по себе не перезапускает контейнер.

## Подготовка VPS

Подойдёт Ubuntu с Docker Engine и Compose plugin. Установи Docker по [официальной инструкции](https://docs.docker.com/engine/install/ubuntu/). Нужны также `git`, `curl`, `python3`, `openssl` и SSH. Команды ниже выполняются под отдельным пользователем деплоя с правом запускать Docker без sudo. Для демонстрационного стенда разумно начать с 2 CPU и 4 ГБ RAM; наблюдай за расходом памяти в своём окружении.

```bash
sudo apt-get update
sudo apt-get install -y git curl python3 openssl
sudo install -d -o "$USER" -g "$(id -gn)" /opt/flexcrm
git clone https://github.com/Chupssss/FlexCRM-Backend.git /opt/flexcrm
cd /opt/flexcrm
git switch develop
cp .env.example .env
chmod 600 .env
openssl rand -hex 32
```

Сгенерируй отдельное значение для каждого секрета и запиши их в `.env`. Инфраструктурные файлы должны уже попасть в `develop`; до слияния используй опубликованную `feature/devops`. Для закрытого репозитория заранее настрой read-only deploy key на VPS, чтобы `git fetch` работал без запроса пароля. В `/opt/flexcrm` не держи ручные изменения отслеживаемых файлов: деплой переключает checkout на конкретный коммит.

Первый образ появится в GitHub → Packages после push ветки `feature/devops` и успешного CI. По умолчанию GHCR может создать приватный пакет. Для приватного образа один раз выполни на VPS `docker login ghcr.io` под пользователем деплоя с токеном `read:packages`; для публичного пакета вход не нужен. Сам workflow публикует через встроенный `GITHUB_TOKEN`.

Первый запуск с полным SHA успешного workflow:

```bash
cd /opt/flexcrm
git fetch origin
git checkout --detach COMMIT_SHA
IMAGE=ghcr.io/chupssss/flexcrm-backend:COMMIT_SHA bash scripts/deploy.sh
```

`COMMIT_SHA` в обеих командах замени одним и тем же реальным SHA. Скрипт скачивает образы, ждёт базу, сохраняет SQL-бэкап, применяет миграции, обновляет приложение и проверяет API, Grafana и сбор метрик. При ошибке миграции обновление приложения не запускается. Не запускай несколько деплоев вручную одновременно.

Все опубликованные порты привязаны к `127.0.0.1`. Для демонстрации со своего компьютера открой SSH-туннель:

```bash
ssh -L 8080:127.0.0.1:8080 -L 3000:127.0.0.1:3000 -L 9090:127.0.0.1:9090 deploy@VPS_IP
```

Пока туннель открыт, заходи на localhost как при локальном запуске. Для публичного API следующим шагом понадобятся домен и reverse proxy с HTTPS. База и мониторинг остаются внутри стенда. Тестовые платежи и автоматическое удаление компаний в Compose не включены.

## Включение CD

В GitHub → Settings → Environments создай окружение `staging`. При необходимости добавь required reviewer. Добавь в его Secrets:

| Secret | Значение |
| --- | --- |
| `DEPLOY_HOST` | IP или домен VPS |
| `DEPLOY_USER` | Пользователь с доступом к `/opt/flexcrm` и Docker |
| `DEPLOY_KEY` | Приватный SSH-ключ GitHub Actions для входа на VPS |
| `DEPLOY_KNOWN_HOSTS` | Строка known_hosts с проверенным ключом VPS |

Создай отдельную пару ключей `ssh-keygen -t ed25519 -f github-deploy -N ''`. Приватный ключ положи в `DEPLOY_KEY`, публичный — в `~/.ssh/authorized_keys` пользователя VPS. Это отдельный ключ от read-only deploy key для чтения GitHub-репозитория.

Строку known_hosts получи командой `ssh-keyscan -H VPS_IP`, а отпечаток ключа проверь через консоль провайдера VPS. Не отключай StrictHostKeyChecking: он проверяет, что Actions подключается к твоему серверу.

В Settings → Secrets and variables → Actions → Variables добавь repository variable `DEPLOY_ENABLED=true`. Именно repository variable, не переменную окружения `staging`: условие job проверяется до его запуска. Теперь push в `develop` запускает полный цикл.

Кнопка Actions → CI → Run workflow появится, когда этот workflow с `workflow_dispatch` окажется в default branch репозитория. Сейчас default branch — `main`; менять её ради демонстрации не требуется. До этого образ собирается при push в `feature/devops`, и его можно поставить вручную командами выше. После появления кнопки ручной запуск тоже может выполнять деплой, если он включён. См. [условия ручного запуска GitHub Actions](https://docs.github.com/en/actions/how-tos/manage-workflow-runs/manually-run-a-workflow).

## Проверки и демонстрация

```bash
go vet ./...
go test -count=1 -p=1 ./...
go build ./...
```

Без настроек PostgreSQL интеграционные тесты пропускаются. Для полного прогона укажи `TEST_DATABASE_URL`, `CLIENTS_TEST_DATABASE_URL` и `BILLING_TEST_DATABASE_URL`, ведущие в отдельную тестовую базу с правом создания схем и расширения `btree_gist`. Затем выполни `go test -race -count=1 -p=1 ./...` на Linux с поддержкой CGO. CI уже поднимает такую базу. `-p=1` нужен из-за общего расширения PostgreSQL при миграциях тестовых схем.

Контейнерная проверка в CI отдельно собирает образ, проверяет конфиг Prometheus через promtool, запускает весь стек и выполняет `bash scripts/smoke.sh`. Её база временная, удаляется после job. Чтобы запустить smoke-тест на Linux вручную, сначала подними весь стек. Если менял `APP_PORT`, передай его и скрипту, например `APP_PORT=8081 bash scripts/smoke.sh`.

Для показа сделай небольшой коммит, покажи успешные jobs, опубликованный образ с SHA, затем VPS с `docker compose ps -a` и Grafana. Для объяснения мониторинга достаточно показать рост requests и график p95. Остановку контейнеров демонстрируй на отдельном тестовом стенде.

## Обновления и восстановление

Успешный деплой записывает образ в `.deployed-image`. Бэкапы лежат в `backups/` на VPS. Это локальная копия: для настоящей эксплуатации нужны отдельное хранилище, срок хранения и регулярная проверка восстановления. Скрипт не удаляет старые бэкапы автоматически.

Для отката только приложения выбери старый образ и выполни:

```bash
IMAGE=ghcr.io/chupssss/flexcrm-backend:OLD_COMMIT_SHA docker compose pull app
IMAGE=ghcr.io/chupssss/flexcrm-backend:OLD_COMMIT_SHA docker compose up -d --no-deps --no-build --wait app
```

Откат приложения допустим, только если старая версия совместима с текущей схемой. Миграции назад автоматически не откатываются. Если миграция завершилась с ошибкой и оставила dirty version, сначала проверь состояние базы и исправь причину; не применяй `migrate force` вслепую.

Восстановление SQL-бэкапа лучше сначала проверить в отдельной пустой базе. На рабочем стенде оно требует остановки приложения, выбора нужной точки восстановления и отдельного плана, чтобы не потерять новые данные.

## Что изучать дальше

Сначала разберись с Dockerfile и Compose: собери образ, посмотри логи и перезапусти приложение. Затем прочитай workflow по jobs и найди, как SHA связывает коммит и образ. После этого пройди SSH-деплой вручную, добавь доступы в GitHub и включи автоматический запуск. Последний шаг — прочитать запросы дашборда и понять разницу между counter, rate и histogram.

После первого рабочего VPS полезнее добавить HTTPS, внешние бэкапы и доставку алертов, чем сразу Kubernetes. Для продакшена также потребуются отдельные окружения, проверка уязвимостей образов и правила совместимых миграций.

Документация: [порядок запуска Compose](https://docs.docker.com/compose/how-tos/startup-order/), [публикация образов в Actions](https://docs.github.com/en/actions/tutorials/publish-packages/publish-docker-images), [метрики Go в Prometheus](https://prometheus.io/docs/guides/go-application/).
