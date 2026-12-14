// Keyed rendering of the board rows (docs/dev/spec/ui.md "Keyed rendering"): a fresh build is laid over the live DOM so
// that only changed rows are replaced and every other node keeps its identity.

// KEY names a node's key among its siblings (a row's is its task id); KEYED marks a container whose children are keyed.
export const KEY = 'data-key';
export const KEYED = 'data-keyed';

const keyOf = (n) => (n.nodeType === 1 ? n.getAttribute(KEY) : null);

// patch returns the node to show for next: old when equal, old with next's attributes and children when both are
// keyed containers, else next.
export function patch(old, next) {
  if (!old || old.nodeName !== next.nodeName) return next;
  if (old.isEqualNode(next)) return old;
  if (!old.hasAttribute(KEYED) || !next.hasAttribute(KEYED)) return next;
  for (const name of old.getAttributeNames()) if (!next.hasAttribute(name)) old.removeAttribute(name);
  for (const name of next.getAttributeNames()) if (old.getAttribute(name) !== next.getAttribute(name)) old.setAttribute(name, next.getAttribute(name));
  reconcile(old, [...next.childNodes]);
  return old;
}

// reconcile lays nodes over parent's children: a keyed node reuses the old child of its key through patch; a node
// without a key is new. It returns the nodes now shown.
export function reconcile(parent, nodes) {
  const old = new Map();
  for (const c of parent.childNodes) if (keyOf(c) !== null) old.set(keyOf(c), c);
  const shown = nodes.map((n) => {
    const k = keyOf(n);
    if (k === null) return n;
    const o = old.get(k);
    old.delete(k);
    return patch(o, n);
  });
  place(parent, shown);
  return shown;
}

// place makes nodes the children of parent in order: a child not among them is removed, a kept one is moved only when
// out of order.
export function place(parent, nodes) {
  const keep = new Set(nodes);
  for (const c of [...parent.childNodes]) if (!keep.has(c)) c.remove();
  let at = parent.firstChild;
  for (const n of nodes) {
    if (n === at) { at = at.nextSibling; continue; }
    parent.insertBefore(n, at);
  }
}
