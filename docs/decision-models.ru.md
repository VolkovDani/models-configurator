# Локальные модели выбора

[English version](decision-models.md)

Профиль с ролью `decision` доступен через `POST /v1/decisions`. Менеджер поддерживает локальные модели выбора Ollama 0.40.16 с digest из `/api/tags` и D3 через vLLM с digest, заданным оператором. Project Creator формирует вопрос, интерпретирует оценки модели и применяет правила ревью.

## Запуск локального Ollama

Базовый файл Compose содержит профиль `cpu`, который включается явно. Для Intel Arc используйте Docker Compose 2.24.4 или новее. Добавьте `compose.ollama-arc.yml` к действующему списку файлов и включите профиль `arc`. Ниже пример для установки только с базовым файлом.

```bash
export COMPOSE_FILE=compose.yml:compose.ollama-arc.yml
export COMPOSE_PROFILES=arc
export MODELS_OLLAMA_DRI_DEVICE=/dev/dri/renderD128
export MODELS_OLLAMA_RENDER_GID=$(stat -c %g "$MODELS_OLLAMA_DRI_DEVICE")
docker compose up -d --build ollama
docker compose exec ollama ollama pull d3:4b
```

Выберите render node своего Intel GPU. Для запуска через единый CLI Project Creator сохраните настройки в приватном `.env` менеджера. Для CPU используйте базовый файл и профиль `cpu`. У сервиса Ollama приватная сеть и отдельный постоянный том для моделей. При переносе уже закреплённых весов проверьте digest после запуска среды с импортированными файлами. Имя тега само по себе не подтверждает идентичность.

Добавьте профиль в существующий массив `models` в `models.json` менеджера.

```json
{"name":"d3-review","provider":"ollama","base_url":"http://ollama:11434","model":"d3:4b","role":"decision","digest":"<полный проверенный digest Ollama>"}
```

Запустите или пересоздайте менеджер командой `docker compose up -d --build --force-recreate models-configurator` и возьмите полный ID профиля из `GET /v1/models`. Для Laya добавьте отдельную запись с моделью `laya:322m-multilingual-bf16` и её точным digest.

## Локальный vLLM для D3

