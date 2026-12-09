(() => {
  const get = (id) => document.getElementById(id);
  const { api, error } = get("queue").dataset;
  const labels = JSON.parse(get("labels").textContent);
  const label = (code) => Object.hasOwn(labels, code) ? labels[code] : code;
  const form = get("priorities");
  const fields = get("fields");
  const feedback = get("feedback");
  const save = get("save");
  const inputs = new Map();
  let revision = 0;

  function row(values) {
    const tr = document.createElement("tr");
    for (const value of values) {
      const cell = document.createElement("td");
      cell.textContent = value == null || value === "" ? "—" : String(value);
      tr.append(cell);
    }
    return tr;
  }

  function showRequests(requests) {
    get("active-table").hidden = !requests.length;
    get("empty").hidden = !!requests.length;
    get("requests").replaceChildren(...requests.map((r) => {
      const tr = row([label(r.state), r.model, label(r.operation), label(r.category),
        r.source, r.group, r.priority, r.wait_ms, r.state === "running" ? r.duration_ms : null]);
      tr.children[0].className = r.state;
      return tr;
    }));
  }

  function showStats(stats) {
    get("stats-table").hidden = !stats.length;
    get("no-stats").hidden = !!stats.length;
    get("stats").replaceChildren(...stats.map((s) => row([
      label(s.category), s.count, s.errors, s.canceled, s.active_groups,
      s.avg_wait_ms, s.p95_wait_ms, s.avg_duration_ms, s.p95_duration_ms,
      s.input_tokens, s.output_tokens,
    ])));
  }

  function showPriorities(priorities) {
    for (const [category, value] of Object.entries(priorities).sort((a, b) => b[1] - a[1])) {
      let input = inputs.get(category);
      if (!input) {
        const field = document.createElement("label");
        input = document.createElement("input");
        input.type = "number";
        input.name = category;
        input.readOnly = value === 100;
        if (!input.readOnly) {
          input.min = "1";
          input.max = "99";
          input.required = true;
        }
        field.append(label(category), input);
        fields.append(field);
        inputs.set(category, input);
      }
      // A refresh may update other categories without replacing an unfinished edit.
      if (input.value === input.defaultValue) input.value = String(value);
      input.defaultValue = String(value);
    }
    form.hidden = false;
  }

  async function refresh() {
    const started = revision;
    try {
      const response = await fetch(api, { cache: "no-store" });
      if (!response.ok) throw new Error();
      const data = await response.json();
      showRequests(data.requests ?? []);
      showStats(data.stats ?? []);
      if (started === revision && !fields.disabled) showPriorities(data.priorities);
      get("checked").textContent = new Date().toLocaleTimeString(document.documentElement.lang);
      get("notice").textContent = "";
    } catch {
      get("notice").className = "error";
      get("notice").textContent = error;
    } finally {
      setTimeout(refresh, 2000);
    }
  }

  async function saveHeaders() {
    const headers = { "Content-Type": "application/json" };
    const cookie = () => document.cookie.match(/(?:^|;\s*)XSRF-TOKEN=([^;]+)/)?.[1];
    // Like Swagger, support the portal's CSRF cookie when mounted behind its proxy.
    if (!cookie() && new URL(api, document.baseURI).pathname !== "/api/queue") {
      await fetch("/login", { cache: "no-store", redirect: "manual" })
        .then((response) => response.body?.cancel())
        .catch(() => undefined);
    }
    const token = cookie();
    if (token) headers["X-XSRF-TOKEN"] = token;
    return headers;
  }

  form.addEventListener("input", () => {
    save.disabled = false;
    feedback.textContent = "";
  });

  form.addEventListener("submit", async (event) => {
    event.preventDefault();
    if (save.disabled) return;
    save.disabled = fields.disabled = true;
    const priorities = {};
    for (const [category, input] of inputs) priorities[category] = Number(input.value);
    try {
      const response = await fetch(api + "/priorities", {
        method: "PUT",
        headers: await saveHeaders(),
        mode: "same-origin",
        redirect: "error",
        body: JSON.stringify({ priorities }),
      });
      if (!response.ok) throw new Error();
      revision++;
      for (const input of inputs.values()) input.defaultValue = input.value;
      feedback.className = "";
      feedback.textContent = form.dataset.saved;
    } catch {
      save.disabled = false;
      feedback.className = "error";
      feedback.textContent = form.dataset.error;
    } finally {
      fields.disabled = false;
    }
  });

  refresh();
})();
