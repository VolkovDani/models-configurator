const apiRoot = new URL("../", document.baseURI);
const apiPath = apiRoot.pathname + "v1/";
let csrfBootstrap;

function csrfCookie() {
  return document.cookie.match(/(?:^|;\s*)XSRF-TOKEN=([^;]+)/)?.[1];
}

async function addCSRFToken(request) {
  const method = (request.method ?? "GET").toUpperCase();
  const target = new URL(request.url, document.baseURI);
  if (
    ["GET", "HEAD", "OPTIONS", "TRACE"].includes(method) ||
    target.origin !== apiRoot.origin ||
    !target.pathname.startsWith(apiPath)
  ) {
    return request;
  }

  let token = csrfCookie();
  if (!token && apiRoot.pathname !== "/") {
    // A login route can provide the cookie for a mounted panel.
    csrfBootstrap ??= fetch("/login", { cache: "no-store", redirect: "manual" })
      .then((response) => response.body?.cancel())
      .catch(() => undefined)
      .finally(() => {
        csrfBootstrap = undefined;
      });
    await csrfBootstrap;
    token = csrfCookie();
  }
  if (token) {
    request.headers["X-XSRF-TOKEN"] = token;
    request.redirect = "error";
  }
  return request;
}

SwaggerUIBundle({
  url: new URL("../openapi.json", document.baseURI).href,
  dom_id: "#swagger-ui",
  deepLinking: true,
  queryConfigEnabled: false,
  requestInterceptor: addCSRFToken,
  showMutatedRequest: false,
  validatorUrl: null,
});
