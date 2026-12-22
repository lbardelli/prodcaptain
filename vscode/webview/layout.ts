// Places a graph (ADR-007): a run's, or the journey graph. dagre lays out
// each container's nodes on their own, innermost first, so a loop or a
// sub-workflow is drawn as a box around its steps. It depends only on the
// graph's shape, never on its state.
import { Graph, layout } from '@dagrejs/dagre';

/** A graph's shape: its nodes, each in its parent container or at the top, and its edges. */
export interface Shape {
  nodes: { id: string; parent?: string }[];
  edges: { from: string; to: string }[];
}

export interface Box {
  /** The top-left corner, inside the parent's box. */
  x: number;
  y: number;
  width: number;
  height: number;
}

export const STEP = { width: 220, height: 68 };
const PADDING = 20;
/** The room a container keeps above its steps for its own title and badges. */
const HEADER = 68;

/** Each node's box, by its ID. */
export function place(graph: Shape): Map<string, Box> {
  const children = new Map<string, string[]>();
  for (const n of graph.nodes) {
    const parent = n.parent ?? '';
    children.set(parent, [...(children.get(parent) ?? []), n.id]);
  }
  const boxes = new Map<string, Box>();

  /** Places the steps of a container, and returns the size they take. */
  const arrange = (container: string): { width: number; height: number } => {
    const ids = children.get(container) ?? [];
    const g = new Graph();
    g.setGraph({ rankdir: 'TB', nodesep: 24, ranksep: 32 });
    g.setDefaultEdgeLabel(() => ({}));
    for (const id of ids) {
      const inner = children.has(id) ? arrange(id) : undefined;
      g.setNode(id, inner ? { width: inner.width + 2 * PADDING, height: inner.height + HEADER + PADDING } : { ...STEP });
    }
    for (const e of graph.edges) {
      if (g.hasNode(e.from) && g.hasNode(e.to)) {
        g.setEdge(e.from, e.to);
      }
    }
    layout(g);
    let width = 0;
    let height = 0;
    const left = container === '' ? 0 : PADDING;
    const top = container === '' ? 0 : HEADER;
    for (const id of ids) {
      // dagre gives a node's centre.
      const n = g.node(id) as { x: number; y: number; width: number; height: number };
      boxes.set(id, { x: left + n.x - n.width / 2, y: top + n.y - n.height / 2, width: n.width, height: n.height });
      width = Math.max(width, n.x + n.width / 2);
      height = Math.max(height, n.y + n.height / 2);
    }
    return { width, height };
  };
  arrange('');
  return boxes;
}
