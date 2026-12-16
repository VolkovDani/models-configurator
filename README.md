# Models Configurator

[Русская версия](README.ru.md)

A same-host model service for applications that need structured chat, embeddings or decisions. The Go server includes a status panel, a settings editor, a versioned API, adapters for OpenVINO NPU, Ollama, vLLM and OpenAI-compatible providers. Each request names one configured profile. The server has no provider fallback.

## Start with an empty inventory

Use Docker Compose 2.24+ on Linux. On the development branch:

```bash
test -e models.json || cp models.example.json models.json
docker compose up --build -d
curl http://127.0.0.1:8317/v1/models
```

Open http://127.0.0.1:8317/ for the status page. This configuration starts only the manager. To run from source, use Go 1.26+ and `go run ./cmd/models-configurator -config models.json`. The native server binds to loopback by default.

## Add models

For local CPU inference, explicitly start Ollama and pull the weights you choose.

```bash
docker compose --profile cpu up -d ollama
docker compose exec ollama ollama pull qwen2.5:7b
docker compose exec ollama ollama pull bge-m3:567m
```

Read the full digests as reported by Ollama's private `/api/tags` endpoint. The example uses `jq` to display tags and digests and keeps the Ollama port private.

```bash
ollama_container=$(docker compose ps -q ollama)
docker run --rm --network "container:$ollama_container" \
  alpine:3.22@sha256:49340b346798875b5592e5d420241f2f9cfba5f47e62ebb1446a1b34734e898f \
  wget -qO- http://127.0.0.1:11434/api/tags |
  jq -r '.models[] | [.name, .digest] | @tsv'
```

Edit the private `models.json`. Specify the Ollama tag explicitly, including `:latest` when applicable. Replace the digest placeholders with those full values. Keep only the entries you intend to use. The external endpoint below is an example; select the deployment and its version explicitly.

```json
{
  "models": [
    {"name":"local-chat","provider":"ollama","base_url":"http://ollama:11434","model":"qwen2.5:7b","role":"chat","digest":"<full-qwen-sha256>"},
    {"name":"local-embed","provider":"ollama","base_url":"http://ollama:11434","model":"bge-m3:567m","role":"embeddings","digest":"<full-bge-sha256>"},
    {"name":"hosted-chat","provider":"openai-compatible","base_url":"https://provider.example/v1","model":"deployment-v1","revision":"snapshot-1","role":"chat","key_env":"HOSTED_API_KEY"}
  ]
}
```

For an authenticated upstream, set the named variable in a private `providers.env` (Compose) or in the server process environment (native). Use HTTPS when sending credentials or content across untrusted networks. Recreate the manager after configuration or secret changes: `docker compose up -d --force-recreate models-configurator`. Replacing weights behind an external deployment requires the operator to change its revision. Ollama digests are checked before and after inference. Persistent weights are stored in the manager's Ollama volume.

For GPU inference, see the [Ollama GPU profiles and migration guide](docs/ollama-gpu.md).

## Web panel appearance

The model inventory, settings, and call history follow your system theme by default. Use **Theme** in the page header to choose **System**, **Light**, or **Dark**. Your browser remembers the choice across those pages, including the history chart.

## Settings in the web panel

Open **Model settings** from the model inventory. Set the manager concurrency limit, rename profiles and choose which should be available to clients. For Ollama you can choose an installed local model with a verified digest and select chat or embeddings if the model supports that role. Existing decision profiles keep their assigned model and role. Chat profiles expose the context, response token limit, temperature and top P. Explicit request options take precedence over the Ollama chat defaults.

Choose **Save settings file** and put the downloaded `model-settings.json` next to `compose.yml`. Add `compose.settings.yml` to your Compose files and recreate `models-configurator`. For a native launch, set `MODELS_SETTINGS_PATH` to the saved file. The settings file takes precedence over `MODELS_MAX_PARALLEL_REQUESTS`. Models Configurator validates settings against the deployment's current inventory at startup. After changing this inventory, save a matching settings file or start without the settings overlay. To restore the original settings in Compose, omit `compose.settings.yml` and recreate the manager.

