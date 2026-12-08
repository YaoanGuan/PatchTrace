import { useId, useMemo } from 'react';
import { layoutGraph, type LayoutEdgeInput, type LayoutNodeInput } from './graphLayout';

// GraphCanvas renders the provenance DAG as a layered node-link diagram. It is
// deliberately dependency-free: the graph protocol is small, and a plain SVG
// keeps the panel readable without pulling a layout library into the bundle.

type GraphCanvasProps = {
    nodes: LayoutNodeInput[];
    edges: LayoutEdgeInput[];
    compact?: boolean;
    highlightIds?: Set<string>;
    selectedId?: string;
    onSelect?: (id: string) => void;
};

const TYPE_LABELS: Record<string, string> = {
    origin: '项目起点',
    patch_profile: '补丁档案',
    constraint: '约束',
    exploit_idea: '利用思路',
    observation: '验证观测',
    verdict: '判决',
    rule_hit: '规则命中',
    finding: '发现',
    goal: '完成目标',
    gap: '信息缺口',
    human_intent: '人类意图',
    scene_template: '场景模板',
    external_feedback: '外部反馈',
};

const NODE_COLORS: Record<string, string> = {
    origin: '#56c8e8',
    patch_profile: '#d9a94a',
    constraint: '#9fb4d8',
    exploit_idea: '#e0a45c',
    observation: '#7aa2c8',
    verdict: '#e06c75',
    finding: '#e06c75',
    rule_hit: '#5fbf8a',
    goal: '#d9a94a',
    gap: '#8b93a7',
    human_intent: '#8b93a7',
};

const EDGE_COLORS: Record<string, string> = {
    derive: '#d9a94a',
    support: '#5fbf8a',
    refute: '#e06c75',
    block: '#8b93a7',
    produce: '#56c8e8',
};

const EDGE_LABELS: Record<string, string> = {
    derive: '推导',
    support: '支持',
    refute: '反证',
    block: '阻塞',
    produce: '产出',
};

function nodeColor(node: LayoutNodeInput): string {
    const kind = String(node.kind || '').toLowerCase();
    if (kind === 'intent') return '#56c8e8';
    if (kind === 'hint') return '#8b93a7';
    const type = String(node.type || '').toLowerCase();
    return NODE_COLORS[type] || '#8b93a7';
}

function typeLabel(node: LayoutNodeInput): string {
    const kind = String(node.kind || '').toLowerCase();
    if (kind === 'intent') return '意图';
    if (kind === 'hint') return '提示';
    const type = String(node.type || '').toLowerCase();
    return TYPE_LABELS[type] || type || '节点';
}

function clip(value: string, max: number): string {
    const text = String(value || '').replace(/\s+/g, ' ').trim();
    if (!text) return '—';
    return text.length > max ? `${text.slice(0, max - 1)}…` : text;
}

function edgeColor(kind?: string): string {
    return EDGE_COLORS[String(kind || '').toLowerCase()] || '#8b93a7';
}

