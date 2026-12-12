// Passkeys in the browser: turning the server's options into what navigator.credentials
// expects and the browser's answer into JSON. Newer browsers bring both conversions along;
// the manual path covers the others.

import { tr } from './i18n.js';

const fromB64 = (text) => {
  const pad = text.replace(/-/g, '+').replace(/_/g, '/');
  const bin = atob(pad + '='.repeat((4 - (pad.length % 4)) % 4));
  return Uint8Array.from(bin, (ch) => ch.charCodeAt(0));
};

const toB64 = (buffer) => {
  let bin = '';
  for (const byte of new Uint8Array(buffer)) bin += String.fromCharCode(byte);
  return btoa(bin).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
};

export const passkeysSupported = () => typeof window !== 'undefined' && !!window.PublicKeyCredential && !!navigator.credentials;

// Whether the browser can offer passkeys in the name field without a click.
export async function autofillSupported() {
  try {
    return passkeysSupported() && !!(await window.PublicKeyCredential.isConditionalMediationAvailable?.());
  } catch {
    return false;
  }
}

function createOptions(json) {
  if (window.PublicKeyCredential.parseCreationOptionsFromJSON) return window.PublicKeyCredential.parseCreationOptionsFromJSON(json);
  return {
    ...json,
    challenge: fromB64(json.challenge),
    user: { ...json.user, id: fromB64(json.user.id) },
    excludeCredentials: (json.excludeCredentials || []).map((c) => ({ ...c, id: fromB64(c.id) }))
  };
}

function requestOptions(json) {
  if (window.PublicKeyCredential.parseRequestOptionsFromJSON) return window.PublicKeyCredential.parseRequestOptionsFromJSON(json);
  return { ...json, challenge: fromB64(json.challenge), allowCredentials: (json.allowCredentials || []).map((c) => ({ ...c, id: fromB64(c.id) })) };
}

function answer(cred) {
  if (typeof cred.toJSON === 'function') return cred.toJSON();
  const r = cred.response;
  const response = { clientDataJSON: toB64(r.clientDataJSON) };
  if (r.attestationObject) {
    response.attestationObject = toB64(r.attestationObject);
    response.transports = r.getTransports?.() || [];
  } else {
    response.authenticatorData = toB64(r.authenticatorData);
    response.signature = toB64(r.signature);
    if (r.userHandle) response.userHandle = toB64(r.userHandle);
  }
  return { id: cred.id, rawId: toB64(cred.rawId), type: cred.type, authenticatorAttachment: cred.authenticatorAttachment || undefined, clientExtensionResults: cred.getClientExtensionResults?.() || {}, response };
}

// createPasskey lets the device or password manager create a passkey.
export async function createPasskey(options) {
  return answer(await navigator.credentials.create({ publicKey: createOptions(options.publicKey) }));
}

// usePasskey asks for a signature. With autofill the request waits in the background until
// the person picks a passkey offered in the name field; signal ends the wait.
export async function usePasskey(options, { autofill = false, signal } = {}) {
  const request = { publicKey: requestOptions(options.publicKey), signal };
  if (autofill) request.mediation = 'conditional';
  return answer(await navigator.credentials.get(request));
}

// A passkey belongs to one address. Whether the open page is part of the domain the options name.
export function passkeyHere(options) {
  const id = options?.publicKey?.rpId;
  const host = window.location.hostname;
  return !id || host === id || host.endsWith('.' + id);
}

// The browser refused the request because the open page lies under another address.
export const passkeyElsewhere = (err) => err?.name === 'SecurityError';

// What to show for a failed passkey request: the browser's own texts are not shown.
export function passkeyMessage(err, fallback) {
  if (passkeyElsewhere(err)) return tr('common.passkey_other_address');
  return typeof err?.code === 'string' ? err.message || fallback : fallback;
}

// The person closed the prompt or another request took over: nothing to report.
export const passkeyCancelled = (err) => err?.name === 'NotAllowedError' || err?.name === 'AbortError';
