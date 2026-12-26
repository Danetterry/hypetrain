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
  const compare = (a, b) => !a.path ? 1 : !b.path ? -1 : a.label.localeCompare(b.label, 'ru');
  roots.sort(compare);
  for (const node of nodes.values()) node.children.sort(compare);
  return { roots, nodes, paths: [...nodes.keys()].filter(Boolean).sort((a, b) => a.localeCompare(b, 'ru')) };
}
