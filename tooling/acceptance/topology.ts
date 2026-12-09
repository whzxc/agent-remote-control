import type { TopologyView } from './ui-types.ts';

export function representedTopologyRoots(topology: TopologyView | null | undefined, side: number) {
  const visible = (topology?.nodes ?? [])
    .filter((node) => node.side === side && !node.parent && !node.group && node.position)
    .map((node) => node.id);
  const folded = (topology?.groups ?? [])
    .filter((group) => group.side === side && !group.parent && group.folded && group.position)
    .flatMap((group) => group.members);
  return [...new Set([...visible, ...folded])];
}
