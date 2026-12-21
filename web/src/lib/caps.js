// The modules a Lighthouse instance may use on a site, apart from the inventory, and how they
// depend on each other.

// Restoring goes with backing up: both are one module under the name of the backup.
export const REQUESTABLE_CAPS = ['updates', 'plugins', 'settings', 'content', 'users', 'login', 'login_tech', 'embed', 'staging', 'files', 'backup', 'activity'];

// Modules that build on the backend sign-in.
const NEEDS_LOGIN = ['login_tech', 'embed'];

/** The modules after one of them was switched: dependants pull the sign-in in or fall with it. */
export function toggleCap(caps, cap) {
  let next = caps.includes(cap) ? caps.filter((c) => c !== cap) : [...caps, cap];
  if (NEEDS_LOGIN.includes(cap) && next.includes(cap) && !next.includes('login')) next = [...next, 'login'];
  if (cap === 'login' && !next.includes('login')) next = next.filter((c) => !NEEDS_LOGIN.includes(c));
  return withRestore(next);
}

/** Restoring follows backing up. */
function withRestore(caps) {
  const rest = caps.filter((c) => c !== 'restore');
  return rest.includes('backup') ? [...rest, 'restore'] : rest;
}

/** The modules as they are shown: restoring is part of backing up. */
export function shownCaps(caps) {
  return (caps || []).filter((c) => c !== 'restore' || !caps.includes('backup'));
}

/** Adds the sign-in where a module needs it. */
export function settleCaps(caps) {
  return withRestore(NEEDS_LOGIN.some((c) => caps.includes(c)) && !caps.includes('login') ? [...caps, 'login'] : caps);
}