Пример для Linux использует нативные процессы менеджера и vLLM 0.34.0 на одном хосте, Bash, GNU coreutils и jq. Заранее установите совместимую с устройством сборку vLLM и подготовьте локальный каталог файлов одной проверенной ревизии D3, включая веса, токенизатор и конфигурацию. Ожидается доступный только для чтения каталог модели. [Пример фиксированной ревизии D3-mini (4B)](https://huggingface.co/vllm-sr/d3-mini/tree/df99bf4ca4418bc6908ee68e9b7479af1f3b8800) · [Протокол выбора vLLM 0.34.0](https://docs.vllm.ai/en/v0.34.0/models/structured_decisions_models/)

На машине подготовки сохраните отсортированные контрольные суммы всех файлов проверенного каталога в уже существующем внешнем каталоге. Перенесите этот манифест по доверенному каналу вместе с точной копией каталога модели.

```bash
set -e -o pipefail
(cd /srv/models/d3-mini && find -L . -type f -print0 | LC_ALL=C sort -z | xargs -0 sha256sum) > /srv/model-manifests/d3-mini.sha256
```

На автономном хосте проверьте файлы и запустите сервер в первом терминале.

```bash
export D3_DIR=/srv/models/d3-mini
export D3_MANIFEST=/srv/model-manifests/d3-mini.sha256
(cd "$D3_DIR" && sha256sum --strict --check "$D3_MANIFEST") &&
HF_HUB_OFFLINE=1 VLLM_NO_USAGE_STATS=1 vllm serve "$D3_DIR" \
  --served-model-name d3-mini --host 127.0.0.1 --port 8000
```

Во втором терминале создайте отдельный пример конфигурации и запустите менеджер из его исходников. При настройке рабочего экземпляра добавьте запись в имеющийся массив `models`. SHA-256 манифеста служит привязкой профиля к файлам, проверенным оператором. При смене весов, токенизатора или конфигурации пересоздайте манифест и обновите digest у менеджера и клиентов.

```bash
export D3_DIGEST=$(sha256sum /srv/model-manifests/d3-mini.sha256 | cut -d' ' -f1)
jq -n --arg digest "$D3_DIGEST" '{models:[{name:"d3-local",provider:"vllm",
  base_url:"http://127.0.0.1:8000/v1",model:"d3-mini",role:"decision",digest:$digest}]}' > models.vllm.local.json
go run ./cmd/models-configurator -config models.vllm.local.json
```

Панель состояния проверяет имя модели через `GET /v1/models`. Эти метаданные подтверждают только доступность имени. Проверка файлов развёрнутой модели остаётся за оператором. Если vLLM требует авторизации, задайте в записи `"key_env":"VLLM_API_KEY"` и передайте ключ через окружение менеджера. Для Compose используйте приватную сеть и адрес vLLM, доступный из контейнера менеджера.

В третьем терминале выполните запрос с общедоступным примером. Он сверяет ID, digest, полный набор вариантов и наличие счётчиков токенов. В ответе также виден вариант, выбранный моделью.

```bash
set -o pipefail
export D3_DIGEST=$(sha256sum /srv/model-manifests/d3-mini.sha256 | cut -d' ' -f1)
manager_api=http://127.0.0.1:8317/v1
profile_id=$(curl -fsS "$manager_api/models" | jq -er '.data[] | select(.provider=="vllm" and .model=="d3-mini" and .role=="decision") | .id')
jq -n --arg model "$profile_id" --arg digest "$D3_DIGEST" \
  '{model:$model,digest:$digest,state:"Water freezes at zero degrees Celsius at standard pressure.",
    question:{type:"choice",instructions:"Which subject does the statement describe?",
      criteria:{physics:"A physical property",history:"A historical event"}}}' |
  curl -fsS "$manager_api/decisions" -H 'Content-Type: application/json' --data-binary @- |
  jq -e --arg model "$profile_id" --arg digest "$D3_DIGEST" \
    'select(.model==$model and .digest==$digest and .answer.type=="choice" and
      (.answer.probabilities | keys)==["history","physics"] and
      (.usage.input_tokens | type)=="number" and (.usage.output_tokens | type)=="number")'
```

Менеджер передаёт один текст состояния, вопрос типа `choice` с инструкцией и 2–255 непустыми вариантами в `POST /v1/systemone`. Инструкцию можно оставить пустой для поведения D3 по умолчанию. При превышении лимита 64 КиБ на JSON-запрос к модели менеджер возвращает `input_limit`, при наличии зарезервированного управляющего токена D3 — `reserved_token`. Полный запрос после форматирования должен помещаться в положительный `max_model_len`, указанный для этого имени в `GET /v1/models` сервера vLLM. Отклонение слишком длинного запроса сервером vLLM с HTTP 400 передаётся как ошибка провайдера. В успешном ответе D3 число входных токенов положительно, а число выходных равно нулю. Для чата и эмбеддингов задайте отдельный профиль vLLM с нужной ролью и явной `revision`. Клиент решений Project Creator v0.2.0 принимает только ID с префиксом `ollama.`. Для `vllm.` требуется обновлённый клиент.

## Запрос выбора

Передайте один вопрос с вариантами и ожидаемый digest артефакта из 64 строчных шестнадцатеричных символов. В поле `model` укажите неизменяемый ID из списка менеджера.

```json
{"model":"<ID профиля менеджера>","digest":"<проверенный digest артефакта>","state":"Администратор может изменить лимит платежа.","question":{"type":"choice","instructions":"Что описано в тексте?","criteria":{"a":"Разрешение","b":"Время ответа"}}}
```

Успешный ответ содержит ID профиля, digest, вариант ответа и число токенов. Если ввод отклонён по ограничению модели, ответ содержит ту же идентичность и поле `reason`, например `input_limit`, `reserved_token` или `outside_training_context`. Ошибки платформы и провайдера возвращаются как HTTP-ошибки. Запросы выбора используют общую очередь менеджера. Распределение оценок выдаёт модель, поэтому перед использованием результата требуется ревью.
