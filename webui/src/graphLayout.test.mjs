import test from 'node:test';
import assert from 'node:assert/strict';
import { layoutGraph } from './graphLayout.ts';

const node = (id, type, kind = 'fact', content = '') => ({ id, type, kind, content });

test('layoutGraph places a derivation chain in increasing layers', () => {
    const nodes = [
        node('origin', 'origin'),
        node('patch', 'patch_profile'),
        node('idea', 'exploit_idea'),
        node('obs', 'observation'),
        node('verdict', 'verdict'),
    ];
    const edges = [
        { from: 'origin', to: 'patch', kind: 'produce' },
        { from: 'patch', to: 'idea', kind: 'derive' },
        { from: 'idea', to: 'obs', kind: 'derive' },
        { from: 'obs', to: 'verdict', kind: 'support' },
    ];

    const layout = layoutGraph(nodes, edges);
    const byId = new Map(layout.nodes.map(n => [n.id, n]));
    const chain = ['origin', 'patch', 'idea', 'obs', 'verdict'].map(id => byId.get(id));

    assert.deepEqual([0, 1, 2, 3, 4], chain.map(n => n.layer));
    for (let i = 1; i < chain.length; i += 1) {
        assert.ok(chain[i - 1].x < chain[i].x);
    }
    assert.ok(layout.width > 0);
    assert.ok(layout.height > 0);
    assert.equal(layout.layers, 5);
});

test('layoutGraph keeps detached nodes at their type baseline', () => {
    const nodes = [
        node('h1', 'gap', 'hint'),
        node('p1', 'patch_profile'),
        node('v1', 'verdict'),
    ];

    const layout = layoutGraph(nodes, []);
    const byId = new Map(layout.nodes.map(n => [n.id, n]));

    assert.equal(byId.get('h1').layer, 0);
    assert.equal(byId.get('p1').layer, 1);
    assert.equal(byId.get('v1').layer, 4);
});

test('layoutGraph ignores edges whose endpoints are missing', () => {
    const nodes = [node('a', 'origin'), node('b', 'patch_profile')];
    const edges = [{ from: 'a', to: 'ghost', kind: 'derive' }, { from: 'ghost', to: 'b', kind: 'derive' }];

    const layout = layoutGraph(nodes, edges);
    const byId = new Map(layout.nodes.map(n => [n.id, n]));

    assert.equal(layout.nodes.length, 2);
    assert.equal(byId.get('b').layer, 1);
});

test('layoutGraph survives a cycle without dropping nodes', () => {
    const nodes = [node('a', 'observation'), node('b', 'verdict')];
    const edges = [{ from: 'a', to: 'b', kind: 'derive' }, { from: 'b', to: 'a', kind: 'derive' }];

    const layout = layoutGraph(nodes, edges);

    assert.equal(layout.nodes.length, 2);
    assert.ok(layout.width > 0);
    assert.ok(layout.height > 0);
});

test('layoutGraph wraps an oversized layer into sub-columns', () => {
    const nodes = [node('origin', 'origin')];
    const edges = [];
    for (let i = 0; i < 25; i += 1) {
        nodes.push(node(`f${String(i).padStart(3, '0')}`, 'observation'));
        edges.push({ from: 'origin', to: `f${String(i).padStart(3, '0')}`, kind: 'produce' });
    }

    const layout = layoutGraph(nodes, edges, { maxRows: 10 });
    const facts = layout.nodes.filter(n => n.id !== 'origin');
    const xs = new Set(facts.map(n => n.x));
    const rows = Math.max(...facts.map(n => n.row));

    assert.equal(xs.size, 3, '25 facts wrap into three sub-columns');
    assert.equal(rows, 9, 'each sub-column keeps at most ten rows');
    assert.ok(layout.height < 1500, `height ${layout.height} stays bounded`);
});

test('layoutGraph compact mode uses smaller nodes', () => {
    const nodes = [node('a', 'origin'), node('b', 'patch_profile')];
    const edges = [{ from: 'a', to: 'b', kind: 'produce' }];

    const full = layoutGraph(nodes, edges);
    const compact = layoutGraph(nodes, edges, { compact: true });

    assert.ok(compact.nodes[0].w < full.nodes[0].w);
    assert.ok(compact.nodes[0].h < full.nodes[0].h);
});
