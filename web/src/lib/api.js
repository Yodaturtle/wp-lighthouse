import { tr, txt, localize } from './i18n.js';
// Thin wrapper around fetch: JSON, uniform errors and the "fresh authentication" flow for
// sensitive actions. The server tells requests of this page from those of other sites by the
// headers the browser adds.

let stepUpHandler = null;

/** Registers the function that asks the user to authenticate again. It resolves to true on success. */
export function onStepUp(handler) {
  stepUpHandler = handler;
}

export class ApiError extends Error {
  constructor(status, code, message) {
    super(message);
    this.status = status;
    this.code = code;
  }
}

export async function api(method, path, body, opts = {}) {
  const init = { method, headers: {}, credentials: 'same-origin' };
  if (body instanceof FormData) {
    init.body = body;
  } else if (body instanceof Blob) {
    init.headers['Content-Type'] = 'application/octet-stream';
    init.body = body;
  } else if (body !== undefined && body !== null) {
    init.headers['Content-Type'] = 'application/json';
    init.body = JSON.stringify(body);
  } else if (method !== 'GET') {
    init.headers['Content-Type'] = 'application/json';
    init.body = '{}';
  }

  let res;
  try {
    res = await fetch(path, init);
  } catch {
    throw new ApiError(0, 'NETWORK', tr('api.unreachable'));
  }
  const text = await res.text();
  let data = null;
  try {
    data = text ? localize(JSON.parse(text)) : null;
  } catch {
    data = null;
  }
  if (!res.ok) {
    const code = data?.error?.code || 'ERROR';
    // The server names its texts by key; the interface renders them from its own language pack.
    const err = data?.error;
    let message = err?.key ? txt('@' + err.key + (err.params ? ' ' + JSON.stringify(err.params) : '')) : err?.message || tr('common.unexpected_error');
    if (err?.key && err.detail) message += ` (${err.detail})`;
    if (code === 'STEPUP_REQUIRED' && stepUpHandler && !opts.retried) {
      if (await stepUpHandler()) return api(method, path, body, { ...opts, retried: true });
      throw new ApiError(res.status, 'STEPUP_CANCELLED', tr('api.not_confirmed'));
    }
    // Only a missing session ends the visit; a wrong password or code in a dialog is an ordinary error.
    if (code === 'UNAUTHENTICATED' && !opts.quiet) window.dispatchEvent(new CustomEvent('lh-unauthenticated'));
    // The account has to set up its second factor first: the interface shows the set-up instead.
    if (code === 'SECOND_FACTOR_REQUIRED') window.dispatchEvent(new CustomEvent('lh-factor-required'));
    throw new ApiError(res.status, code, message);
  }
  return data;
}

export const get = (path, opts) => api('GET', path, undefined, opts);
export const post = (path, body) => api('POST', path, body);
export const put = (path, body) => api('PUT', path, body);
export const patch = (path, body) => api('PATCH', path, body);
export const del = (path) => api('DELETE', path);

/**
 * Sends a request whose answer is a file and saves it in the browser under the name the
 * server gives. Errors come back as ApiError like for any other request.
 */
export async function download(method, path, body) {
  const init = { method, headers: {}, credentials: 'same-origin' };
  if (body !== undefined && body !== null) {
    init.headers['Content-Type'] = 'application/json';
    init.body = JSON.stringify(body);
  }
  let res;
  try {
    res = await fetch(path, init);
  } catch {
    throw new ApiError(0, 'NETWORK', tr('api.unreachable'));
  }
  if (!res.ok) {
    let err = null;
    try {
      err = localize(JSON.parse(await res.text()))?.error;
    } catch {
      err = null;
    }
    const message = err?.key ? txt('@' + err.key + (err.params ? ' ' + JSON.stringify(err.params) : '')) : err?.message || tr('common.unexpected_error');
    throw new ApiError(res.status, err?.code || 'ERROR', message);
  }
  const blob = await res.blob();
  const name = /filename="([^"]+)"/.exec(res.headers.get('Content-Disposition') || '')?.[1] || 'download';
  const url = URL.createObjectURL(blob);
  const a = document.createElement('a');
  a.href = url;
  a.download = name;
  document.body.appendChild(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(url), 60000);
  return name;
}
