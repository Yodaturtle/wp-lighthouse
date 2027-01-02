import { tr, locale } from './i18n.js';
const dateTime = new Intl.DateTimeFormat(locale, { dateStyle: 'medium', timeStyle: 'short' });
const dateTimeSec = new Intl.DateTimeFormat(locale, { dateStyle: 'medium', timeStyle: 'medium' });

export function fmtDate(ts, seconds = false) {
  if (!ts) return '–';
  return (seconds ? dateTimeSec : dateTime).format(new Date(ts * 1000));
}

/** A label with a count at its end, without the count when there is nothing to count. */
export const noZero = (label) => label.replace(/\s*\(0\)$/, '');

export function fmtAgo(ts) {
  if (!ts) return tr('format.never');
  const diff = Math.max(0, Date.now() / 1000 - ts);
  if (diff < 90) return tr('format.just_now');
  if (diff < 3600) return tr('format.minutes_ago', { round: Math.round(diff / 60) });
  if (diff < 86400) return tr('format.hours_ago', { round: Math.round(diff / 3600) });
  const days = Math.round(diff / 86400);
  return days === 1 ? tr('format.one_day_ago') : tr('format.days_ago', { days });
}

/** A number with a fixed count of decimals, written the way the language writes numbers. */
export const fmtNumber = (n, digits = 0) => Number(n).toLocaleString(locale, { minimumFractionDigits: digits, maximumFractionDigits: digits });

