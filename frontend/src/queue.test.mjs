import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { test } from 'node:test';
import { runInNewContext } from 'node:vm';

function openQueue(snapshot) {
  function element() {
    return {
      dataset: {},
      children: [],
      append(...items) {
        this.children.push(...items);
      },
      replaceChildren(...items) {
        this.children = items;
      },
      addEventListener(type, handler) {
        this[type] = handler;
      },
    };
  }
  const nodes = {};
  const get = (id) => {
    nodes[id] ??= element();
    return nodes[id];
  };
  get('queue').dataset = { api: '/models/api/queue', error: 'offline' };
  get('labels').textContent = JSON.stringify({ running: 'Running', chat: 'Chat' });
  get('priorities').dataset = { saved: 'saved', error: 'rejected' };
  const writes = [];
  const document = {
    getElementById: get,
    createElement: element,
    documentElement: { lang: 'en' },
    baseURI: 'https://portal.example/models/queue',
    cookie: '',
  };
  let refresh;
  let ok = true;
  const script = readFileSync(new URL('../../internal/status/queue.js', import.meta.url), 'utf8');
  runInNewContext(script, {
    document,
    URL,
    fetch: async (url, options) => {
      if (url === '/login') document.cookie = 'XSRF-TOKEN=initialized';
      else if (options.method === 'PUT')
        writes.push([url, JSON.parse(options.body), options.headers['X-XSRF-TOKEN']]);
      else assert.equal(url, '/models/api/queue');
      return { ok, json: async () => snapshot };
    },
    setTimeout: (callback) => {
      refresh = callback;
    },
  });
  return {
    get,
    writes,
    refresh: () => refresh(),
    setOnline(value) {
      ok = value;
    },
  };
}

test('polling preserves edits, submission includes locked priorities and errors allow retry', async () => {
  const snapshot = {
    priorities: { embeddings: 100, chat: 25 },
    requests: [{ state: 'running', category: 'chat', group: 'g1', model: 'm', priority: 25 }],
    stats: [{ category: 'chat', count: 8, p95_wait_ms: 37, active_groups: 2 }],
  };
  const page = openQueue(snapshot);
  await new Promise(setImmediate);
  const { get } = page;
  const values = (id) => get(id).children[0].children.map((cell) => cell.textContent);
  assert.ok(values('requests').includes('g1'));
  assert.ok(values('requests').includes('Running'));
  assert.ok(values('stats').includes('37'));
  const [locked, editable] = get('fields').children.map((label) => label.children.at(-1));
  assert.equal(locked.readOnly, true);
  assert.equal(editable.max, '99');
  assert.equal(editable.min, '1');
  editable.value = '66';
  get('priorities').input();
  snapshot.requests = [];
  await page.refresh();
  assert.equal(get('fields').children[1].children.at(-1).value, '66');
  assert.equal(get('requests').children.length, 0);
  page.setOnline(false);
  await get('priorities').submit({ preventDefault() {} });
  assert.equal(get('feedback').textContent, 'rejected');
  page.setOnline(true);
  await get('priorities').submit({ preventDefault() {} });
  assert.equal(get('feedback').textContent, 'saved');
  assert.deepEqual(page.writes[1], [
    '/models/api/queue/priorities',
    { priorities: { embeddings: 100, chat: 66 } },
    'initialized',
  ]);
});
