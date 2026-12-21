'use strict';

// The rules of the 390 px phone check (docs/design/ui-spec.md I2-1.1, docs/arch/standards.md):
// no page-level sideways scroll and no visible tap target under 44 x 44 px.
// measurePage runs inside the browser; findViolations is plain data in, plain data out, so the
// rules are unit tested without a browser (checker.test.cjs).
//
// "Page-level sideways scroll" is checked on the document and on every page scroller: the app shell
// (views/layouts/shell.templ) keeps the document fixed and scrolls <main>, so a page wider than the
// phone would scroll <main> sideways while documentElement.scrollWidth still equals innerWidth.
// A wide table or chip row inside its own overflow-x-auto box does not widen <main> and passes.
// A box with overflow hidden that cuts its content off sideways (a rounded card around a table)
// fails too: the page does not scroll, but the cut-off content cannot be reached at all.

const VIEWPORT = Object.freeze({ width: 390, height: 844 });
const MIN_TARGET_PX = 44;
// Sub-pixel layout rounding (a 43.99 px box from a 44 px rule) is not a failure.
const TOLERANCE_PX = 0.5;

// measurePage is serialised into the page by puppeteer, so it may only use browser globals.
// viewportWidth is the phone width the page was opened at. It is passed in because a phone (and
// Chrome's mobile emulation) zooms out to fit a page that is too wide, and window.innerWidth then
// grows with the page instead of exposing it.
function measurePage(viewportWidth) {
  const SELECTOR = [
    'a[href]',
    'button',
    'input:not([type="hidden"])',
    'select',
    'textarea',
    'summary',
    '[role="button"]',
    '[role="link"]',
    '[role="tab"]',
    '[role="menuitem"]',
    '[role="switch"]',
    '[role="checkbox"]',
    '[role="radio"]',
  ].join(',');

  const describe = (el, withText = true) => {
    let out = el.tagName.toLowerCase();
    if (el.id) out += '#' + el.id;
    const cls = (el.getAttribute('class') || '').trim().split(/\s+/).filter(Boolean).slice(0, 3);
    if (cls.length) out += '.' + cls.join('.');
    if (!withText) return out;
    const text = (el.innerText || el.value || el.getAttribute('aria-label') || '').trim().replace(/\s+/g, ' ');
    if (text) out += ' "' + text.slice(0, 40) + '"';
    return out;
  };

  const isHidden = (el) => {
    if (el.closest('[aria-hidden="true"], [inert], template')) return true;
    if (typeof el.checkVisibility === 'function' &&
        !el.checkVisibility({ checkOpacity: true, checkVisibilityCSS: true })) {
      return true;
    }
    const rect = el.getBoundingClientRect();
    // Screen-reader-only content (sr-only is a 1 px clipped box) is not a tap target.
    if (rect.width <= 1 || rect.height <= 1) return true;
    // Off-canvas content (a closed drawer) cannot be tapped.
    if (rect.right <= 0 || rect.left >= (viewportWidth || window.innerWidth)) return true;
    return false;
  };

  // A text link inside a sentence is exempt (ui-spec I2-1.1): it is inline and its block has
  // other text around it.
  const isInlineTextLink = (el) => {
    if (el.tagName !== 'A') return false;
    if (getComputedStyle(el).display !== 'inline') return false;
    const block = el.closest('p, li, td, dd, span, small, label, div');
    if (!block) return false;
    const own = (el.textContent || '').trim().length;
    const all = (block.textContent || '').trim().length;
    return all > own;
  };

  // A checkbox or radio is tapped through its label, so the label's box counts.
  const targetBox = (el) => {
    const rect = el.getBoundingClientRect();
    if (el.tagName === 'INPUT' && (el.type === 'checkbox' || el.type === 'radio')) {
      const label = el.closest('label') || (el.id && document.querySelector('label[for="' + CSS.escape(el.id) + '"]'));
      if (label) {
        const l = label.getBoundingClientRect();
        return { width: Math.max(rect.width, l.width), height: Math.max(rect.height, l.height) };
      }
    }
    return { width: rect.width, height: rect.height };
  };

  const targets = [];
  for (const el of document.querySelectorAll(SELECTOR)) {
    if (isHidden(el) || isInlineTextLink(el)) continue;
    // A control inside another counted target (an icon inside a button) is measured once.
    const parentTarget = el.parentElement && el.parentElement.closest(SELECTOR);
    if (parentTarget && !isHidden(parentTarget)) continue;
    const box = targetBox(el);
    targets.push({ element: describe(el), width: box.width, height: box.height });
  }

  // isRendered is isHidden without the off-screen rule: content cut off past the right edge is
  // exactly what the clip check looks for.
  const isRendered = (el) => {
    if (el.closest('[aria-hidden="true"], [inert], template')) return false;
    if (typeof el.checkVisibility === 'function' &&
        !el.checkVisibility({ checkOpacity: true, checkVisibilityCSS: true })) {
      return false;
    }
    const rect = el.getBoundingClientRect();
    return rect.width > 1 && rect.height > 1;
  };
  // Content is text, a control or a picture; an empty decoration (a blurred glow) is not.
  const isContent = (el) =>
    isRendered(el) &&
    ((el.textContent || '').trim() !== '' || el.matches(SELECTOR + ',img,svg,canvas,video'));

  // The elements that stick out furthest past a scroller's right edge, to say what to fix.
  const widest = (root, edge, contentOnly = false) => {
    const out = [];
    for (const el of root.querySelectorAll('*')) {
      if (contentOnly && !isContent(el)) continue;
      const right = el.getBoundingClientRect().right;
      if (right > edge + 1) out.push({ el, right });
    }
    out.sort((a, b) => b.right - a.right);
    // Report the innermost of equally wide boxes: the cause, not every ancestor around it.
    return out
      .filter((o) => !out.some((other) => other !== o && other.right >= o.right && o.el.contains(other.el)))
      .slice(0, 3)
      .map((o) => describe(o.el) + ' (right edge ' + Math.round(o.right) + 'px)');
  };

  const scrollers = [];
  for (const el of document.querySelectorAll('main, [data-page-scroller]')) {
    if (el.scrollWidth > el.clientWidth) {
      scrollers.push({
        element: describe(el, false),
        scrollWidth: el.scrollWidth,
        clientWidth: el.clientWidth,
        causes: widest(el, el.getBoundingClientRect().left + el.clientWidth),
      });
    }
  }

  // A box with overflow-x hidden or clip whose content is wider than it cuts that content off with
  // no way to scroll to it (a rounded card around a table). A truncate box (text-overflow: ellipsis)
  // shows that it is cut and is left alone.
  const clipped = [];
  for (const el of document.querySelectorAll('body *')) {
    const style = getComputedStyle(el);
    if (style.overflowX !== 'hidden' && style.overflowX !== 'clip') continue;
    if (style.textOverflow === 'ellipsis' || el.scrollWidth <= el.clientWidth + 1) continue;
    if (isHidden(el)) continue;
    const edge = el.getBoundingClientRect().left + el.clientLeft + el.clientWidth;
    const causes = widest(el, edge, true);
    // Overflow only from hidden boxes (a closed drawer, a translated slide) or empty decorations
    // (a glow) is not lost content. No box past the edge at all means text runs past it, which is.
    if (!causes.length && widest(el, edge).length) continue;
    clipped.push({ element: describe(el, false), scrollWidth: el.scrollWidth, clientWidth: el.clientWidth, causes });
  }

  const doc = document.documentElement;
  const width = Math.min(window.innerWidth, doc.clientWidth, viewportWidth || Infinity);
  return {
    url: location.pathname + location.search,
    scrollWidth: doc.scrollWidth,
    innerWidth: width,
    causes: doc.scrollWidth > width ? widest(document.body, width) : [],
    scrollers,
    clipped,
    targets,
  };
}