export function fmtSize(bytes) {
  bytes = Number(bytes) || 0;
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(0)} KB`;
  if (bytes < 1024 ** 3) return `${fmtNumber(bytes / 1024 / 1024, 1)} MB`;
  return `${fmtNumber(bytes / 1024 ** 3, 1)} GB`;
}

export const CAP_LABELS = {
  inventory: tr('common.inventory'),
  updates: tr('common.updates'),
  plugins: tr('format.manage_plugins'),
  login: tr('common.backend_login'),
  login_tech: tr('format.login_as_lighthouse'),
  settings: tr('common.settings'),
  content: tr('format.content_and_media'),
  users: tr('common.users'),
  embed: tr('format.embed_backend_beta'),
  staging: tr('format.staging_copies'),
  files: tr('format.files_access'),
  backup: tr('format.backup_access'),
  restore: tr('format.restore_access'),
  activity: tr('format.activity_access')
};

export const CHANNELS = [
  { value: 'stable', label: tr('common.stable') },
  { value: 'test', label: tr('common.test') }
];

export function channelLabel(v) {
  return v === 'test' ? tr('common.test') : tr('common.stable');
}

// foreign: delivered by another Lighthouse instance that manages the site as well.
export const SOURCE_LABELS = { repository: tr('common.repository'), wporg: 'WordPress.org', other: tr('format.other'), foreign: tr('format.other_instance') };

/** The site refuses the Lighthouse server itself. Visitors may get through all the same. */
const lockoutTexts = [tr('monitor.refused'), tr('monitor.no_route')];
export const lockedOut = (site) => site.http_state === 'down' && site.mode !== 'pull' && lockoutTexts.some((t) => (site.http_error || '').startsWith(t));

/** Status of a site as badge text and colour class. */
/** True when the primary instance of the site has not approved this instance yet. */
const notApproved = tr('command.not_approved');
export function awaitsApproval(site) {
  return (site.last_error || '') === notApproved;
}

/** True when the site ended the connection itself and said so. */
export function saidGoodbye(site) {
  return [tr('format.goodbye_unpaired'), tr('format.goodbye_removed')].includes(site.last_error || '');
}

export function siteStatus(site) {
  if (site.status === 'pending') return { text: tr('format.pairing_open'), kind: 'warn' };
  if (site.status === 'unconfirmed') return { text: tr('common.confirmation_pending'), kind: 'warn' };
  if (site.status === 'disconnected') return { text: tr('format.disconnected'), kind: 'error' };
  if (awaitsApproval(site)) return { text: tr('format.awaiting_approval'), kind: 'warn' };
  if (saidGoodbye(site)) return { text: tr('format.disconnected_on_site'), kind: 'error' };
  if (site.last_error) return { text: tr('common.unreachable'), kind: 'error' };
  if (lockedOut(site)) return { text: tr('common.no_access_site'), kind: 'error' };
  if (site.http_state === 'down') return site.mode === 'pull' ? { text: tr('format.poll_overdue'), kind: 'error' } : { text: tr('format.frontend_disturbed'), kind: 'error' };
  if (certExpiring(site)) return { text: tr('common.certificate_expiring'), kind: 'warn' };
  return { text: tr('format.connected'), kind: 'ok' };
}

/** True when the certificate of the public address expires within two weeks. */
export function certExpiring(site) {
  return site.cert_expires_at > 0 && site.cert_expires_at < Date.now() / 1000 + 14 * 86400;
}

const dateOnly = new Intl.DateTimeFormat(locale, { dateStyle: 'medium' });

export function fmtDay(ts) {
  return ts ? dateOnly.format(new Date(ts * 1000)) : '–';
}

export const JOB_STATUS = {
  queued: { text: tr('format.waiting'), kind: '' },
  running: { text: tr('common.running'), kind: 'info' },
  ok: { text: tr('common.state_done'), kind: 'ok' },
  failed: { text: tr('common.failed'), kind: 'error' },
  skipped: { text: tr('format.skipped'), kind: 'warn' },
  dismissed: { text: tr('common.dismissed'), kind: '' },
  cancelled: { text: tr('format.cancelled'), kind: 'warn' }
};

/** How a part of a job stands. now is in milliseconds, for the time a site still has to report back. */
export function partState(it, now = Date.now()) {
  if (it.answer_until) {
    const minutes = Math.ceil((it.answer_until - now / 1000) / 60);
    return { text: minutes > 0 ? tr('format.awaiting_minutes', { minutes }) : tr('format.awaiting_answer'), kind: 'info' };
  }
  return JOB_STATUS[it.status] || { text: it.status, kind: '' };
}

/** Security facts reported by the connector. "good" is the value that counts as unremarkable. */
export const SEVERITY = {
  high: { text: tr('common.high'), cls: 'error', rank: 0 },
  medium: { text: tr('common.medium'), cls: 'warn', rank: 1 },
  low: { text: tr('common.low'), cls: '', rank: 2 },
  // A recommendation: something Lighthouse cannot check itself. No finding, no severity.
  advice: { text: tr('common.recommendation'), cls: 'info', rank: 3 }
};
/** A finding that still needs a decision; recommendations are listed but do not count. */
export const isOpenFinding = (f) => !f.accepted && f.severity !== 'advice';

/** What was decided about a finding. All of them count as settled and show green, each with its own wording. */
export const DECISIONS = {
  accepted: { text: tr('format.risk_accepted'), done: tr('format.risk_accepted_done') },
  irrelevant: { text: tr('format.irrelevant'), done: tr('format.irrelevant_done') },
  intended: { text: tr('format.intended'), done: tr('format.intended_done') },
  confirmed: { text: tr('format.confirmed_manually'), done: tr('format.confirmed_done') }
};
export const decisionOf = (f) => (f.accepted ? f.decision || 'accepted' : '');

export function fmtCount(n) {
  if (n >= 1000000) return tr('format.millions_plus', { floor: Math.floor(n / 1000000) });
  if (n >= 1000) return `${fmtNumber(Math.floor(n / 1000) * 1000)}+`;
  return n > 0 ? `${n}+` : tr('format.under_ten');
}

/** Shortens a long group path at the front so that its end, the part that tells groups apart, stays visible. */
export function shortPath(path, max = 48) {
  if (!path || path.length <= max) return path;
  const parts = path.split('/');
  let out = parts.pop();
  while (parts.length && out.length + parts[parts.length - 1].length + 3 <= max) out = parts.pop() + '/' + out;
  return out.length + 2 <= max ? '…/' + out : '…' + out.slice(out.length - max + 1);
}

/** Formats a local timestamp of a site ("2026-11-20T17:07:04") without shifting the time zone. */
export function fmtSiteTime(iso) {
  const m = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})/.exec(iso || '');
  return m ? `${m[3]}.${m[2]}.${m[1]}, ${m[4]}:${m[5]}` : '–';
}

export const CONTENT_STATUS = {
  publish: { text: tr('common.published'), cls: 'ok' },
  future: { text: tr('format.scheduled'), cls: 'info' },
  draft: { text: tr('common.draft'), cls: '' },
  pending: { text: tr('common.pending'), cls: 'warn' },
  private: { text: tr('common.private'), cls: '' },
  trash: { text: tr('common.trash'), cls: 'error' }
};

/** The product is always called the same; the name of the instance is the administrator's choice and follows it. */
export const PRODUCT = 'WP Lighthouse';
export const instanceName = (name) => {
  const n = (name || '').trim();
  return /^(wp[ -]?)?lighthouse$/i.test(n) ? '' : n;
};

// Punycode (RFC 3492) back to readable text.
function fromPunycode(input) {
  const base = 36;
  const out = [];
  const cut = input.lastIndexOf('-');
  if (cut > 0) for (const ch of input.slice(0, cut)) out.push(ch.codePointAt(0));
  let pos = cut > 0 ? cut + 1 : 0;
  let n = 128;
  let i = 0;
  let bias = 72;
  while (pos < input.length) {
    const before = i;
    let weight = 1;
    for (let k = base; ; k += base) {
      if (pos >= input.length) throw new Error('truncated');
      const c = input.charCodeAt(pos++);
      const digit = c >= 48 && c < 58 ? c - 22 : c >= 97 && c < 123 ? c - 97 : c >= 65 && c < 91 ? c - 65 : base;
      if (digit >= base) throw new Error('invalid');
      i += digit * weight;
      const t = k <= bias ? 1 : k >= bias + 26 ? 26 : k - bias;
      if (digit < t) break;
      weight *= base - t;
    }
    const length = out.length + 1;
    let delta = before === 0 ? Math.floor((i - before) / 700) : (i - before) >> 1;
    delta += Math.floor(delta / length);
    let k = 0;
    while (delta > 455) {
      delta = Math.floor(delta / 35);
      k += base;
    }
    bias = k + Math.floor((36 * delta) / (delta + 38));
    n += Math.floor(i / length);
    i %= length;
    out.splice(i++, 0, n);
  }
  return String.fromCodePoint(...out);
}

// Addresses are stored in the spelling used on the wire (xn--…); people read the one with umlauts.
export function readableUrl(url) {
  const m = /^(https?:\/\/)?([^/]*)(.*)$/i.exec(String(url || ''));
  if (!m || !/xn--/i.test(m[2])) return String(url || '');
  const host = m[2]
    .split('.')
    .map((label) => {
      if (!/^xn--/i.test(label)) return label;
      try {
        return fromPunycode(label.slice(4));
      } catch {
        return label;
      }
    })
    .join('.');
  return (m[1] || '') + host + m[3];
}

// A link a site reports about itself (to a page, to a file) is only offered if it leads to
// that site. A site that was taken over could otherwise send whoever clicks it anywhere.
/** An address from outside as a link target: only ordinary web addresses, anything else is no link. */
export function webLink(link) {
  try {
    const target = new URL(link);
    return target.protocol === 'https:' || target.protocol === 'http:' ? target.href : '';
  } catch {
    return '';
  }
}

export function siteLink(link, siteUrl) {
  try {
    const target = new URL(link);
    const home = new URL(siteUrl);
    const host = (h) => h.toLowerCase().replace(/^www\./, '');
    return (target.protocol === 'https:' || target.protocol === 'http:') && host(target.hostname) === host(home.hostname) ? target.href : '';
  } catch {
    return '';
  }
}

/** Findings of the file check, by key; exceptions apply to them. */
/** How Lighthouse looks at a site from outside. */
export const PROBE_MODES = [
  { value: '', label: tr('common.as_in_settings') },
  { value: 'standard', label: tr('common.standard'), hint: tr('common.probe_standard_hint') },
  { value: 'gentle', label: tr('common.gentle'), hint: tr('common.probe_gentle_hint') },
  { value: 'off', label: tr('common.off') }
];

export const FILE_FINDINGS = {
  core_modified: tr('format.core_files_modified'),
  core_unknown: tr('format.unknown_code_in_wordpress'),
  uploads_php: tr('format.code_in_uploads')
};

/** Since when a version runs: the time the files were written where the site says it, otherwise the inventory that showed it. */
export const periodSince = (p) => (p.files_at ? fmtDate(p.files_at) : p.baseline ? tr('plugin_history.before', { at: fmtDate(p.seen_at) }) : tr('plugin_history.seen', { at: fmtDate(p.seen_at) }));
/** How the time of periodSince was found. */
export const periodSinceTitle = (p) =>
  p.files_at ? tr('plugin_history.title_files', { at: fmtDate(p.seen_at) }) : p.baseline ? tr('plugin_history.title_baseline') : p.after_at ? tr('plugin_history.title_between', { after: fmtDate(p.after_at), at: fmtDate(p.seen_at) }) : tr('plugin_history.title_seen');

// True when version v is older than min; an unknown version counts as older.
export const olderThan = (v, min) => (v || '0').localeCompare(min, undefined, { numeric: true }) < 0;

// What a notification is about, and how urgent it is.
export const NOTE_EVENTS = {
  job_failed: tr('notifications.event_job_failed'),
  auto: tr('notifications.event_auto'),
  reach: tr('notifications.event_reach'),
  findings: tr('notifications.event_findings'),
  comments: tr('notifications.event_comments'),
  advisory: tr('notifications.event_advisory'),
  site_change: tr('notifications.event_site_change'),
  site_mail: tr('notifications.event_site_mail'),
  site_activity: tr('notifications.event_site_activity')
};
export const NOTE_LEVELS = { info: tr('notifications.level_info'), ok: tr('notifications.level_ok'), warn: tr('notifications.level_warn'), error: tr('notifications.level_error') };
