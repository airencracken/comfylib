/* SPDX-License-Identifier: AGPL-3.0-or-later */
(() => {
  'use strict';
  const root = document.documentElement;
  const app = root.dataset.comfyApp || 'app';
  const storage = {
    get(key) { try { return localStorage.getItem(key); } catch { return null; } },
    set(key, value) {
      try { if (value) localStorage.setItem(key, value); else localStorage.removeItem(key); } catch { /* The choice still applies to this page. */ }
    },
  };

  const densityKey = 'comfyware:' + app + ':density';
  const validDensity = value => value === 'compact' || value === 'comfortable';
  const applyDensity = value => {
    root.dataset.density = validDensity(value) ? value : 'comfortable';
    document.querySelectorAll('[data-density-controls]').forEach(control => { control.hidden = false; });
    document.querySelectorAll('[data-density-choice]').forEach(button => {
      button.setAttribute('aria-pressed', String(button.dataset.densityChoice === root.dataset.density));
    });
  };

  // Copy buttons for one-time links: <input readonly data-comfy-copy value="...">.
  const enhanceCopy = () => {
    document.querySelectorAll('input[data-comfy-copy]:not([data-comfy-copy-ready])').forEach(input => {
      input.dataset.comfyCopyReady = '1';
      const button = document.createElement('button');
      button.type = 'button';
      button.className = 'comfy-copy';
      button.textContent = 'Copy link';
      const status = document.createElement('p');
      status.className = 'comfy-copy-status';
      status.setAttribute('role', 'status');
      const row = document.createElement('div');
      row.className = 'comfy-copy-row';
      input.parentNode.insertBefore(row, input);
      row.append(input, button, status);
      button.addEventListener('click', async () => {
        try {
          await navigator.clipboard.writeText(input.value);
          status.textContent = 'Link copied.';
        } catch {
          input.focus();
          input.select();
          status.textContent = 'Copy the selected link.';
        }
      });
    });
  };

  // Read the current menus on open. Never persist a query or index page content.
  const destinations = trigger => {
    const links = [...trigger.closest('header').querySelectorAll('a[href]:not(.brand)'),
      ...document.querySelectorAll('[data-comfy-destinations] a[href]')];
    const seen = new Map();
    const pages = [], apps = [];
    for (const link of links) {
      const external = link.closest('.comfy-apps, [data-comfy-menu]');
      if (!['http:', 'https:'].includes(link.protocol) || (!external && link.origin !== location.origin) ||
          link.closest('[hidden], [aria-hidden="true"], [inert]')) continue;
      const label = (link.getAttribute('aria-label') || link.textContent).trim().replace(/\s+/g, ' ');
      if (!label) continue;
      const section = link.closest('[data-comfy-destinations]')?.dataset.comfyDestinations;
      const group = external ? 'App' : section || (link.closest('.comfy-menu') ? 'Account' : 'Page');
      const current = link.getAttribute('aria-current') === 'page';
      const item = { label, group, current, href: link.href, words: (label + ' ' + group).toLowerCase() };
      // A shelf or library can name the same destination more precisely.
      const previous = seen.get(link.href);
      if (previous) {
        previous.words += ' ' + item.words;
        if (current) Object.assign(previous, { label, group, current });
        continue;
      }
      seen.set(link.href, item);
      (external ? apps : pages).push(item);
    }
    return pages.concat(apps);
  };

  const jumpResults = (items, trigger, query) => {
    if (!query) return items;
    const words = query.toLowerCase().split(/\s+/);
    const matches = items.filter(item => words.every(word => item.words.includes(word)));
    const prefix = item => item.words.startsWith(words[0]);
    matches.sort((a, b) => Number(prefix(b)) - Number(prefix(a)));
    if (trigger.dataset.comfyJump) {
      const url = new URL(trigger.dataset.comfyJump, location.origin);
      if (url.origin === location.origin) {
        url.searchParams.set('q', query);
        matches.push({ label: trigger.dataset.jumpSearch + ' for “' + query + '”', group: 'Search', href: url.href });
      }
    }
    return matches;
  };

  const openJump = trigger => {
    const items = destinations(trigger);
    const create = (tag, text = '') => {
      const node = document.createElement(tag);
      node.textContent = text;
      return node;
    };
    const dialog = create('dialog');
    dialog.className = 'comfy-jump';
    dialog.setAttribute('hx-boost', 'false');
    dialog.setAttribute('aria-label', 'Jump to');
    const top = create('div');
    const input = create('input');
    input.type = 'text';
    input.autocomplete = 'off';
    input.spellcheck = false;
    input.maxLength = Number(trigger.dataset.jumpLimit) || 200;
    input.placeholder = trigger.dataset.jumpSearch ? 'Jump or search' : 'Find a page or app';
    input.setAttribute('role', 'combobox');
    input.setAttribute('aria-label', trigger.dataset.jumpSearch ? 'Find a page or ' + trigger.dataset.jumpSearch.toLowerCase() : input.placeholder);
    input.setAttribute('aria-expanded', 'true');
    input.setAttribute('aria-autocomplete', 'list');
    const list = create('div');
    list.id = 'comfy-jump-options';
    list.setAttribute('role', 'listbox');
    list.setAttribute('aria-label', 'Destinations');
    input.setAttribute('aria-controls', list.id);
    const close = create('button', 'Close');
    close.type = 'button';
    close.addEventListener('click', () => dialog.close());
    const status = create('p');
    status.setAttribute('role', 'status');
    top.append(input, close);
    const help = create('span', 'Up and down to choose · Enter to open');
    const footer = create('footer');
    footer.append(status, help);
    dialog.append(top, list, footer);
    let selected = 0;
    const select = index => {
      const options = list.children;
      if (!options.length) return;
      options[selected]?.setAttribute('aria-selected', 'false');
      selected = (index + options.length) % options.length;
      const option = options[selected];
      option.setAttribute('aria-selected', 'true');
      input.setAttribute('aria-activedescendant', option.id);
      option.scrollIntoView({ block: 'nearest' });
    };
    const render = () => {
      const matches = jumpResults(items, trigger, input.value.trim());
      input.removeAttribute('aria-activedescendant');
      list.replaceChildren(...matches.map((item, index) => {
        const row = create('a');
        row.href = item.href;
        row.rel = 'noreferrer';
        row.tabIndex = -1;
        row.id = list.id + '-' + index;
        row.setAttribute('role', 'option');
        row.setAttribute('aria-selected', 'false');
        row.append(create('span', item.label), create('small', item.current ? 'Current' : item.group));
        return row;
      }));
      help.hidden = matches.length < 2;
      list.scrollTop = 0;
      select(0);
      status.textContent = matches.length ? matches.length + (matches.length === 1 ? ' result' : ' results') : 'No matching pages or apps. Try a shorter name.';
    };
    input.addEventListener('input', render);
    input.addEventListener('keydown', event => {
      if (event.isComposing || event.altKey || event.ctrlKey || event.metaKey) return;
      if (event.key === 'Enter') list.children[selected]?.click();
      else if (event.key === 'ArrowDown') select(selected + 1);
      else if (event.key === 'ArrowUp') select(selected - 1);
      else return;
      event.preventDefault();
    });
    list.addEventListener('click', event => {
      if (event.target.closest('a')) dialog.close();
    });
    dialog.addEventListener('close', () => dialog.remove(), { once: true });
    dialog.addEventListener('click', event => {
      if (event.target !== dialog) return;
      const box = dialog.getBoundingClientRect();
      if (event.clientX < box.left || event.clientX > box.right ||
          event.clientY < box.top || event.clientY > box.bottom) dialog.close();
    });
    document.body.append(dialog);
    dialog.showModal();
    render();
  };

  const enableJump = () => {
    if (!window.HTMLDialogElement?.prototype.showModal) return;
    const trigger = document.querySelector('header [data-comfy-jump]');
    if (!trigger || !trigger.hidden) return;
    trigger.hidden = false;
    trigger.setAttribute('aria-haspopup', 'dialog');
    trigger.setAttribute('aria-keyshortcuts', 'Control+k Meta+k');
    const shortcut = /Mac|iPhone|iPad/.test(navigator.platform) ? 'Cmd K' : 'Ctrl K';
    const hint = document.createElement('kbd');
    hint.textContent = shortcut;
    hint.setAttribute('aria-hidden', 'true');
    trigger.append(hint);
    trigger.addEventListener('click', () => openJump(trigger));
  };
  const refresh = () => { applyDensity(root.dataset.density); enhanceCopy(); enableJump(); };
  applyDensity(storage.get(densityKey));

  document.addEventListener('click', event => {
    const button = event.target.closest('[data-density-choice]');
    if (button && validDensity(button.dataset.densityChoice)) {
      applyDensity(button.dataset.densityChoice);
      storage.set(densityKey, root.dataset.density);
    }
    document.querySelectorAll('.comfy-menu[open]').forEach(menu => {
      if (!menu.contains(event.target) || event.target.closest('a')) menu.open = false;
    });
  });
  document.addEventListener('change', event => {
    if (event.target.closest('.theme-picker')) document.querySelectorAll('.comfy-menu[open]').forEach(menu => { menu.open = false; });
  });
  document.addEventListener('keydown', event => {
    if (event.key !== 'Escape') {
      if (event.defaultPrevented || event.repeat || event.isComposing || event.altKey || event.shiftKey ||
          !(event.ctrlKey || event.metaKey) || event.key.toLowerCase() !== 'k' ||
          event.target.isContentEditable || event.target.closest('input, textarea, select') ||
          document.querySelector('dialog[open]')) return;
      const trigger = document.querySelector('header [data-comfy-jump]:not([hidden])');
      if (!trigger) return;
      event.preventDefault();
      trigger.click();
      return;
    }
    document.querySelectorAll('.comfy-menu[open]').forEach(menu => {
      menu.open = false;
      menu.querySelector('summary').focus();
    });
  });
  document.addEventListener('DOMContentLoaded', refresh);
  document.addEventListener('htmx:afterSwap', refresh);
  window.addEventListener('storage', event => {
    if (event.key === densityKey) applyDensity(event.newValue);
  });
})();
