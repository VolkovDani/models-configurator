# Local decision models

[Русская версия](decision-models.ru.md)

Configure a model with role `decision` to expose `POST /v1/decisions`. The manager supports local Ollama 0.40.16 decision models pinned by the digest reported by `/api/tags` and D3 through vLLM with an operator-configured Hugging Face commit SHA or artifact digest. Project Creator supplies the question, interprets the returned model scores and owns review policy.

## Start a local Ollama runtime

The base Compose file includes an opt-in CPU profile. To use Intel Arc, use Docker Compose 2.24.4 or later, add `compose.ollama-arc.yml` to the files already in your configuration and enable the `arc` profile. The example below is for an installation with the base file only.

```bash
export COMPOSE_FILE=compose.yml:compose.ollama-arc.yml
export COMPOSE_PROFILES=arc
export MODELS_OLLAMA_DRI_DEVICE=/dev/dri/renderD128
export MODELS_OLLAMA_RENDER_GID=$(stat -c %g "$MODELS_OLLAMA_DRI_DEVICE")
docker compose up -d --build ollama
docker compose exec ollama ollama pull d3:4b
```

Use the render node that belongs to your Intel GPU. Save the settings in the manager's private `.env` when using Project Creator's linked CLI. For CPU, use the base file and the `cpu` profile. The Ollama service uses a private runtime network and its own persistent model volume. For an existing pinned installation, verify the digest after the runtime starts with the imported weights. A tag alone cannot establish identity.

Add a profile to the existing `models` array in the manager's `models.json`.

```json
{"name":"d3-review","provider":"ollama","base_url":"http://ollama:11434","model":"d3:4b","role":"decision","digest":"<full verified Ollama digest>"}
```

Start or recreate the manager with `docker compose up -d --build --force-recreate models-configurator` and obtain the full decision profile ID from `GET /v1/models`. To use Laya, add a separate entry with model `laya:322m-multilingual-bf16` and its exact digest.

## Serve D3 with local vLLM

This Linux example uses a native manager and vLLM 0.34.0 on the same host, Bash and jq. On a connected staging machine, prepare a vLLM build compatible with the target device and a complete reviewed D3 snapshot, including weights, tokenizer and configuration. Serve the model directory read-only. [Example pinned D3-mini (4B) revision](https://huggingface.co/vllm-sr/d3-mini/tree/df99bf4ca4418bc6908ee68e9b7479af1f3b8800) · [vLLM 0.34.0 decision protocol](https://docs.vllm.ai/en/v0.34.0/models/structured_decisions_models/)

Transfer an exact copy of the selected commit snapshot to the offline host. Start the server from that directory in the first terminal.

```bash
export D3_DIR=/srv/models/d3-mini
HF_HUB_OFFLINE=1 VLLM_NO_USAGE_STATS=1 vllm serve "$D3_DIR" \
  --served-model-name d3-mini --host 127.0.0.1 --port 8000
```

In a second terminal, create a separate example configuration and run the manager from its source directory. For an existing installation, add the entry to its current `models` array. Set `revision` to the full Hugging Face commit SHA (40 lowercase hexadecimal characters). The example uses the snapshot linked above. When deploying another snapshot, update the revision and select the new profile ID in your client.

```bash
export D3_REVISION=df99bf4ca4418bc6908ee68e9b7479af1f3b8800
jq -n --arg revision "$D3_REVISION" '{models:[{name:"d3-local",provider:"vllm",
  base_url:"http://127.0.0.1:8000/v1",model:"d3-mini",role:"decision",revision:$revision}]}' > models.vllm.local.json
go run ./cmd/models-configurator -config models.vllm.local.json
```

The status panel checks the served name with `GET /v1/models`. This metadata confirms name availability only. The operator verifies the deployed files. If vLLM requires authentication, add `"key_env":"VLLM_API_KEY"` to the profile and pass the key in the manager environment. For Compose, use a private network and an address reachable from the manager container.

In a third terminal, submit a public example. This checks the profile ID, revision, complete set of options and presence of token counts. The response includes the model’s selected option.

```bash
set -o pipefail
export D3_REVISION=df99bf4ca4418bc6908ee68e9b7479af1f3b8800
manager_api=http://127.0.0.1:8317/v1
profile_id=$(curl -fsS "$manager_api/models" | jq -er '.data[] | select(.provider=="vllm" and .model=="d3-mini" and .role=="decision") | .id')
jq -n --arg model "$profile_id" \
  '{model:$model,state:"Water freezes at zero degrees Celsius at standard pressure.",
    question:{type:"choice",instructions:"Which subject does the statement describe?",
      criteria:{physics:"A physical property",history:"A historical event"}}}' |
  curl -fsS "$manager_api/decisions" -H 'Content-Type: application/json' --data-binary @- |
  jq -e --arg model "$profile_id" --arg revision "$D3_REVISION" \
    'select(.model==$model and .revision==$revision and .answer.type=="choice" and
      (.answer.probabilities | keys)==["history","physics"] and
      (.usage.input_tokens | type)=="number" and (.usage.output_tokens | type)=="number")'
```

The manager forwards one text state and a `choice` question with instructions and 2–255 nonempty criteria to `POST /v1/systemone`. An empty instruction selects the D3 default. An upstream JSON request over 64 KiB returns `input_limit`. Reserved D3 control tokens return `reserved_token`. The rendered prompt must fit the positive `max_model_len` advertised for the served name by vLLM’s `GET /v1/models`. An HTTP 400 rejection for an oversized rendered prompt is reported as a provider error. A successful D3 decision reports positive input tokens and zero output tokens. For chat and embeddings, use a separate vLLM profile with the corresponding role and an explicit `revision`. The Project Creator v0.2.0 decision client accepts only `ollama.` IDs. Using `vllm.` requires an updated client.

## Request a decision

Send one choice question with the immutable profile ID from the manager inventory in `model`. For a vLLM profile pinned by commit SHA, the ID suffices. If supplied, `revision` must match the configured SHA. Existing vLLM and Ollama profiles pinned by artifact digest require `digest` in the request as 64 lowercase hexadecimal characters.

```json
{"model":"<manager profile ID>","digest":"<verified artifact digest>","state":"Администратор может изменить лимит платежа.","question":{"type":"choice","instructions":"What does the text describe?","criteria":{"a":"A permission","b":"A response time"}}}
```

A successful response includes the profile ID, configured `revision` or `digest`, answer and token usage. An input rejected by a measured model guard instead returns the same identity with a `reason` such as `input_limit`, `reserved_token` or `outside_training_context`. Platform or provider failures use an HTTP error. Decision calls share the manager's inference queue. The distribution is a model output and needs review before it is used as a decision.
