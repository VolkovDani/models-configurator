import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { test } from 'node:test';
import { runInNewContext } from 'node:vm';

const initializer = readFileSync(
  new URL('../../internal/apidocs/swagger/swagger-initializer.js', import.meta.url),
  'utf8',
);
const origin = 'https://portal.example';
const panel = '/models-configurator';
const chat = '/v1/chat/completions';

function openDocs({ prefix = panel, cookie = '', fetch } = {}) {
  const document = { baseURI: `${origin}${prefix}/docs/`, cookie };
  let config;
  const captureConfig = (options) => {
    config = options;
  };
  runInNewContext(initializer, {
    document,
    fetch,
    URL,
    SwaggerUIBundle: captureConfig,
  });
  return { document, config };
}

test('Swagger sends the current BFF token only to its own API on unsafe requests', async () => {
  const { config, document } = openDocs({ cookie: 'OTHER=1; XSRF-TOKEN=csrf-example' });
  const post = (url) =>
    config.requestInterceptor({ url, method: 'post', headers: { Accept: 'application/json' } });

  const chatRequest = await post(panel + chat);
  assert.equal(chatRequest.headers['X-XSRF-TOKEN'], 'csrf-example');
  assert.equal(chatRequest.headers.Accept, 'application/json');
  assert.equal(chatRequest.redirect, 'error');
  assert.equal(config.showMutatedRequest, false);

  document.cookie = 'XSRF-TOKEN=rotated';
  assert.equal((await post(panel + chat)).headers['X-XSRF-TOKEN'], 'rotated');
  for (const url of [chat, `${panel}-other${chat}`, `https://other.example${panel}${chat}`]) {
    assert.equal((await post(url)).headers['X-XSRF-TOKEN'], undefined);
  }
  const get = await config.requestInterceptor({ url: `${panel}/v1/models`, headers: {} });
  assert.equal(get.headers['X-XSRF-TOKEN'], undefined);
});

test('Swagger initializes a missing BFF cookie once for concurrent requests', async () => {
  let requests = 0;
  const { config, document } = openDocs({
    fetch: async (url, options) => {
      requests++;
      assert.equal(url, '/login');
      assert.equal(options.redirect, 'manual');
      document.cookie = 'XSRF-TOKEN=initialized';
      return new Response(null);
    },
  });
  const post = () => config.requestInterceptor({ url: panel + chat, method: 'POST', headers: {} });
  const responses = await Promise.all([post(), post()]);
  assert.equal(requests, 1);
  assert.deepEqual(
    responses.map((response) => response.headers['X-XSRF-TOKEN']),
    ['initialized', 'initialized'],
  );
});

test('the standalone Swagger sends requests without a BFF cookie', async () => {
  const { config } = openDocs({ prefix: '', cookie: 'OTHER-XSRF-TOKEN=ignored' });
  const request = await config.requestInterceptor({ url: chat, method: 'POST', headers: {} });
  assert.equal(request.headers['X-XSRF-TOKEN'], undefined);
  assert.equal(request.redirect, undefined);
});

test('mounted Swagger keeps API requests working when the login bootstrap fails', async () => {
  const { config } = openDocs({
    fetch: async () => {
      throw new TypeError('login route unavailable');
    },
  });
  const request = { url: panel + chat, method: 'POST', headers: {} };
  assert.equal(await config.requestInterceptor(request), request);
  assert.equal(request.headers['X-XSRF-TOKEN'], undefined);
});