export default function GraphCanvas({
    nodes,
    edges,
    compact = false,
    highlightIds,
    selectedId,
    onSelect,
}: GraphCanvasProps) {
    const uid = useId().replace(/:/g, '');
    const layout = useMemo(() => layoutGraph(nodes, edges, { compact }), [nodes, edges, compact]);
    const positions = useMemo(() => new Map(layout.nodes.map(n => [n.id, n])), [layout]);

    const drawnEdges = useMemo(
        () => edges.filter(e => positions.has(e.from) && positions.has(e.to) && e.from !== e.to),
        [edges, positions],
    );

    const dimmed = !!highlightIds && highlightIds.size > 0;
    const edgeKinds = useMemo(
        () => Array.from(new Set(drawnEdges.map(e => String(e.kind || '').toLowerCase() || 'unknown'))),
        [drawnEdges],
    );

    if (nodes.length === 0) {
        return (
            <div className={`rounded-md border border-dashed border-border bg-background/20 ${compact ? 'p-3' : 'p-6'} text-center text-xs text-muted-foreground`}>
                暂无节点。bootstrap 运行后会写入补丁档案、利用思路与意图。
            </div>
        );
    }

    return (
        <div>
            <div className="overflow-auto rounded-md border border-border/60 bg-background/30">
                <svg
                    width={layout.width}
                    height={layout.height}
                    role="img"
                    aria-label={`溯源图，共 ${layout.nodes.length} 个节点、${drawnEdges.length} 条边`}
                    style={{ display: 'block' }}
                >
                    <defs>
                        {edgeKinds.map(kind => (
                            <marker
                                key={kind}
                                id={`${uid}-arrow-${kind || 'unknown'}`}
                                viewBox="0 0 10 10"
                                refX="9"
                                refY="5"
                                markerWidth="6"
                                markerHeight="6"
                                orient="auto-start-reverse"
                            >
                                <path d="M 0 0 L 10 5 L 0 10 z" fill={edgeColor(kind)} />
                            </marker>
                        ))}
                    </defs>

                    <g>
                        {drawnEdges.map((edge, idx) => {
                            const from = positions.get(edge.from)!;
                            const to = positions.get(edge.to)!;
                            const kind = String(edge.kind || '').toLowerCase() || 'unknown';
                            const color = edgeColor(kind);
                            const highlighted = !dimmed || (highlightIds!.has(edge.from) && highlightIds!.has(edge.to));
                            let d: string;
                            let mx: number;
                            let my: number;
                            if (to.x >= from.x + from.w) {
                                const x1 = from.x + from.w;
                                const y1 = from.y + from.h / 2;
                                const x2 = to.x;
                                const y2 = to.y + to.h / 2;
                                const dx = Math.max(24, (x2 - x1) / 2);
                                d = `M ${x1} ${y1} C ${x1 + dx} ${y1} ${x2 - dx} ${y2} ${x2} ${y2}`;
                                mx = (x1 + x2) / 2;
                                my = (y1 + y2) / 2 - 4;
                            } else {
                                const x1 = from.x + from.w / 2;
                                const y1 = from.y + from.h;
                                const x2 = to.x + to.w / 2;
                                const y2 = to.y;
                                const bend = Math.max(36, Math.abs(y2 - y1) / 2);
                                d = `M ${x1} ${y1} C ${x1} ${y1 + bend} ${x2} ${y2 - bend} ${x2} ${y2}`;
                                mx = (x1 + x2) / 2;
                                my = (y1 + y2) / 2;
                            }
                            return (
                                <g key={`${edge.from}-${edge.to}-${edge.kind}-${idx}`} opacity={highlighted ? 0.95 : 0.2}>
                                    <path
                                        d={d}
                                        fill="none"
                                        stroke={color}
                                        strokeWidth={1.4}
                                        strokeDasharray={kind === 'block' ? '4 3' : undefined}
                                        markerEnd={`url(#${uid}-arrow-${kind || 'unknown'})`}
                                    />
                                    {!compact ? (
                                        <text x={mx} y={my} textAnchor="middle" fontSize={9} fill={color}>
                                            {EDGE_LABELS[kind] || kind || '边'}
                                        </text>
                                    ) : null}
                                </g>
                            );
                        })}
                    </g>

                    <g>
                        {layout.nodes.map(node => {
                            const color = nodeColor(node);
                            const highlighted = !dimmed || highlightIds!.has(node.id);
                            const selected = selectedId === node.id;
                            const titleText = `${typeLabel(node)} · ${node.id}${node.content ? `\n${node.content}` : ''}`;
                            return (
                                <g
                                    key={node.id}
                                    opacity={highlighted ? 1 : 0.35}
                                    role={onSelect ? 'button' : undefined}
                                    tabIndex={onSelect ? 0 : undefined}
                                    style={{ cursor: onSelect ? 'pointer' : 'default' }}
                                    onClick={onSelect ? () => onSelect(node.id) : undefined}
                                    onKeyDown={onSelect ? (e) => {
                                        if (e.key === 'Enter' || e.key === ' ') {
                                            e.preventDefault();
                                            onSelect(node.id);
                                        }
                                    } : undefined}
                                >
                                    <title>{titleText}</title>
                                    <rect
                                        x={node.x}
                                        y={node.y}
                                        width={node.w}
                                        height={node.h}
                                        rx={8}
                                        fill="#0b1220"
                                        stroke={selected ? '#f6c453' : color}
                                        strokeWidth={selected ? 2.4 : 1.2}
                                    />
                                    <text x={node.x + 10} y={node.y + (compact ? 16 : 18)} fontSize={compact ? 10 : 11} fontWeight={600} fill={color}>
                                        {typeLabel(node)}
                                    </text>
                                    <text
                                        x={node.x + node.w - 10}
                                        y={node.y + (compact ? 16 : 18)}
                                        textAnchor="end"
                                        fontSize={9}
                                        fill="#7f8aa3"
                                        fontFamily="ui-monospace, SFMono-Regular, Menlo, Consolas, monospace"
                                    >
                                        {clip(node.id, compact ? 9 : 13)}
                                    </text>
                                    <text x={node.x + 10} y={node.y + (compact ? 32 : 36)} fontSize={compact ? 9 : 10} fill="#c7d0de">
                                        {clip(node.content || '', compact ? 13 : 21)}
                                    </text>
                                    {!compact ? (
                                        <text x={node.x + 10} y={node.y + 53} fontSize={9} fill="#8b93a7">
                                            {node.state || (String(node.kind || '') === 'fact' ? 'fact' : String(node.kind || 'node'))}
                                        </text>
                                    ) : null}
                                </g>
                            );
                        })}
                    </g>
                </svg>
            </div>

            <div className="mt-2 flex flex-wrap items-center gap-x-3 gap-y-1 text-[10px] text-muted-foreground">
                {(['derive', 'support', 'refute', 'block', 'produce'] as const).map(kind => (
                    <span key={kind} className="inline-flex items-center gap-1">
                        <span className="inline-block h-0.5 w-4" style={{ background: EDGE_COLORS[kind] }} />
                        {EDGE_LABELS[kind]}
                    </span>
                ))}
                <span className="inline-flex items-center gap-1">
                    <span className="inline-block h-2 w-2 rounded-sm border border-primary" />
                    意图
                </span>
                <span className="inline-flex items-center gap-1">
                    <span className="inline-block h-2 w-2 rounded-sm border border-[#d9a94a]" />
                    事实
                </span>
                {onSelect ? <span>点击节点查看溯源链</span> : null}
            </div>
        </div>
    );
}
