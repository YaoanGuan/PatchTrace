// Layered layout for the provenance graph. The graph protocol is a DAG of
// facts, intents, hints and typed edges; the UI draws it left-to-right by
// dependency depth so a finding can be read back to its origin.

export type LayoutNodeInput = {
    id: string;
    kind?: string;
    type?: string;
    content?: string;
    state?: string;
};

export type LayoutEdgeInput = {
    from: string;
    to: string;
    kind?: string;
};

export type LayoutOptions = {
    compact?: boolean;
    // Max nodes stacked vertically before a column wraps into the next slot.
    maxRows?: number;
};

export type LaidOutNode = LayoutNodeInput & {
    x: number;
    y: number;
    w: number;
    h: number;
    layer: number;
    row: number;
};

export type GraphLayout = {
    nodes: LaidOutNode[];
    width: number;
    height: number;
    layers: number;
};

const TYPE_LAYER: Record<string, number> = {
    origin: 0,
    hint: 0,
    patch_profile: 1,
    constraint: 2,
    exploit_idea: 2,
    observation: 3,
    verdict: 4,
    rule_hit: 4,
    finding: 5,
    goal: 6,
};

const KIND_RANK: Record<string, number> = { hint: 0, fact: 1, intent: 2 };

function fallbackLayer(node: LayoutNodeInput): number {
    const kind = String(node.kind || '').toLowerCase();
    if (kind === 'hint') return 0;
    if (kind === 'intent') return 3;
    const type = String(node.type || '').toLowerCase();
    return TYPE_LAYER[type] ?? 1;
}

function typeRank(node: LayoutNodeInput): number {
    const type = String(node.type || '').toLowerCase();
    return TYPE_LAYER[type] ?? 9;
}

// layoutGraph assigns every node to a dependency column and orders rows inside
// each column. Unknown edge endpoints are ignored so a partial snapshot still
// renders instead of throwing.
export function layoutGraph(
    inputNodes: LayoutNodeInput[],
    inputEdges: LayoutEdgeInput[],
    options: LayoutOptions = {},
): GraphLayout {
    const compact = options.compact === true;
    const w = compact ? 156 : 210;
    const h = compact ? 48 : 66;
    const gapX = compact ? 56 : 92;
    const gapY = compact ? 18 : 28;
    const pad = compact ? 14 : 22;

    const nodes = inputNodes.map(n => ({ ...n }));
    const byId = new Map(nodes.map(n => [n.id, n]));
    const edges = inputEdges.filter(
        e => e && e.from !== e.to && byId.has(e.from) && byId.has(e.to),
    );

    const outgoing = new Map<string, string[]>();
    const indegree = new Map<string, number>();
    for (const node of nodes) {
        indegree.set(node.id, 0);
    }
    for (const e of edges) {
        outgoing.set(e.from, [...(outgoing.get(e.from) || []), e.to]);
        indegree.set(e.to, (indegree.get(e.to) || 0) + 1);
    }

    const layer = new Map<string, number>();
    for (const node of nodes) {
        layer.set(node.id, fallbackLayer(node));
    }

    // Longest-path layering over the DAG. A node never moves left of its
    // type baseline, so patch_profile stays after origin even when the edge is
    // missing from a partial snapshot.
    const queue: string[] = [];
    const pending = new Map(indegree);
    for (const node of nodes) {
        if ((pending.get(node.id) || 0) === 0) queue.push(node.id);
    }
    const visited = new Set<string>();
    while (queue.length > 0) {
        const id = queue.shift() as string;
        if (visited.has(id)) continue;
        visited.add(id);
        const base = layer.get(id) ?? 0;
        for (const to of outgoing.get(id) || []) {
            layer.set(to, Math.max(layer.get(to) ?? 0, base + 1, fallbackLayer(byId.get(to)!)));
            const next = (pending.get(to) || 0) - 1;
            pending.set(to, next);
            if (next <= 0) queue.push(to);
        }
    }

    // Cycles are not expected, but a corrupt snapshot must still render: every
    // unvisited node keeps its type baseline and is added to its column.
    const columns = new Map<number, LayoutNodeInput[]>();
    for (const node of nodes) {
        const col = layer.get(node.id) ?? fallbackLayer(node);
        columns.set(col, [...(columns.get(col) || []), node]);
    }

    const sortedLayers = Array.from(columns.keys()).sort((a, b) => a - b);
    // A provenance layer can hold dozens of sibling facts (one patch fanning
    // into many observations). Stacking them in a single infinite column makes
    // the diagram unreadable, so each layer wraps into sub-columns that share
    // its horizontal position band.
    const rowsPerColumn = Math.max(1, options.maxRows ?? (compact ? 6 : 10));
    const laidOut: LaidOutNode[] = [];
    let slot = 0;
    for (const col of sortedLayers) {
        const column = (columns.get(col) || []).slice().sort((a, b) => {
            const kindDiff = (KIND_RANK[String(a.kind || '').toLowerCase()] ?? 9)
                - (KIND_RANK[String(b.kind || '').toLowerCase()] ?? 9);
            if (kindDiff !== 0) return kindDiff;
            const typeDiff = typeRank(a) - typeRank(b);
            if (typeDiff !== 0) return typeDiff;
            return String(a.id).localeCompare(String(b.id));
        });
        for (let offset = 0; offset < column.length; offset += rowsPerColumn) {
            const chunk = column.slice(offset, offset + rowsPerColumn);
            const x = pad + slot * (w + gapX);
            chunk.forEach((node, row) => {
                laidOut.push({
                    ...node,
                    x,
                    y: pad + row * (h + gapY),
                    w,
                    h,
                    layer: col,
                    row,
                });
            });
            slot += 1;
        }
    }

    const layerCount = sortedLayers.length > 0 ? (sortedLayers[sortedLayers.length - 1] + 1) : 0;
    const slotCount = Math.max(1, slot);
    const maxRows = Math.min(
        Math.max(1, ...sortedLayers.map(col => (columns.get(col) || []).length)),
        rowsPerColumn,
    );
    const width = pad * 2 + slotCount * w + Math.max(0, slotCount - 1) * gapX;
    const height = pad * 2 + maxRows * h + Math.max(0, maxRows - 1) * gapY;

    return {
        nodes: laidOut.sort((a, b) => (a.layer - b.layer) || (a.row - b.row)),
        width: Math.max(width, compact ? 320 : 480),
        height: Math.max(height, compact ? 96 : 150),
        layers: layerCount,
    };
}
