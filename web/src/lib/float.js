// Places a dropdown next to the element that opens it. The list is laid out against the
// window, so a dialog or card that scrolls or clips its content never cuts it off. It opens
// downwards unless there is too little room below and more above.

const MARGIN = 8;
const GAP = 4;

/**
 * Computes the place of a list for an anchor element.
 * @param {Element} anchor the element the list belongs to
 * @param {object} [opts]
 * @param {'start'|'end'} [opts.align] align the list with the left or the right edge of the anchor
 * @param {number} [opts.minHeight] the least height before the list rather opens upwards
 * @param {number} [opts.maxHeight] the greatest height of the list
 * @param {number} [opts.maxWidth] the greatest width of the list
 * @param {number} [opts.width] the width of the list when it is known (needed for align end)
 * @returns {{ left: number, top?: number, bottom?: number, maxHeight: number, minWidth: number, maxWidth: number, up: boolean }}
 */
export function placeFor(anchor, opts = {}) {
  const { align = 'start', minHeight = 200, maxHeight = 320, maxWidth = 420, width } = opts;
  const r = anchor.getBoundingClientRect();
  const vw = window.innerWidth;
  const vh = window.innerHeight;
  const below = vh - r.bottom - GAP - MARGIN;
  const above = r.top - GAP - MARGIN;
  const up = below < minHeight && above > below;
  const height = Math.max(120, Math.min(maxHeight, up ? above : below));
  const widest = Math.max(r.width, Math.min(maxWidth, vw - 2 * MARGIN));
  let left;
  if (align === 'end') {
    const w = Math.min(width ?? r.width, widest);
    left = r.right - w;
  } else {
    left = r.left;
  }
  left = Math.max(MARGIN, Math.min(left, vw - Math.min(width ?? r.width, widest) - MARGIN));
  const place = { left, maxHeight: height, minWidth: Math.min(r.width, widest), maxWidth: Math.min(widest, vw - left - MARGIN), up };
  if (up) place.bottom = vh - r.top + GAP;
  else place.top = r.bottom + GAP;
  return place;
}

/** Writes a place as inline style text. */
export function placeStyle(p) {
  return `left:${p.left}px;min-width:${p.minWidth}px;max-width:${p.maxWidth}px;max-height:${p.maxHeight}px;` + (p.up ? `bottom:${p.bottom}px` : `top:${p.top}px`);
}

/** Applies a place to an element directly. */
export function applyPlace(el, p) {
  el.style.left = `${p.left}px`;
  el.style.minWidth = `${p.minWidth}px`;
  el.style.maxWidth = `${p.maxWidth}px`;
  el.style.maxHeight = `${p.maxHeight}px`;
  el.style.top = p.up ? '' : `${p.top}px`;
  el.style.bottom = p.up ? `${p.bottom}px` : '';
}

/**
 * Keeps a place up to date while the list is open: calls update on scrolling (anywhere but
 * inside the list) and on resizing. Returns the function that stops it.
 */
export function follow(update, list) {
  const onScroll = (e) => {
    if (list && e.target instanceof Node && list.contains(e.target)) return;
    update();
  };
  window.addEventListener('scroll', onScroll, true);
  window.addEventListener('resize', update);
  return () => {
    window.removeEventListener('scroll', onScroll, true);
    window.removeEventListener('resize', update);
  };
}
