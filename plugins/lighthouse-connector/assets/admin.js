/* Settings page of the connector: tabs, display mode, saving without reloading, choices with search, the log. */
(function () {
	'use strict';
	var app = document.querySelector('.lhc-app');
	if (!app) {
		return;
	}
	var cfg = window.lhcAdmin || { ajax: '', post: '', nonces: {}, text: {} };
	var text = function (key) {
		return (cfg.text && cfg.text[key]) || key;
	};

	/* ---- feedback and confirmation ---- */
	var toast = app.querySelector('.lhc-toast');
	var toastTimer = 0;
	function notify(message, ok) {
		if (!toast) {
			return;
		}
		toast.textContent = message;
		toast.classList.toggle('error', !ok);
		toast.hidden = false;
		clearTimeout(toastTimer);
		toastTimer = setTimeout(function () {
			toast.hidden = true;
		}, ok ? 3500 : 7000);
	}
	var dialog = app.querySelector('.lhc-dialog');
	function confirmAction(question, label, danger) {
		return new Promise(function (resolve) {
			if (!dialog || typeof dialog.showModal !== 'function') {
				resolve(window.confirm(question));
				return;
			}
			dialog.querySelector('[data-lhc-question]').textContent = question;
			var yes = dialog.querySelector('[data-lhc-yes]');
			yes.textContent = label || text('confirm');
			yes.classList.toggle('danger', !!danger);
			yes.classList.toggle('primary', !danger);
			var done = function (value) {
				dialog.removeEventListener('close', onClose);
				yes.onclick = null;
				dialog.querySelector('[data-lhc-no]').onclick = null;
				if (dialog.open) {
					dialog.close();
				}
				resolve(value);
			};
			var onClose = function () {
				done(false);
			};
			dialog.addEventListener('close', onClose);
			yes.onclick = function () {
				done(true);
			};
			dialog.querySelector('[data-lhc-no]').onclick = function () {
				done(false);
			};
			dialog.showModal();
			yes.focus();
		});
	}
	// Forms that change something lasting ask first; the dialog names what happens.
	app.querySelectorAll('form[data-lhc-confirm]').forEach(function (form) {
		form.addEventListener('submit', function (e) {
			if (form.__lhcConfirmed) {
				return;
			}
			e.preventDefault();
			var button = form.querySelector('[type="submit"]');
			confirmAction(form.getAttribute('data-lhc-confirm'), button ? button.textContent.trim() : '', form.hasAttribute('data-lhc-danger')).then(function (ok) {
				if (ok) {
					form.__lhcConfirmed = true;
					form.submit();
				}
			});
		});
	});

	/* ---- tabs ---- */
	var tabs = app.querySelectorAll('[data-lhc-tab]');
	var panels = app.querySelectorAll('[data-lhc-panel]');
	var shown = {};
	// The save actions of the tab in view stand in the head of the page; they return to their
	// tab when another one is shown.
	var headSlot = app.querySelector('[data-lhc-head-actions]');
	var lent = [];
	function lendActions(panel) {
		lent.forEach(function (pair) {
			pair[0].removeAttribute('data-lhc-bar-hidden');
			pair[1].appendChild(pair[0]);
		});
		lent = [];
		if (!headSlot || !panel) {
			return;
		}
		panel.querySelectorAll('.lhc-bar [data-lhc-reset], .lhc-bar [data-lhc-save]').forEach(function (b) {
			lent.push([b, b.parentNode]);
			headSlot.insertBefore(b, headSlot.querySelector('[data-lhc-bar-ui]'));
		});
	}
	function showTab(key) {
		tabs.forEach(function (t) {
			var on = t.getAttribute('data-lhc-tab') === key;
			t.classList.toggle('is-active', on);
			t.setAttribute('aria-selected', on ? 'true' : 'false');
		});
		lendActions(app.querySelector('[data-lhc-panel="' + key + '"]'));
		panels.forEach(function (p) {
			p.hidden = p.getAttribute('data-lhc-panel') !== key;
			if (!p.hidden && !shown[key]) {
				shown[key] = true;
				p.querySelectorAll('[data-lhc-log]').forEach(loadLog);
			}
		});
		app.dispatchEvent(new Event('lhc-tab-shown'));
	}
	tabs.forEach(function (a) {
		a.addEventListener('click', function (e) {
			if (e.ctrlKey || e.metaKey || e.shiftKey || e.button !== 0) {
				return;
			}
			e.preventDefault();
			showTab(a.getAttribute('data-lhc-tab'));
			history.replaceState(null, '', a.href);
		});
	});
	// Links to a section of another tab switch tabs without loading the page again.
	app.querySelectorAll('[data-lhc-goto]').forEach(function (a) {
		a.addEventListener('click', function (e) {
			var tab = app.querySelector('.lhc-tab[data-lhc-tab="' + a.getAttribute('data-lhc-goto') + '"]');
			if (!tab || e.ctrlKey || e.metaKey || e.shiftKey || e.button !== 0) {
				return;
			}
			e.preventDefault();
			showTab(tab.getAttribute('data-lhc-tab'));
			history.replaceState(null, '', tab.href);
			var target = document.getElementById(a.hash.slice(1));
			if (target) {
				target.scrollIntoView({ block: 'start' });
				var field = target.querySelector('input');
				if (field) {
					field.focus({ preventScroll: true });
				}
			}
		});
	});

	/* ---- display mode ---- */
	app.querySelectorAll('[data-lhc-mode-choice]').forEach(function (b) {
		b.addEventListener('click', function () {
			var mode = b.getAttribute('data-lhc-mode-choice');
			app.setAttribute('data-lhc-mode', mode);
			app.querySelectorAll('[data-lhc-mode-choice]').forEach(function (x) {
				x.setAttribute('aria-pressed', x === b ? 'true' : 'false');
			});
			var body = new FormData();
			body.append('action', 'lhc_color_mode');
			body.append('mode', mode);
			body.append('_ajax_nonce', cfg.nonces.mode || '');
			fetch(cfg.ajax, { method: 'POST', body: body, credentials: 'same-origin' }).catch(function () {});
		});
	});

	/* ---- choices with search ---- */
	app.querySelectorAll('[data-lhc-multi]').forEach(function (box) {
		var name = box.getAttribute('data-lhc-multi');
		var options = JSON.parse(box.getAttribute('data-lhc-options') || '[]');
		var input = box.querySelector('.lhc-multi-search');
		var list = box.querySelector('.lhc-multi-list');
		var active = -1;
		var chosen = function () {
			return Array.prototype.map.call(box.querySelectorAll('input[type="hidden"]'), function (i) {
				return i.value;
			});
		};
		var labelOf = function (value) {
			for (var i = 0; i < options.length; i++) {
				if (options[i].value === value) {
					return options[i].label;
				}
			}
			return value;
		};
		function chip(value) {
			var c = document.createElement('span');
			c.className = 'lhc-chip';
			c.setAttribute('data-value', value);
			var label = document.createElement('span');
			label.textContent = labelOf(value);
			var remove = document.createElement('button');
			remove.type = 'button';
			remove.textContent = '×';
			remove.setAttribute('aria-label', text('remove') + ': ' + labelOf(value));
			var hidden = document.createElement('input');
			hidden.type = 'hidden';
			hidden.name = name;
			hidden.value = value;
			c.appendChild(label);
			c.appendChild(remove);
			c.appendChild(hidden);
			box.insertBefore(c, input);
		}
		function changed() {
			box.dispatchEvent(new Event('change', { bubbles: true }));
		}
		function render() {
			var q = input.value.trim().toLowerCase();
			var taken = chosen();
			var hits = options.filter(function (o) {
				return taken.indexOf(o.value) < 0 && (!q || o.label.toLowerCase().indexOf(q) >= 0 || o.value.indexOf(q) >= 0);
			});
			list.innerHTML = '';
			hits.forEach(function (o, i) {
				var li = document.createElement('li');
				li.textContent = o.label;
				li.setAttribute('role', 'option');
				li.setAttribute('data-value', o.value);
				li.classList.toggle('is-active', i === active);
				li.addEventListener('mousedown', function (e) {
					e.preventDefault();
					pick(o.value);
				});
				list.appendChild(li);
			});
			if (!hits.length) {
				var none = document.createElement('li');
				none.className = 'lhc-none';
				none.textContent = text('no_match');
				list.appendChild(none);
			}
			return hits;
		}
		function pick(value) {
			chip(value);
			input.value = '';
			active = -1;
			render();
			changed();
		}
		box.addEventListener('click', function (e) {
			var button = e.target.closest('.lhc-chip button');
			if (button) {
				button.parentNode.remove();
				render();
				changed();
				input.focus();
				return;
			}
			input.focus();
		});
		input.addEventListener('focus', function () {
			render();
			list.hidden = false;
		});
		input.addEventListener('blur', function () {
			list.hidden = true;
			active = -1;
		});
		input.addEventListener('input', function () {
			active = 0;
			render();
			list.hidden = false;
		});
		input.addEventListener('keydown', function (e) {
			var hits = render();
			if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
				e.preventDefault();
				active = Math.max(0, Math.min(hits.length - 1, active + (e.key === 'ArrowDown' ? 1 : -1)));
				render();
			} else if (e.key === 'Enter') {
				e.preventDefault();
				if (hits[active < 0 ? 0 : active]) {
					pick(hits[active < 0 ? 0 : active].value);
				}
			} else if (e.key === 'Backspace' && !input.value) {
				var last = box.querySelectorAll('.lhc-chip');
				if (last.length) {
					last[last.length - 1].remove();
					render();
					changed();
				}
			} else if (e.key === 'Escape') {
				list.hidden = true;
			}
		});
		// Back to what was saved: the chips are rebuilt from the saved values.
		box.__lhcReset = function (values) {
			box.querySelectorAll('.lhc-chip').forEach(function (c) {
				c.remove();
			});
			values.forEach(chip);
		};
		box.__lhcValues = chosen;
	});

	/* ---- saving without reloading ---- */
	var forms = app.querySelectorAll('form[data-lhc-ajax]');
	function snapshot(form) {
		var out = [];
		new FormData(form).forEach(function (v, k) {
			if (k !== '_wpnonce' && k !== '_wp_http_referer') {
				out.push(k + '=' + v);
			}
		});
		return out.join('&');
	}
	function buttonsOf(form) {
		return app.querySelectorAll('[form="' + form.id + '"][data-lhc-save], [form="' + form.id + '"][data-lhc-reset], #' + form.id + ' [data-lhc-save], #' + form.id + ' [data-lhc-reset]');
	}
	function isDirty(form) {
		return snapshot(form) !== form.__lhcSaved;
	}
	function refresh(form) {
		var dirty = isDirty(form);
		buttonsOf(form).forEach(function (b) {
			b.disabled = !dirty || form.__lhcBusy;
		});
		var panel = form.closest('[data-lhc-panel]');
		if (panel) {
			var key = panel.getAttribute('data-lhc-panel');
			var tab = app.querySelector('[data-lhc-tab="' + key + '"]');
			var anyDirty = Array.prototype.some.call(panel.querySelectorAll('form[data-lhc-ajax]'), isDirty);
			var dot = tab && tab.querySelector('.lhc-dirty');
			if (tab && anyDirty && !dot) {
				dot = document.createElement('span');
				dot.className = 'lhc-dirty';
				dot.setAttribute('title', text('unsaved'));
				tab.appendChild(dot);
			} else if (dot && !anyDirty) {
				dot.remove();
			}
		}
	}
	forms.forEach(function (form) {
		form.__lhcSaved = snapshot(form);
		form.__lhcMulti = {};
		form.querySelectorAll('[data-lhc-multi]').forEach(function (m) {
			form.__lhcMulti[m.getAttribute('data-lhc-multi')] = m.__lhcValues();
		});
		form.addEventListener('input', function () {
			refresh(form);
		});
		form.addEventListener('change', function () {
			refresh(form);
		});
		buttonsOf(form).forEach(function (b) {
			if (b.hasAttribute('data-lhc-reset')) {
				b.addEventListener('click', function (e) {
					e.preventDefault();
					form.reset();
					form.querySelectorAll('[data-lhc-multi]').forEach(function (m) {
						m.__lhcReset(form.__lhcMulti[m.getAttribute('data-lhc-multi')] || []);
					});
					form.dispatchEvent(new Event('change'));
				});
			}
		});
		form.addEventListener('submit', function (e) {
			e.preventDefault();
			if (form.__lhcBusy) {
				return;
			}
			form.__lhcBusy = true;
			refresh(form);
			var body = new FormData(form);
			body.append('lhc_ajax', '1');
			fetch(cfg.post, { method: 'POST', body: body, credentials: 'same-origin' })
				.then(function (r) {
					return r.json().catch(function () {
						return { ok: false, message: text('failed') };
					});
				})
				.then(function (res) {
					form.__lhcBusy = false;
					notify(res.message || (res.ok ? text('saved') : text('failed')), !!res.ok);
					if (res.ok) {
						form.__lhcSaved = snapshot(form);
						form.querySelectorAll('[data-lhc-multi]').forEach(function (m) {
							form.__lhcMulti[m.getAttribute('data-lhc-multi')] = m.__lhcValues();
						});
						// The saved state becomes what "Discard" returns to.
						form.querySelectorAll('input, textarea, select').forEach(function (el) {
							if (el.type === 'checkbox' || el.type === 'radio') {
								el.defaultChecked = el.checked;
							} else if (el.tagName === 'SELECT') {
								Array.prototype.forEach.call(el.options, function (o) {
									o.defaultSelected = o.selected;
								});
							} else if (el.type !== 'hidden') {
								el.defaultValue = el.value;
							}
						});
						if (res.reload) {
							window.__lhcLeaving = true;
							location.reload();
							return;
						}
					}
					refresh(form);
				})
				.catch(function () {
					form.__lhcBusy = false;
					notify(text('failed'), false);
					refresh(form);
				});
		});
		refresh(form);
	});
	window.addEventListener('beforeunload', function (e) {
		if (window.__lhcLeaving) {
			return;
		}
		if (Array.prototype.some.call(forms, isDirty)) {
			e.preventDefault();
			e.returnValue = '';
		}
	});
	// Retention: "for good" switches the number off.
	app.querySelectorAll('[data-lhc-forever]').forEach(function (box) {
		var field = document.getElementById(box.getAttribute('data-lhc-forever'));
		var sync = function () {
			field.disabled = box.checked;
		};
		box.addEventListener('change', sync);
		box.form && box.form.addEventListener('reset', function () {
			setTimeout(sync, 0);
		});
		sync();
	});
	// A package file is read into the text field; nothing is uploaded separately.
	var file = document.getElementById('lhc_package_file');
	if (file) {
		file.addEventListener('change', function (e) {
			var f = e.target.files[0];
			if (!f) {
				return;
			}
			var r = new FileReader();
			r.onload = function () {
				document.getElementById('lhc_package').value = String(r.result).trim();
			};
			r.readAsText(f);
		});
	}

	/* ---- the log: loaded when its tab opens, page by page ---- */
	function loadLog(box) {
		var state = box.__lhc || (box.__lhc = { page: 1, q: '', sort: 't', dir: 'desc' });
		var body = new FormData();
		body.append('action', 'lhc_log');
		body.append('slot', box.getAttribute('data-lhc-log'));
		body.append('page', state.page);
		body.append('q', state.q);
		body.append('sort', state.sort);
		body.append('dir', state.dir);
		body.append('_ajax_nonce', cfg.nonces.log || '');
		box.setAttribute('aria-busy', 'true');
		fetch(cfg.ajax, { method: 'POST', body: body, credentials: 'same-origin' })
			.then(function (r) {
				return r.json();
			})
			.then(function (res) {
				box.removeAttribute('aria-busy');
				if (!res || !res.success) {
					return;
				}
				var data = res.data;
				var tbody = box.querySelector('tbody');
				var heads = Array.prototype.map.call(box.querySelectorAll('thead th'), function (th) {
					return th.textContent.trim();
				});
				tbody.innerHTML = '';
				data.rows.forEach(function (row) {
					var tr = document.createElement('tr');
					[row.time, row.cmd, row.by, row.ok ? 'OK' : text('error'), row.msg].forEach(function (value, i) {
						var td = document.createElement('td');
						td.setAttribute('data-label', heads[i] || '');
						if (i === 1) {
							var code = document.createElement('code');
							code.textContent = value;
							td.appendChild(code);
						} else {
							td.textContent = value;
						}
						if (i === 4) {
							td.className = 'lhc-clip';
							td.title = value;
						}
						tr.appendChild(td);
					});
					tbody.appendChild(tr);
				});
				if (!data.rows.length) {
					var tr = document.createElement('tr');
					tr.className = 'lhc-empty';
					var td = document.createElement('td');
					td.colSpan = 5;
					td.textContent = state.q ? text('no_match') : text('no_entries');
					tr.appendChild(td);
					tbody.appendChild(tr);
				}
				box.querySelector('.lhc-count').textContent = data.count_text;
				box.querySelector('[data-lhc-page]').textContent = data.page_text;
				box.querySelector('[data-lhc-prev]').disabled = data.page <= 1;
				box.querySelector('[data-lhc-next]').disabled = data.page >= data.pages;
				box.querySelectorAll('th[data-sort]').forEach(function (th) {
					if (th.getAttribute('data-sort') === state.sort) {
						th.setAttribute('aria-sort', state.dir === 'asc' ? 'ascending' : 'descending');
					} else {
						th.removeAttribute('aria-sort');
					}
				});
			})
			.catch(function () {
				box.removeAttribute('aria-busy');
			});
	}
	app.querySelectorAll('[data-lhc-log]').forEach(function (box) {
		var timer = 0;
		box.__lhc = { page: 1, q: '', sort: 't', dir: 'desc' };
		box.querySelector('.lhc-log-search').addEventListener('input', function (e) {
			clearTimeout(timer);
			timer = setTimeout(function () {
				box.__lhc.q = e.target.value;
				box.__lhc.page = 1;
				loadLog(box);
			}, 250);
		});
		box.querySelectorAll('th[data-sort] button').forEach(function (b) {
			b.addEventListener('click', function () {
				var key = b.parentNode.getAttribute('data-sort');
				box.__lhc.dir = box.__lhc.sort === key && box.__lhc.dir === 'desc' ? 'asc' : 'desc';
				box.__lhc.sort = key;
				box.__lhc.page = 1;
				loadLog(box);
			});
		});
		box.querySelector('[data-lhc-prev]').addEventListener('click', function () {
			box.__lhc.page = Math.max(1, box.__lhc.page - 1);
			loadLog(box);
		});
		box.querySelector('[data-lhc-next]').addEventListener('click', function () {
			box.__lhc.page += 1;
			loadLog(box);
		});
	});

	/* ---- bars that do not fit: entries move into "More" or "…", never a scrollbar or a second line ---- */
	var barMenu = null;
	function closeBarMenu() {
		if (!barMenu) {
			return;
		}
		barMenu.el.remove();
		document.removeEventListener('mousedown', barMenu.down, true);
		document.removeEventListener('keydown', barMenu.key, true);
		barMenu.trigger.setAttribute('aria-expanded', 'false');
		barMenu = null;
	}
	function itemLabel(item) {
		var b = item.matches('form') ? item.querySelector('button') : item;
		return b ? (b.textContent || '').replace(/\s+/g, ' ').trim() : '';
	}
	function itemButton(item) {
		return item.matches('form') ? item.querySelector('[type="submit"], button') : item;
	}
	function itemDanger(item) {
		var b = itemButton(item);
		return !!(b && (b.classList.contains('danger') || b.classList.contains('lhc-btn-danger') || item.hasAttribute('data-lhc-danger') || (item.matches('form') && item.hasAttribute('data-lhc-confirm') && b.className.indexOf('danger') >= 0)));
	}
	function itemPrimary(item) {
		var b = itemButton(item);
		return !!(b && (b.classList.contains('lhc-btn-primary') || b.classList.contains('button-primary') || b.classList.contains('primary')));
	}
	function itemDisabled(item) {
		var b = itemButton(item);
		return !!(b && (b.disabled || b.getAttribute('aria-disabled') === 'true'));
	}
	function itemClick(item) {
		var b = item.matches('form') ? item.querySelector('[type="submit"], button') : item;
		if (b) {
			b.click();
		}
	}
	function openBarMenu(trigger, items) {
		closeBarMenu();
		var el = document.createElement('ul');
		el.className = 'lhc-bar-menu';
		el.setAttribute('role', 'menu');
		items.forEach(function (item, index) {
			var li = document.createElement('li');
			li.setAttribute('role', 'menuitem');
			li.tabIndex = -1;
			li.textContent = itemLabel(item);
			if (item.classList.contains('is-active')) {
				li.classList.add('is-active');
			}
			if (itemDanger(item)) {
				li.classList.add('danger');
				if (index > 0 && !itemDanger(items[index - 1])) {
					li.classList.add('is-apart');
				}
			}
			var off = itemDisabled(item);
			if (off) {
				li.setAttribute('aria-disabled', 'true');
			}
			li.addEventListener('click', function () {
				if (off) {
					return;
				}
				closeBarMenu();
				itemClick(item);
			});
			li.addEventListener('keydown', function (e) {
				if ((e.key === 'Enter' || e.key === ' ') && !off) {
					e.preventDefault();
					closeBarMenu();
					itemClick(item);
				}
			});
			el.appendChild(li);
		});
		app.appendChild(el);
		var r = trigger.getBoundingClientRect();
		el.style.top = r.bottom + 4 + 'px';
		el.style.left = Math.max(8, Math.min(r.right - el.offsetWidth, window.innerWidth - el.offsetWidth - 8)) + 'px';
		trigger.setAttribute('aria-expanded', 'true');
		var down = function (e) {
			if (!el.contains(e.target) && !trigger.contains(e.target)) {
				closeBarMenu();
			}
		};
		var key = function (e) {
			var list = Array.prototype.slice.call(el.querySelectorAll('li'));
			var at = list.indexOf(document.activeElement);
			if (e.key === 'Escape') {
				e.preventDefault();
				closeBarMenu();
				trigger.focus();
			} else if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
				e.preventDefault();
				list[(at + (e.key === 'ArrowDown' ? 1 : list.length - 1)) % list.length].focus();
			}
		};
		document.addEventListener('mousedown', down, true);
		document.addEventListener('keydown', key, true);
		barMenu = { el: el, trigger: trigger, down: down, key: key };
		(el.querySelector('li.is-active') || el.querySelector('li')).focus({ preventScroll: true });
	}
	function fitBar(bar) {
		var tabs = bar.classList.contains('lhc-tabs');
		var items = Array.prototype.filter.call(bar.children, function (c) {
			return !c.hasAttribute('data-lhc-bar-ui') && c.matches('a, button, form');
		});
		items.forEach(function (i) {
			i.removeAttribute('data-lhc-bar-hidden');
		});
		var more = bar.querySelector(':scope > [data-lhc-bar-more]');
		var compact = bar.querySelector(':scope > [data-lhc-bar-compact]');
		if (more) {
			more.hidden = true;
		}
		if (compact) {
			compact.hidden = true;
		}
		var over = function () {
			return bar.scrollWidth > bar.clientWidth + 1;
		};
		if (!items.length || !bar.clientWidth || !over()) {
			return;
		}
		if (!more) {
			more = document.createElement('button');
			more.type = 'button';
			more.className = tabs ? 'lhc-tab lhc-bar-more' : 'lhc-btn lhc-bar-more';
			more.setAttribute('data-lhc-bar-ui', '');
			more.setAttribute('data-lhc-bar-more', '');
			more.setAttribute('aria-haspopup', 'menu');
			more.setAttribute('aria-expanded', 'false');
			more.textContent = tabs ? text('more') : text('dots');
			more.addEventListener('click', function () {
				if (barMenu && barMenu.trigger === more) {
					closeBarMenu();
				} else {
					openBarMenu(more, bar.__hidden || []);
				}
			});
			bar.appendChild(more);
		}
		more.hidden = false;
		// Buttons leave by priority: plain ones from the right, then destructive ones, the primary last.
		var order = items.slice().reverse();
		if (!tabs) {
			order = order.filter(function (i) {
				return !itemPrimary(i) && !itemDanger(i);
			}).concat(order.filter(function (i) {
				return itemDanger(i) && !itemPrimary(i);
			}), order.filter(itemPrimary));
		}
		for (var i = 0; i < order.length && over(); i++) {
			order[i].setAttribute('data-lhc-bar-hidden', '');
		}
		var hidden = items.filter(function (h) {
			return h.hasAttribute('data-lhc-bar-hidden');
		});
		if (!tabs) {
			// The menu keeps the order of the bar; destructive entries go to its end.
			hidden = hidden.filter(function (h) {
				return !itemDanger(h);
			}).concat(hidden.filter(itemDanger));
		}
		bar.__hidden = hidden;
		more.classList.toggle('is-active', tabs && hidden.some(function (h) {
			return h.classList.contains('is-active');
		}));
		if (tabs && items.length - hidden.length <= 2) {
			// Very little room: the name of the active tab and a menu with all tabs.
			items.forEach(function (h) {
				h.setAttribute('data-lhc-bar-hidden', '');
			});
			more.hidden = true;
			if (!compact) {
				compact = document.createElement('div');
				compact.className = 'lhc-bar-compact';
				compact.setAttribute('data-lhc-bar-ui', '');
				compact.setAttribute('data-lhc-bar-compact', '');
				var name = document.createElement('span');
				name.className = 'lhc-tab is-active';
				var dots = document.createElement('button');
				dots.type = 'button';
				dots.className = 'lhc-tab lhc-bar-more';
				dots.setAttribute('aria-haspopup', 'menu');
				dots.setAttribute('aria-label', text('all_tabs'));
				dots.textContent = text('dots');
				dots.addEventListener('click', function () {
					openBarMenu(dots, Array.prototype.filter.call(bar.children, function (c) {
						return !c.hasAttribute('data-lhc-bar-ui');
					}));
				});
				compact.appendChild(name);
				compact.appendChild(dots);
				bar.appendChild(compact);
			}
			compact.hidden = false;
			var active = items.filter(function (h) {
				return h.classList.contains('is-active');
			})[0] || items[0];
			compact.firstChild.textContent = itemLabel(active);
		}
	}
	var barList = app.querySelectorAll('.lhc-tabs, .lhc-actions, .lhc-page-header__save');
	var refit = function () {
		barList.forEach(function (bar) {
			if (bar.offsetParent !== null) {
				fitBar(bar);
			}
		});
	};
	if (window.ResizeObserver) {
		var ro = new ResizeObserver(function () {
			window.requestAnimationFrame(refit);
		});
		barList.forEach(function (bar) {
			ro.observe(bar);
		});
	}
	window.addEventListener('resize', refit);
	app.addEventListener('lhc-tab-shown', refit);

	// Rows shown only while the switch they belong to is on.
	var shows = app.querySelectorAll('[data-lhc-show]');
	var syncShows = function () {
		shows.forEach(function (row) {
			var box = document.getElementById(row.getAttribute('data-lhc-show'));
			row.hidden = !box || !box.checked;
		});
	};
	if (shows.length) {
		app.addEventListener('change', syncShows);
		app.addEventListener('reset', function () {
			window.setTimeout(syncShows, 0);
		}, true);
		app.addEventListener('click', function () {
			window.setTimeout(syncShows, 0);
		});
		syncShows();
	}

	var first = app.querySelector('.lhc-tab.is-active');
	showTab(first ? first.getAttribute('data-lhc-tab') : '');
})();