// findViolations turns one page measurement into a list of human-readable failures.
function findViolations(measurement) {
  const violations = [];
  const because = (causes) => (causes && causes.length ? `; widest: ${causes.join(', ')}` : '');
  if (measurement.scrollWidth > measurement.innerWidth) {
    violations.push(
      `page scrolls sideways: scrollWidth ${measurement.scrollWidth}px > innerWidth ${measurement.innerWidth}px` +
        because(measurement.causes),
    );
  }
  for (const s of measurement.scrollers || []) {
    if (s.scrollWidth > s.clientWidth) {
      violations.push(
        `page scroller ${s.element} scrolls sideways: scrollWidth ${s.scrollWidth}px > clientWidth ${s.clientWidth}px` +
          because(s.causes),
      );
    }
  }
  for (const c of measurement.clipped || []) {
    violations.push(
      `${c.element} cuts off its content sideways: scrollWidth ${c.scrollWidth}px > clientWidth ${c.clientWidth}px` +
        because(c.causes),
    );
  }
  for (const t of measurement.targets || []) {
    if (t.width + TOLERANCE_PX < MIN_TARGET_PX || t.height + TOLERANCE_PX < MIN_TARGET_PX) {
      violations.push(
        `tap target ${Math.round(t.width)}x${Math.round(t.height)}px is under ${MIN_TARGET_PX}x${MIN_TARGET_PX}px: ${t.element}`,
      );
    }
  }
  return violations;
}

module.exports = { VIEWPORT, MIN_TARGET_PX, measurePage, findViolations };
