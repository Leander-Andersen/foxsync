// Shared by the page tests that take pictures: an icon without a size of its own is drawn as wide as the page. pic()
// is page.screenshot() that refuses such a page.
import path from "node:path";

export async function noBigIcons(page, name = "the page") {
  const big = await page.evaluate(() =>
    [...document.querySelectorAll('svg[viewBox="0 0 24 24"], svg[viewBox="0 0 32 32"]')]
      .filter((s) => !s.classList.contains("wizard-logo")) // the fox of the first setup is meant to be large
      .map((s) => s.getBoundingClientRect())
      .filter((b) => b.width > 40 || b.height > 40)
      .map((b) => Math.round(b.width) + "x" + Math.round(b.height)),
  );
  if (big.length) throw new Error(`${name}: ${big.length} icon(s) larger than 40px (${big.slice(0, 3).join(", ")})`);
}

/**
 * Wait until colours have stopped changing (after a switch between light and dark a picture could show them half way).
 * The fill of a button being held is left alone: it takes as long as the hold.
 */
export async function settled(page) {
  await page.evaluate(() =>
    Promise.allSettled(
      document
        .getAnimations()
        .filter((a) => a instanceof CSSTransition && a.transitionProperty !== "clip-path")
        .map((a) => a.finished),
    ),
  );
}

export async function pic(page, options) {
  await settled(page);
  await noBigIcons(page, path.basename(options.path));
  const taken = await page.screenshot(options);
  // FOXSYNC_WIDE=1660 adds a picture of each desktop one at that width, for looking at them
  const wide = Number(process.env.FOXSYNC_WIDE), size = page.viewportSize();
  if (wide && size && size.width >= 1024 && size.width < wide) {
    await page.setViewportSize({ width: wide, height: size.height });
    await page.waitForTimeout(200);
    await settled(page);
    await noBigIcons(page, path.basename(options.path) + " at " + wide);
    await page.screenshot({ ...options, path: options.path.replace(/(-\d+)?\.png$/, "-" + wide + ".png") });
    await page.setViewportSize(size);
  }
  return taken;
}
