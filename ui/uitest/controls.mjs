// Open native disclosure controls using the same interaction as a reader.
export async function act(locator, method, ...args) {
  const page = locator.page();
  if (await locator.count() === 0) {
    const menu = page.locator('details.comfy-account:not([open]) > summary');
    if (await menu.count()) await menu.click();
  }
  if (await locator.count() && !await locator.locator('xpath=ancestor::details[contains(@class, \"comfy-menu\")]').count()) {
    const openMenu = page.locator('details.comfy-menu[open] > summary');
    for (let i = await openMenu.count()-1; i >= 0; i--) await openMenu.nth(i).click();
  }
  const ancestors = locator.locator('xpath=ancestor::details[not(@open)]');
  // Outermost first: a closed section hides the summaries inside it.
  for (let closed = await ancestors.count(); closed > 0; closed--) {
    await ancestors.first().locator(':scope > summary').click();
  }
  return locator[method](...args);
}

export async function checkSuiteControls(page, { javascript = true, density = false, apps = false } = {}) {
  const expect = (value, message) => { if (!value) throw new Error(message); };
  const account = page.locator('details.comfy-account');
  expect(await account.count() === 1, 'One Account menu groups secondary actions');
  if (await account.getAttribute('open') !== null) await account.locator(':scope > summary').click();
  expect(!await account.locator('a').first().isVisible(), 'Account actions start collapsed');
  await account.locator(':scope > summary').focus();
  await page.keyboard.press('Enter');
  expect(await account.locator('a').first().isVisible(), 'Account menu opens from the keyboard');
  if (javascript) {
    await page.keyboard.press('Escape');
    expect(await account.getAttribute('open') === null, 'Escape dismisses Account');
    expect(await account.locator(':scope > summary').evaluate(element => element === document.activeElement), 'Escape restores focus');
  } else await account.locator(':scope > summary').click();
  if (apps) {
    const menu = page.locator('details.comfy-apps');
    await menu.locator(':scope > summary').click();
    expect(await menu.locator('a[href="https://suite.example.org"]').isVisible(), 'Configured Apps destination is available');
    await menu.locator(':scope > summary').click();
  }
  const jump = page.locator('header [data-comfy-jump]');
  if (await jump.count()) {
    expect(await jump.isVisible() === javascript, 'Jump to needs scripting');
    if (javascript) {
      await jump.click();
      const dialog = page.getByRole('dialog', { name: 'Jump to' });
      const input = dialog.getByRole('combobox');
      await input.fill('your');
      expect(/your/i.test(await dialog.getByRole('option').first().innerText()), 'Jump to finds account links');
      await input.fill('test & tea?');
      const search = new URL(await dialog.getByRole('option').last().getAttribute('href'));
      expect(search.origin === new URL(page.url()).origin && search.searchParams.get('q') === 'test & tea?', 'Search stays in the current app');
      await page.keyboard.press('Escape');
      await dialog.waitFor({ state: 'detached' });
      expect(await jump.evaluate(node => document.activeElement === node), 'Jump to restores focus');
    }
  }
  if (density) {
    const controls = page.locator('[data-density-controls]');
    expect(await controls.isVisible() === javascript, 'Density progressively enhances the default view');
    if (javascript) {
      await controls.locator('[data-density-choice="compact"]').click();
      expect(await page.locator('html').getAttribute('data-density') === 'compact', 'Compact reading applies');
      await page.reload();
      expect(await page.locator('html').getAttribute('data-density') === 'compact', 'Compact reading survives reload');
      expect(await page.locator('[data-density-choice="compact"]').getAttribute('aria-pressed') === 'true', 'Selected density is announced');
      await page.locator('[data-density-choice="comfortable"]').click();
    }
  }
  if (await page.locator('header .comfy-nav-links').count()) await checkPhoneHeader(page, { javascript });
  await checkPaletteTypography(page);
}

// Color choices must preserve each app's fonts and heading weights.
export async function checkPaletteTypography(page) {
  const result = await page.evaluate(() => {
    const root = document.documentElement;
    const original = ['data-palette', 'data-theme'].map(name => [name, root.getAttribute(name)]);
    const elements = [...document.querySelectorAll('body, h1, h2, h3, input, button')].slice(0, 30);
    const typography = () => elements.map(element => {
      const style = getComputedStyle(element);
      return [style.fontFamily, style.fontWeight, style.fontSize];
    });
    const expected = JSON.stringify(typography());
    try {
      for (const palette of (root.dataset.palettes || '').split(' ').filter(Boolean)) {
        for (const theme of ['light', 'dark']) {
          root.setAttribute('data-palette', palette);
          root.setAttribute('data-theme', theme);
          if (JSON.stringify(typography()) !== expected) return { palette, theme };
        }
      }
      return null;
    } finally {
      for (const [name, value] of original) {
        if (value === null) root.removeAttribute(name); else root.setAttribute(name, value);
      }
    }
  });
  if (result) throw new Error(`Color choices changed typography: ${result.palette} ${result.theme}`);
}

// A phone header is one row of name and menus over one row of links.
export async function checkPhoneHeader(page, { width = 390, tallest = 124, javascript = true } = {}) {
  const expect = (value, message) => { if (!value) throw new Error(message); };
  const before = page.viewportSize();
  await page.setViewportSize({ width, height: 844 });
  await page.reload();
  const seen = await page.evaluate(() => {
    const box = node => node.getBoundingClientRect();
    const row = document.querySelector('header .comfy-nav-links');
    const header = row.closest('header');
    const links = [...row.querySelectorAll(':scope > a')].map(box);
    const controls = [...header.querySelectorAll('.brand, .comfy-menu > summary, [data-comfy-jump]')].map(box).filter(b => b.width);
    const current = row.querySelector('[aria-current]');
    const middle = b => b.top + b.height / 2;
    return {
      height: box(header).height,
      overflow: document.documentElement.scrollWidth - document.documentElement.clientWidth,
      linkRows: new Set(links.map(b => Math.round(middle(b)))).size,
      shortest: Math.min(...links.map(b => b.height), ...controls.slice(1).map(b => b.height)),
      controlsShareRow: controls.every(b => Math.abs(middle(b) - middle(controls[0])) < 4),
      currentVisible: !current || (box(current).left >= box(row).left - 1 && box(current).right <= box(row).right + 1),
    };
  });
  expect(seen.height <= tallest, `The phone header is ${seen.height}px tall`);
  expect(seen.overflow <= 0, 'The phone header does not widen the page');
  expect(seen.linkRows === 1, 'Header links stay in one row');
  expect(seen.controlsShareRow, 'The name and menus share a row');
  expect(seen.shortest >= 43.5, 'Header links and menus are easy to tap');
  if (javascript) expect(seen.currentVisible, 'The current page is in view');
  if (before) await page.setViewportSize(before);
  await page.reload();
}
