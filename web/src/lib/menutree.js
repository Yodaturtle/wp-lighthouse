// Entries of a menu as a tree: every entry carries its own list "children". The functions return
// a new tree and leave the one passed in untouched. A place is the path of indexes from the top.

const clone = (nodes) => nodes.map((n) => ({ ...n, children: clone(n.children || []) }));

// The entries in the order they are shown, with their depth and place.
export function flatten(nodes, depth = 0, path = []) {
  const out = [];
  nodes.forEach((n, i) => {
    const place = [...path, i];
    out.push({ node: n, depth, path: place, first: i === 0, last: i === nodes.length - 1 });
    out.push(...flatten(n.children || [], depth + 1, place));
  });
  return out;
}

function siblings(tree, path) {
  let list = tree;
  for (const i of path.slice(0, -1)) list = list[i].children;
  return list;
}

export function nodeAt(tree, path) {
  return siblings(tree, path)[path[path.length - 1]];
}

// Entries below which nothing may stand (blocks of a navigation that are no links).
const leaf = (n) => n.kind === 'block';

export const depthOf = (nodes) => (nodes || []).reduce((d, n) => Math.max(d, 1 + depthOf(n.children)), 0);

export function canMove(tree, path, how, maxDepth = 8) {
  const i = path[path.length - 1];
  const list = siblings(tree, path);
  const node = list[i];
  if (how === 'up') return i > 0;
  if (how === 'down') return i < list.length - 1;
  if (how === 'out') return path.length > 1;
  if (how === 'in') return i > 0 && !leaf(list[i - 1]) && path.length + depthOf(node.children) < maxDepth;
  return false;
}

// up and down within the same level; in: below the entry before; out: after the entry above.
export function move(tree, path, how) {
  const next = clone(tree);
  const i = path[path.length - 1];
  const list = siblings(next, path);
  const [node] = list.splice(i, 1);
  if (how === 'up') list.splice(i - 1, 0, node);
  else if (how === 'down') list.splice(i + 1, 0, node);
  else if (how === 'in') list[i - 1].children.push(node);
  else if (how === 'out') {
    const parentPath = path.slice(0, -1);
    const outer = siblings(next, parentPath);
    outer.splice(parentPath[parentPath.length - 1] + 1, 0, node);
  }
  return next;
}

// The list that holds a node, found by the node itself.
function holderOf(nodes, node) {
  if (nodes.includes(node)) return nodes;
  for (const n of nodes) {
    const found = holderOf(n.children || [], node);
    if (found) return found;
  }
  return null;
}

// Whether an entry may be dropped before, after or inside another one: not into itself or below
// itself, not inside an entry that takes none, and not deeper than the menu allows.
export function canDrop(tree, from, to, place, maxDepth = 8) {
  if (to.length >= from.length && from.every((v, i) => to[i] === v)) return false;
  const target = nodeAt(tree, to);
  if (place === 'inside' && leaf(target)) return false;
  const level = place === 'inside' ? to.length + 1 : to.length;
  return level + depthOf(nodeAt(tree, from).children) <= maxDepth;
}

// Puts an entry, with what is below it, before, after or inside another one.
export function moveTo(tree, from, to, place) {
  const next = clone(tree);
  const target = nodeAt(next, to);
  const list = siblings(next, from);
  const [node] = list.splice(from[from.length - 1], 1);
  if (place === 'inside') {
    target.children.push(node);
    return next;
  }
  const holder = holderOf(next, target);
  holder.splice(holder.indexOf(target) + (place === 'after' ? 1 : 0), 0, node);
  return next;
}

// Removes an entry; the entries below it move up to its place.
export function remove(tree, path) {
  const next = clone(tree);
  const i = path[path.length - 1];
  const list = siblings(next, path);
  const [node] = list.splice(i, 1);
  list.splice(i, 0, ...(node.children || []));
  return next;
}

export function replace(tree, path, values) {
  const next = clone(tree);
  const list = siblings(next, path);
  const i = path[path.length - 1];
  list[i] = { ...list[i], ...values };
  return next;
}

// Adds an entry at the end of the top level.
export function append(tree, node) {
  return [...clone(tree), { ...node, children: [] }];
}

export const count = (nodes) => (nodes || []).reduce((c, n) => c + 1 + count(n.children), 0);

// The entries as the site takes them.
export function forSite(nodes) {
  return (nodes || []).map((n) => ({
    id: n.id || 0,
    key: n.key || '',
    kind: n.kind,
    object: n.object || '',
    object_id: n.object_id || 0,
    title: n.title || '',
    url: n.url || '',
    blank: !!n.blank,
    children: forSite(n.children)
  }));
}
