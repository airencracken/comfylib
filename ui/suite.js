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
      // Phones, and some computers, can hand the link straight to a chat app.
      if (typeof navigator.share === 'function') {
        const share = document.createElement('button');
        share.type = 'button';
        share.className = 'comfy-copy';
        share.textContent = 'Send…';
        row.insertBefore(share, status);
        share.addEventListener('click', async () => {
          status.textContent = '';
          try {
            await navigator.share({ url: input.value });
          } catch (error) {
            // Closing the share sheet is a choice, not a failure.
            if (error?.name !== 'AbortError') status.textContent = 'Could not open sharing here. Copy the link instead.';
          }
        });
      }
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

  // Deep links are fixed read-only routes under the configured app prefix.
  // Never turn arbitrary typed paths into cross-app navigation.
  const shortcuts = new Map([
    ['imvault', [['Moments', 'moments'], ['Albums', 'albums'], ['Favorites', 'favorites'], ['Upload', 'upload']]],
    ['tidings', [['Discover sources', 'discover'], ['Link radar', 'radar'], ['Highlights', 'highlights'], ['Followed stories', 'following']]],
    ['songstead', [['Listening queue', 'queue'], ['Playlists', 'playlists'], ['Monthly look back', 'look-back'], ['Recommend music', 'recommendations/new']]],
    ['folkweave', [['Catch up', 'catch-up'], ['On this day', 'on-this-day'], ['Saved posts', 'saved'], ['Replies', 'replies']]],
    ['witmoot', [['Unread discussions', 'recent/unread'], ['Mentions', 'recent/mentions'], ['Bookmarks', 'bookmarks'], ['Members', 'members']]],
  ]);

  const appShortcuts = links => links.flatMap(link => {
    const name = link.textContent.trim();
    const id = link.dataset.comfyTarget;
    return shortcuts.get(id).map(([label, path]) => {
      const url = new URL(link.href);
      url.pathname = url.pathname.replace(/\/+$/, '') + '/' + path;
      return { label, group: name, href: url.href, words: (name + ' ' + label).toLowerCase() };
    });
  });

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

  // Read only the configured app menu. Building choices is local. Construct
  // the destination URL on activation so typed terms never appear in links
  // that a browser might prefetch.
  const searchRoutes = new Map([
    ['tidings', ['', 300]], ['imvault', ['gallery', 200]], ['songstead', ['search', 200]],
    ['folkweave', ['search', 120]], ['witmoot', ['search', 100]],
  ]);

  const searchTarget = (id, address, query) => {
    const route = searchRoutes.get(id);
    if (!route || !query || [...query].length > route[1]) return null;
    let url;
    try { url = new URL(address); } catch { return null; }
    if (!['http:', 'https:'].includes(url.protocol) || url.username || url.password || url.search || url.hash) return null;
    url.pathname = url.pathname.replace(/\/+$/, '') + '/' + route[0];
    if (id === 'tidings') url.searchParams.set('view', 'search');
    url.searchParams.set('q', query);
    return url.href;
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
    const targets = [...trigger.closest('header').querySelectorAll('.comfy-apps a[data-comfy-target], [data-comfy-menu] a[data-comfy-target]')]
      .filter(link => link.dataset.comfyTarget !== app && searchTarget(link.dataset.comfyTarget, link.href, 'test'));
    const actions = appShortcuts(targets);
    const other = create('div');
    other.className = 'comfy-search-in';
    other.hidden = true;
    if (actions.length) input.placeholder = 'Find a page or type @ for app shortcuts';
    const prompt = create('span', 'Search in');
    other.append(prompt);
    for (const link of targets) {
      const id = link.dataset.comfyTarget;
      const name = link.textContent.trim();
      const choice = create('button', name);
      choice.type = 'button';
      choice.setAttribute('aria-label', 'Search in ' + name);
      choice.addEventListener('click', () => {
        const href = searchTarget(id, link.href, input.value.trim());
        if (!href) return;
        const anchor = create('a');
        anchor.href = href;
        anchor.rel = 'noreferrer';
        anchor.click();
        dialog.close();
      });
      other.append(choice);
    }
    if (actions.length) {
      const browse = create('button', '@ Apps');
      browse.type = 'button';
      browse.setAttribute('aria-label', 'Browse app shortcuts');
      browse.addEventListener('click', () => {
        input.value = input.value.startsWith('@') ? '' : '@';
        render();
        input.focus();
      });
      top.insertBefore(browse, close);
    }
    dialog.append(top, list, other, footer);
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
      const query = input.value.trim();
      const shortcutMode = actions.length && query.startsWith('@');
      const terms = query.slice(1).trim().toLowerCase().split(/\s+/);
      const matches = shortcutMode ? actions.filter(item => terms.every(word => item.words.includes(word)))
        : jumpResults(items, trigger, query);
      other.hidden = !query || !targets.length || !!shortcutMode;
      for (let i = 0; i < targets.length; i++) {
        const limit = searchRoutes.get(targets[i].dataset.comfyTarget)[1];
        const button = other.children[i + 1];
        button.disabled = [...query].length > limit;
        button.title = button.disabled ? 'Shorten your search to ' + limit + ' characters' : 'Open ' + button.textContent;
      }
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
      status.textContent = matches.length ? matches.length + (matches.length === 1 ? ' result' : ' results') : other.hidden ? 'No matching pages or apps. Try a shorter name.' : 'No matching pages or apps. Choose a search destination.';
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
  // On a phone the header's links are one row to swipe. Start it at the page
  // the reader is on.
  const showCurrentLink = () => document.querySelectorAll('.comfy-nav-links').forEach(row => {
    const current = row.querySelector('[aria-current]');
    if (!current || row.scrollWidth <= row.clientWidth) return;
    const box = row.getBoundingClientRect(), link = current.getBoundingClientRect();
    row.scrollLeft += link.left - box.left - (box.width - link.width) / 2;
  });
  const refresh = () => { applyDensity(root.dataset.density); enhanceCopy(); enableJump(); showCurrentLink(); };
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
