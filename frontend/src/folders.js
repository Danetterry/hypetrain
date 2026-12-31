// Paths are unique across branches, labels need only be unique among siblings.
export function folderTree(paths, feeds) {
  const nodes = new Map();
  const roots = [];
  function ensure(path) {
    if (nodes.has(path)) return nodes.get(path);
    const split = path.lastIndexOf('/');
    const parent = split < 0 ? null : ensure(path.slice(0, split));
    const node = { path, label: path.slice(split + 1) || 'Без папки', children: [], members: [], count: 0, parent };
    nodes.set(path, node);
    (parent ? parent.children : roots).push(node);
    return node;
  }
  for (const path of paths) ensure(path);
  for (const feed of feeds) {
    const node = ensure(feed.folder ?? '');
    node.members.push(feed);
    for (let n = node; n; n = n.parent) n.count += feed.articles;
  }
  // The server supplies parents before their children and siblings in
  // display order. Keep unassigned feeds outside the movable tree.
  const ordered = [];
  function collect(nodes) {
    for (const node of nodes) {
      if (node.path) ordered.push(node.path);
      collect(node.children);
    }
  }
  const unassigned = nodes.get('');
  if (unassigned) roots.push(...roots.splice(roots.indexOf(unassigned), 1));
  collect(roots);
  return { roots, nodes, paths: ordered };
}

export const inBranch = (path, root) => path === root || path.startsWith(root + '/');
export const childPath = (parent, label) => parent ? parent + '/' + label : label;

// A reorder inside the original parent is valid even though its path exists.
export function occupiedMoveTarget(tree, path, parent) {
  const target = childPath(parent, path.split('/').at(-1));
  return target !== path && tree.nodes.has(target) ? target : '';
}

export function siblings(tree, parent, except) {
  const children = parent ? tree.nodes.get(parent)?.children ?? [] : tree.roots;
  return children.filter((n) => n.path && n.path !== except);
}

// Express all placements using one stable anchor, excluding the dragged
// branch before calculating the next sibling for a drop below a row.
export function dropPosition(tree, path, node, zone) {
  if (!path || (node && (!node.path || inBranch(node.path, path)))) return null;
  if (!node || zone === 'inside') return { parent: node?.path ?? '', before: '' };
  const parent = node.parent?.path ?? '';
  const choices = siblings(tree, parent, path);
  const index = choices.findIndex((n) => n.path === node.path);
  if (index < 0) return null;
  return { parent, before: choices[index + (zone === 'after' ? 1 : 0)]?.path ?? '' };
}