The base `models.json` still defines providers, endpoints and credential references. The editor exports a separate file that applies at restart. Check `/v1/models` afterward and update clients when model IDs change. [Change NPU limits](docs/npu.md#change-npu-token-limits-in-the-web-panel).

## Connect clients

Open [Swagger UI](http://127.0.0.1:8317/docs/) from the status panel or directly to browse endpoint schemas, review examples and try requests. Download [OpenAPI JSON](http://127.0.0.1:8317/openapi.json) to import the contract into a client tool. The service includes the UI assets and works offline.

For a gateway that uses the `XSRF-TOKEN` cookie, Swagger UI sends it as `X-XSRF-TOKEN` on unsafe requests to its own same-origin versioned API. If the mounted panel opens without the cookie, Swagger can obtain it from an optional `/login` route on that origin.

When a trusted reverse proxy mounts the panel at `/models-configurator`, set `MODELS_UI_BASE_PATH=/models-configurator` in the manager and strip that prefix before forwarding requests. The panel uses that path for its scripts, styles, links and forms, including when opened without a trailing slash. Swagger redirects its bare `docs` URL to the prefixed directory and loads the OpenAPI specification there. With the variable unset, relative links also support a proxy that uses a trailing slash for the panel home and Swagger directory. The manager applies the local access checks to these requests.

Read an immutable profile ID from `GET /v1/models` and send it in the request's `model` field. Local clients use `http://127.0.0.1:8317/v1`. Containers can join the `models-configurator-clients` network and use `http://models-configurator:8317/v1`. Only attach trusted applications: clients on this network can use all configured profiles, including billable external ones. For Project Creator select the openai-compatible runtime for each active role, paste its profile ID, and set `PROJECT_CREATOR_MODELS_NETWORK=models-configurator-clients` in its private configuration.

If the manager returns HTTP 403, the plain-text response identifies the first failed check. `Host` must be `localhost`, `models-configurator`, a loopback address, or a hostname in `MODELS_ALLOWED_HOSTS`. The request may include at most one `Origin` header. A non-empty value must match `http://<Host>` or, for a configured hostname, `https://<Host>`, including any port. A non-empty `Sec-Fetch-Site` must be `same-origin` or `none`.

| Endpoint | Purpose |
| --- | --- |
| `GET /v1/models` | List configured profiles without contacting upstreams. |
| `POST /v1/chat/completions` | Non-streaming messages and optional strict JSON Schema output. |
| `POST /v1/chat/token-count` | Count or estimate chat input tokens and return the applicable input and completion budgets before generation. |
| `POST /v1/embeddings` | Float vectors for input text, with the selected profile's dimension. Project Creator needs 1024 components. |
| `POST /v1/decisions` | Score a choice question with a configured Ollama or vLLM decision profile. |
| `GET /status`, `GET /` | Inspect provider metadata, availability and last check. The status page never runs inference. Ollama installation and current loading are reported separately. |

### Use the Ingress hostname

Set `MODELS_ALLOWED_HOSTS` in the manager container to the same hostname as the Ingress rule and forward the original `Host` header. For a Helm chart that stores the hostname in `ingress.host`, use this entry in the Deployment container's `env`:

```yaml
- name: MODELS_ALLOWED_HOSTS
  value: {{ .Values.ingress.host | quote }}
```

Provide exact hostnames separated by commas. Each hostname must omit the scheme, port, path, and wildcard. Invalid configuration stops startup. The manager also accepts `localhost`, `models-configurator`, and loopback addresses. For explicitly configured hosts, a browser `Origin` may use HTTP or HTTPS and must match the request's `Host`, including any port. Keep access restricted to trusted clients at the Ingress.

### Try the API

For example, run a second local client with a configured embedding ID:

```bash
curl -sS http://127.0.0.1:8317/v1/embeddings -H 'Content-Type: application/json' \
  -d '{"model":"<embedding-profile-id>","input":["hello"],"encoding_format":"float"}'
```

For an offline vLLM server, set `provider: "vllm"` and use a base URL ending in `/v1`. For D3 decisions, pin the full Hugging Face commit SHA in `revision` or the SHA-256 of your reviewed artifacts in `digest`. For chat or embeddings, supply the deployment revision. [Local decision model setup and smoke test](docs/decision-models.md)

For a vLLM chat profile, set `max_completion_tokens` to a positive integer directly in its `models.json` entry, for example `"max_completion_tokens": 2048`. `GET /v1/models` publishes the configured ceiling. Clients can request a smaller limit. If a chat request omits the limit or exceeds the ceiling, the manager forwards the ceiling to vLLM. Profiles without a configured ceiling continue to accept request limits up to 16384 and preserve omission when the client supplies no limit. Changing the ceiling preserves the profile ID. vLLM applies its own limits based on the remaining context and the model’s generation settings.

### Set a vLLM reasoning budget

Declare the controls supported by the deployed model, template and vLLM version in the chat profile in `models.json`. For example, the following profile allows up to 128 thinking tokens within a total completion of 1024 tokens and turns thinking off by default. Replace the serving name and revision with those of the deployment. Enable numeric budgets only after verifying that the runtime recognizes the reasoning boundaries for the selected parser. [vLLM 0.28.0 thinking budget control](https://docs.vllm.ai/en/v0.28.0/features/reasoning_outputs/#thinking-budget-control)

```json
{
  "name": "nemotron-chat",
  "provider": "vllm",
  "base_url": "http://localhost:8000/v1",
  "model": "nemotron-serving-name",
  "revision": "deployment-1",
  "role": "chat",
  "max_completion_tokens": 1024,
  "reasoning": { "max_thinking_token_budget": 128, "default_thinking_token_budget": 0 }
}
```

`GET /v1/models` publishes the same `reasoning` object. An absent object means clients must omit `thinking_token_budget`. An empty object supports disabling reasoning. A positive `max_thinking_token_budget` also enables numeric overrides. Operators may set the default to zero or to a positive integer within that maximum. Changing this policy preserves the profile ID.

| Client's `thinking_token_budget` | Manager behavior |
| --- | --- |
| Omitted | Use the configured default, then the ceiling, then the model's own behavior. Reduce an inherited numeric budget to at most the effective completion limit minus one when that limit is known. |
| `0` | Set `chat_template_kwargs.enable_thinking` to `false` and omit the upstream numeric budget. |
| Positive integer | Set `chat_template_kwargs.enable_thinking` to `true` and forward `thinking_token_budget` at the top level. The value must fit the reasoning ceiling and leave at least one token within the known total limit for the answer. |

The manager returns HTTP 400 before inference for an unsupported or out-of-range override. On a profile without a reasoning policy, omitted requests keep their existing upstream payload.

To check a Nemotron 3.5 Lightning deployment explicitly, set `PROFILE_ID` to its full inventory ID and run this Bash example with `jq`. Both requests use the same synthetic requirement and strict summary schema.

```bash
(
  set -e -o pipefail
  for budget in 0 128; do
    jq -nc --arg model "${PROFILE_ID:?Set PROFILE_ID}" --argjson budget "$budget" '{
      model: $model, max_completion_tokens: 1024, thinking_token_budget: $budget,
      messages: [{role:"user", content:"Summarize in one sentence: A project owner can export approved requirements as CSV."}],
      response_format: {type:"json_schema", json_schema:{name:"summary", strict:true,
        schema:{type:"object", properties:{summary:{type:"string"}}, required:["summary"], additionalProperties:false}}}
    }' | curl -fsS "${MANAGER_URL:-http://127.0.0.1:8317}/v1/chat/completions" \
      -H 'Content-Type: application/json' --data-binary @- |
      jq -e --argjson budget "$budget" '.choices[0] | select(.finish_reason == "stop") |
        .message.content | fromjson | select(keys == ["summary"] and (.summary | type == "string" and test("\\S"))) |
        {requested_thinking_tokens:$budget, visible_summary_valid:true}'
  done
)
```

At the provider, verify that the two requests received `enable_thinking=false` and `enable_thinking=true` respectively, and that only the second received the top-level budget of 128. Record the reported prompt, completion and reasoning token counts when available. The normalized manager reply exposes the visible answer. Missing reasoning usage is unknown.

### Diagnose chat provider failures

For Ollama, vLLM and OpenAI-compatible profiles, a provider failure during `POST /v1/chat/completions` returns HTTP 502 with a generic message and a machine-readable `error.code`.

| Code | Meaning |
| --- | --- |
| `PROVIDER_UNAVAILABLE` | The manager could not connect to the provider or the response transfer failed. |
| `MODEL_UNAVAILABLE` | The pinned Ollama binding was missing, ambiguous, or changed. |
| `INVALID_OUTPUT` | The provider response was invalid or the manager rejected the completion. |
| `OUTPUT_TOKEN_LIMIT` | The provider reached the completion token limit before returning assistant content. |
| `TIMEOUT` | The active call exceeded its deadline or the transport timed out. |
| `PROVIDER_HTTP_###` | The provider returned the indicated HTTP status from 300 through 599. For example, `PROVIDER_HTTP_429` reports an upstream rate limit. |

An inference deadline reached while waiting in the queue returns HTTP 504. [OpenVINO NPU limits and diagnostics](docs/npu.md#api-and-diagnostics).

### Check the chat token budget

Send the intended completion body to `POST /v1/chat/token-count`, including the full profile ID, messages and any output schema or completion cap. The response contains `model`, `input_tokens`, `max_input_tokens`, `max_completion_tokens` and `exact`. A successful response can report input above the budget. Clients can reduce the context and count again before generating.

- OpenVINO NPU uses the pinned chat template and tokenizer locally and returns `exact: true`. Supply a strict JSON Schema and omit sampling overrides. The input limit comes from the manifest and the output limit is capped by the manifest. [NPU limits and diagnostics](docs/npu.md#api-and-diagnostics)
- Ollama with an explicit `ollama_chat.context_tokens` returns `exact: false` using message and optional schema bytes with allowances for chat formatting. The configured context minus the requested or default completion limit is the input budget. The estimate is conservative for typical templates and actual model limits still apply during generation.
- Ollama without an explicit context or sufficient room for the output reserve and vLLM or OpenAI-compatible chat profiles return HTTP 501 with `TOKEN_COUNT_UNSUPPORTED`. Use a client-side fallback when counting is unavailable. Token counting runs without generating a completion or contacting external providers.

## HTTP request logs

The server writes one JSON `http_request` event to standard error for each HTTP request that reaches the handler. Each event includes `service`, `method`, `route`, `status`, `duration_ms` and `request_id`. `route` uses a fixed endpoint name or `unmatched`. Local access denials add a `reason` code of `untrusted_host`, `duplicate_origin`, `origin_mismatch` or `invalid_fetch_site`. An interrupted handler records `handler_aborted` with status `0` if it sent no status. The event contains request metadata only.

For an HTTP 502 on a non-NPU chat profile, the request log includes a diagnostic `reason` and the numeric `upstream_status` when available. For example, the response code `OUTPUT_TOKEN_LIMIT` has the log reason `completion_limit_before_answer` when the provider reached its length limit before returning assistant content. Provider responses are omitted from the log. The reasons `request_canceled`, `upstream_timeout` and `upstream_transport_error` distinguish cancellation, timeouts and other transport failures.

Use the server-generated `X-Request-ID` response header to find the corresponding log entry. With Compose, view these events with `docker compose logs models-configurator`.

## Model call history

Open **Model call history** from the status panel or visit http://127.0.0.1:8317/history. The table shows the start time (UTC), pinned model profile and provider, operation, result, HTTP status, duration, and reported input and output token counts. Duration starts when the adapter receives the request, after any queue wait. A dash marks an unavailable count. Scroll down or use **Load more** for earlier calls.

The **Duration and tokens** chart plots token count on the horizontal axis and call duration in milliseconds on the vertical axis. Select an operation and an available count (input, output, or total) to compare profiles. The total requires both counts. Each point represents one call with the selected count. The chart updates as earlier calls load and runs locally from an embedded Recharts bundle served under the panel URL, including behind an HTTPS reverse proxy.

Changing **Usage type** filters the table to calls of that operation, including earlier calls as they load. Use **Filter table by usage type** to apply the current selection or show all calls again. Calls without token counts still appear in the table when their operation matches.

The manager records chat, embedding, decision, and BGE-M3 calls after they reach the adapter. Refusals and failures appear in the table. Token budget checks, provider probes, invalid requests, and requests rejected or canceled while waiting are excluded. When available, the manager records counts reported by Ollama, the compatible provider, or the local runtime. Embedding and BGE-M3 calls have an input count when available. Older records and workers without counts show a dash. History stores only operational metadata and token counts. Trusted clients with network access can read it.

For programmatic access, use `GET /history.json`. Each record may include `input_tokens` and `output_tokens`. The response returns up to 50 calls in descending record order in `calls`. If it contains `next_before`, pass it as `?before=<next_before>` to get older calls.

The most recent 10,000 records are available across restarts. Compose stores them in the `model_history` volume, which survives container replacement. On the host, the default is `logs/model-history.jsonl` relative to the working directory. Set `MODELS_HISTORY_PATH` to use a different file. Each manager process needs its own file. After startup, write failures are logged and inference responses remain available.

### Clear model call history

`models-configurator history clear` moves the entire history file into a private backup directory next to the original and prints the backup path. The manager starts with empty history on its next launch. If history is already empty, the command succeeds without creating a backup. The command uses a file lock shared with the manager to prevent clearing while the manager is writing history. Native CLI clearing is available on Linux, macOS, DragonFly BSD, FreeBSD, NetBSD, and OpenBSD.

For Docker Compose, first rebuild and recreate the manager if you are upgrading from a version without this command. Use the same Compose project, files, and environment as the running manager.

```bash
docker compose stop models-configurator &&
  docker compose run --rm --no-deps models-configurator history clear &&
  docker compose start models-configurator
```

For a native launch, stop the manager and run `models-configurator history clear` from its working directory with the same `MODELS_HISTORY_PATH`, if set. When running from source, use `go run ./cmd/models-configurator history clear`. Then start the manager again.

## Concurrent requests

The manager runs one inference or token count request at a time by default. To allow two independent runtimes to work at once, set the following in the manager's private `.env` and apply it with `docker compose up -d models-configurator`. For a native launch, export the variable before starting the server.

```dotenv
MODELS_MAX_PARALLEL_REQUESTS=2
```

Choose a positive integer that your hardware and providers can sustain. Each OpenVINO runtime socket serves one request at a time even if several profiles point to it. A request for a free runtime can proceed while another waits for its socket. Queue wait and provider execution each have a two-minute limit. A shorter caller deadline still applies. Disconnecting cancels queued work.

### Scheduling and groups

Open **Request queue** at [`/queue`](http://127.0.0.1:8317/queue) to see running and waiting requests. The operator can change category priorities for new calls without a restart. The manager stores them in a separate file named by appending `.priorities.json` to the history path. The file must be writable by the service. The panel reads `GET /api/queue` and saves the full `priorities` map as JSON with `PUT /api/queue/priorities`.

- Embeddings and BGE encoding always have priority 100. Other categories start at 1–99 and gain one point per second of waiting, up to 99. A steady stream of embeddings may delay other work. Running calls are never preempted. The highest eligible score wins, with ties in arrival order.
- Up to 128 requests can wait. At 120 waiting, only priorities 80 and above are admitted. At 126, only embeddings can join. Capacity errors return HTTP 429.
- Send `X-Request-Category` from the panel's category list for the corresponding model role and optionally `X-Request-Source`, for example `project-creator`. Without a category the role default applies and `X-Request-Priority` can override it for non-embedding calls. Keep all metadata free of user content.
- For a multi-call operation, select the full model ID once. Send it in every body with the same random `X-Request-Group` (32 lowercase hex characters or a lowercase UUID), including retries, token probes and split batches. A different profile returns HTTP 409. Each manager retains up to 16,384 bindings for one hour after the last call or until restart. The caller must retain the original profile throughout the operation, including across restarts. Other groups can run between batches.
- Statistics cover the last 10,000 calls since startup, including token probes. Queue failures count toward waiting time only. Token totals include reported counts. History records dispatched inference separately, including category, group, source, effective priority and wait time.

## Intel NPU

Run the OpenVINO worker in Docker or on the host and select its pinned generation profile from any trusted manager client. An existing Project Creator export can be mounted read-only. A fresh installation can fetch the pinned Qwen snapshot from Hugging Face and export it offline. [NPU setup](docs/npu.md) · [Prepare a model](docs/npu-model.md)

[Run BGE-M3 on Intel Arc](docs/bge-arc.md) for dense embeddings and optional sparse and ColBERT representations.

Run `go test -race ./...`, `go vet ./...`, `python3 -m unittest discover -s runtime/npu` and `python3 -m unittest discover -s tests` for deterministic checks.

### Rebuild the history chart

The checked-in bundle lets Go and Docker builds serve the chart offline. To update it after changing the chart source, use Node.js 26 and Bun 1.4.4.

```bash
cd frontend
bun install --frozen-lockfile
bun run format:check
bun run typecheck
bun run test
bun run build
```

Commit the regenerated bundle and third-party notices in `internal/status/chart/`. CI verifies that both match the sources and lockfile.
