// SPDX-License-Identifier: AGPL-3.0-or-later

// Wait for the browser to land on the expected row below the start of a list.
export async function assertReadingPosition(page, selector) {
  await page.waitForFunction(selector => {
    const row = document.querySelector(selector);
    if (!row || window.scrollY <= 0) return false;
    const { top, bottom } = row.getBoundingClientRect();
    return top < window.innerHeight && bottom > 0;
  }, selector);
}
