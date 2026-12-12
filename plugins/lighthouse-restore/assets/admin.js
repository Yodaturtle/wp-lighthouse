/* WP Lighthouse Restore: choosing the backup, checking it and following the restore. */
(function () {
	'use strict';
	const L = window.LHR;
	const root = document.getElementById('lhr');
	if (!L || !root || !document.getElementById('lhr-source')) return;
	const T = L.texts;
	const $ = (id) => document.getElementById(id);
	const KEY = 'lhr-token';

	// Light or dark: the system decides until a choice is made here.
	const theme = () => {
		const saved = localStorage.getItem('lhr-theme');
		root.dataset.theme = saved || (matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light');
	};
	theme();
	$('lhr-theme').addEventListener('click', () => {
		localStorage.setItem('lhr-theme', root.dataset.theme === 'dark' ? 'light' : 'dark');
		theme();
	});

	const fmt = (text, ...values) => {
		let i = 0;
		return String(text).replace(/%(?:(\d+)\$)?([sd])/g, (m, pos) => {
			const v = values[pos ? Number(pos) - 1 : i++];
			return v === undefined ? '' : String(v);
		});
	};
	const size = (n) => {
		const units = ['B', 'KB', 'MB', 'GB', 'TB'];
		let i = 0;
		n = Number(n) || 0;
		while (n >= 1024 && i < units.length - 1) {
			n /= 1024;
			i++;
		}
		return (i ? n.toFixed(1).replace('.', ',') : n) + ' ' + units[i];
	};
	const notice = (text) => {
		const box = $('lhr-notice');
		box.textContent = text || '';
		box.hidden = !text;
	};
	const bar = (box, done, all, text) => {
		box.hidden = false;
		box.querySelector('.lhr-bar span').style.width = (all ? Math.min(100, (100 * done) / all) : 0) + '%';
		box.querySelector('p').textContent = text;
	};

	async function ajax(action, data, opts = {}) {
		const url = L.ajax + '?action=lhr_' + action + '&_ajax_nonce=' + encodeURIComponent(L.nonce) + (opts.query || '');
		const init = { method: 'POST', credentials: 'same-origin' };
		if (opts.body) {
			init.body = opts.body;
			init.headers = { 'Content-Type': 'application/octet-stream' };
		} else {
			const form = new FormData();
			for (const [k, v] of Object.entries(data || {})) form.append(k, v);
			init.body = form;
		}
		const res = await fetch(url, init);
		let out = null;
		try {
			out = await res.json();
		} catch {
			throw new Error(res.status + ' ' + res.statusText);
		}
		if (!out || !out.success) throw new Error(out?.data?.message || res.status + ' ' + res.statusText);
		return out.data;
	}

	// Tabs of the source.
	let tab = 'upload';
	root.querySelectorAll('.lhr-tab').forEach((b) =>
		b.addEventListener('click', () => {
			tab = b.dataset.tab;
			root.querySelectorAll('.lhr-tab').forEach((x) => x.classList.toggle('active', x === b));
			root.querySelectorAll('.lhr-pane').forEach((p) => (p.hidden = p.dataset.pane !== tab));
			if (tab === 'folder') loadCandidates();
		})
	);

	const busy = (on) => {
		['lhr-upload', 'lhr-pick', 'lhr-fetch', 'lhr-refresh'].forEach((id) => ($(id).disabled = on || !ready(id)));
		root.querySelectorAll('.lhr-tab').forEach((b) => (b.disabled = on));
	};
	const ready = (id) => {
		if (id === 'lhr-upload') return $('lhr-files').files.length > 0;
		if (id === 'lhr-pick') return !!root.querySelector('input[name="lhr-candidate"]:checked');
		if (id === 'lhr-fetch') return /^(https?|ftps?):\/\/\S+/i.test($('lhr-url').value.trim());
		return true;
	};
	$('lhr-files').addEventListener('change', () => busy(false));
	$('lhr-url').addEventListener('input', () => busy(false));

	async function loadCandidates() {
		const body = $('lhr-candidates').querySelector('tbody');
		try {
			const list = await ajax('candidates');
			body.textContent = '';
			if (!list.length) {
				const tr = body.insertRow();
				const td = tr.insertCell();
				td.colSpan = 4;
				td.className = 'lhr-muted';
				td.textContent = T.none;
			}
			for (const f of list) {
				const tr = body.insertRow();
				const radio = document.createElement('input');
				radio.type = 'radio';
				radio.name = 'lhr-candidate';
				radio.value = f.name;
				radio.addEventListener('change', () => busy(false));
				tr.insertCell().append(radio);
				tr.insertCell().textContent = f.name;
				tr.insertCell().textContent = size(f.size);
				tr.insertCell().textContent = new Date(f.time * 1000).toLocaleString();
				tr.addEventListener('click', (e) => {
					if (e.target !== radio) {
						radio.checked = true;
						busy(false);
					}
				});
			}
		} catch (err) {
			notice(err.message);
		}
		busy(false);
	}
	$('lhr-refresh').addEventListener('click', loadCandidates);

	const progress = $('lhr-source-progress');

	async function upload() {
		const files = [...$('lhr-files').files];
		const all = files.reduce((n, f) => n + f.size, 0);
		const start = await ajax('begin');
		const piece = Math.max(262144, Math.min(start.piece || L.piece, 8388608));
		let sent = 0;
		for (const file of files) {
			let offset = 0;
			while (offset < file.size) {
				const part = file.slice(offset, offset + piece);
				const q = '&name=' + encodeURIComponent(file.name) + '&offset=' + offset;
				offset = await ajax('upload', null, { body: part, query: q });
				bar(progress, sent + offset, all, fmt(T.uploading, size(sent + offset), size(all)));
			}
			sent += file.size;
		}
	}

	async function fetchLink() {
		await ajax('begin');
		let res = await ajax('fetch', { url: $('lhr-url').value.trim() });
		while (!res.done) {
			bar(progress, res.have, res.size, fmt(T.downloading, size(res.have), res.size ? size(res.size) : '…'));
			res = await ajax('fetch', { url: '' });
		}
	}

	async function pick() {
		await ajax('begin');
		await ajax('pick', { name: root.querySelector('input[name="lhr-candidate"]:checked').value });
	}

	async function prepare(source) {
		notice('');
		busy(true);
		try {
			await source();
			let joined = await ajax('join');
			while (!joined.done) {
				bar(progress, joined.have, joined.size, fmt(T.joining, size(joined.have), size(joined.size)));
				joined = await ajax('join');
			}
			bar(progress, 1, 1, T.checking);
			const facts = await ajax('inspect');
			show(facts);
			progress.hidden = true;
		} catch (err) {
			progress.hidden = true;
			notice(err.message);
		}
		busy(false);
	}
	$('lhr-upload').addEventListener('click', () => prepare(upload));
	$('lhr-fetch').addEventListener('click', () => prepare(fetchLink));
	$('lhr-pick').addEventListener('click', () => prepare(pick));

	function show(f) {
		$('lhr-f-name').textContent = f.name || '–';
		$('lhr-f-url').textContent = f.url || '–';
		$('lhr-f-date').textContent = f.created_at ? new Date(f.created_at * 1000).toLocaleString() : '–';
		$('lhr-f-size').textContent = size(f.size);
		$('lhr-f-crypt').textContent = f.encrypted ? T.encrypted : T.plain;
		$('lhr-f-home').textContent = f.home;
		$('lhr-password-row').hidden = !f.encrypted;
		$('lhr-drop-source-row').hidden = !f.folder;
		$('lhr-check').hidden = false;
		$('lhr-source').hidden = true;
	}

	$('lhr-cancel').addEventListener('click', async () => {
		try {
			await ajax('cancel');
		} catch (err) {
			notice(err.message);
		}
		$('lhr-check').hidden = true;
		$('lhr-source').hidden = false;
		$('lhr-password').value = '';
	});

	function confirmRestore() {
		return new Promise((resolve) => {
			const modal = $('lhr-confirm');
			$('lhr-confirm-text').textContent = T.confirm;
			const yes = modal.querySelector('[data-answer="yes"]');
			const no = modal.querySelector('[data-answer="no"]');
			yes.textContent = T.yes;
			no.textContent = T.no;
			modal.hidden = false;
			const done = (answer) => {
				modal.hidden = true;
				yes.onclick = no.onclick = null;
				resolve(answer);
			};
			yes.onclick = () => done(true);
			no.onclick = () => done(false);
		});
	}

	$('lhr-start').addEventListener('click', async () => {
		notice('');
		if (!(await confirmRestore())) return;
		$('lhr-start').disabled = true;
		try {
			const res = await ajax('start', {
				password: $('lhr-password').value,
				exact: $('lhr-exact').checked ? '1' : '',
				drop_source: !$('lhr-drop-source-row').hidden && $('lhr-drop-source').checked ? '1' : '',
				drop_plugin: $('lhr-drop-plugin').checked ? '1' : ''
			});
			$('lhr-password').value = '';
			sessionStorage.setItem(KEY, res.token);
			run(res.token);
		} catch (err) {
			notice(err.message);
		}
		$('lhr-start').disabled = false;
	});

	// Following the restore: the step address works and reports; the page shows it.
	function phaseText(p) {
		const v = p.values || [];
		switch (p.phase) {
			case 'extract':
				return fmt(T.phases.extract, T.archives[v[0]] || '', size(v[1]), size(v[2]));
			case 'db':
				return fmt(T.phases.db, size(v[0]), size(v[1]), v[2]);
			default:
				return fmt(T.phases[p.phase] || p.phase, ...v);
		}
	}
	const ORDER = ['extract', 'prepare', 'files', 'prune', 'unpack', 'db', 'rewrite', 'finish', 'done'];
	function share(p) {
		const v = p.values || [];
		const step = ORDER.indexOf(p.phase);
		const inside = p.phase === 'files' || p.phase === 'rewrite' ? (v[1] ? v[0] / v[1] : 0) : p.phase === 'db' ? (v[1] ? v[0] / v[1] : 0) : p.phase === 'extract' ? (v[2] ? v[1] / v[2] : 0) : 0;
		return Math.max(0, step + inside);
	}
	function errorText(e) {
		if (!e) return '';
		const [code, ...values] = e;
		return fmt(T.errors[code] || code, ...values);
	}

	async function run(token) {
		$('lhr-source').hidden = true;
		$('lhr-check').hidden = true;
		$('lhr-run').hidden = false;
		$('lhr-resume-row').hidden = true;
		const box = $('lhr-run').querySelector('.lhr-progress');
		let misses = 0;
		for (;;) {
			let res;
			try {
				const form = new FormData();
				form.append('token', token);
				res = await fetch(L.step, { method: 'POST', body: form, credentials: 'omit', cache: 'no-store' });
			} catch {
				res = null;
			}
			if (res && res.status === 404) {
				sessionStorage.removeItem(KEY);
				notice(T.gone);
				return;
			}
			let p = null;
			try {
				p = res && res.ok ? await res.json() : null;
			} catch {
				p = null;
			}
			if (!p) {
				// A step that takes long can lose its answer; the restore goes on on the server.
				if (++misses > 40) {
					notice(fmt(T.unreachable, res ? res.status : '–'));
					$('lhr-resume-row').hidden = false;
					return;
				}
				await new Promise((r) => setTimeout(r, 3000));
				continue;
			}
			misses = 0;
			bar(box, share(p), ORDER.length - 1, phaseText(p));
			if (p.status === 'failed') {
				sessionStorage.removeItem(KEY);
				notice(errorText(p.error));
				return;
			}
			if (p.status === 'done') {
				sessionStorage.removeItem(KEY);
				const r = p.result;
				$('lhr-result-text').textContent = fmt(T.done, r.files, r.tables, r.rewritten) + (r.removed || r.dropped ? ' ' + fmt(T.done_exact, r.removed, r.dropped) : '');
				$('lhr-result-note').textContent = T.login_note;
				$('lhr-home').href = r.home + '/';
				$('lhr-login').href = r.login;
				$('lhr-result').hidden = false;
				return;
			}
			if (p.busy) await new Promise((r) => setTimeout(r, 2000));
		}
	}

	async function resume() {
		try {
			const res = await ajax('resume');
			sessionStorage.setItem(KEY, res.token);
			run(res.token);
		} catch (err) {
			notice(err.message);
		}
	}
	$('lhr-resume').addEventListener('click', resume);

	if (L.running) {
		const token = sessionStorage.getItem(KEY);
		if (token) run(token);
		else {
			$('lhr-source').hidden = true;
			$('lhr-run').hidden = false;
			$('lhr-resume-row').hidden = false;
		}
	}
})();
