// Shared by the editor and the dependency-free Node checks. Colour values
// enter as sRGB swatches and all graph arithmetic is in linear RGB.
const Graph = (() => {
  const slots = {
    base: ['Base colour', 'rgb', [1, 1, 1]],
    glow: ['Emission', 'rgb', [0, 0, 0]],
    opacity: ['Opacity', 'float', 1],
    rough: ['Roughness', 'float', .45],
    metal: ['Metallic', 'float', 0],
    coat: ['Clearcoat', 'float', 0],
    scatter: ['Scattering', 'rgb', [0, 0, 0]],
  }
  const types = {
    color: ['Colour', 'rgb', {}],
    value: ['Value', 'float', {}],
    checker: ['UV checker', 'float', {}],
    mix: ['Mix colours', 'rgb', {
      a: ['A', 'rgb', [0, 0, 0]], b: ['B', 'rgb', [1, 1, 1]], t: ['Weight', 'float', .5]
    }],
    scale: ['Multiply', 'rgb', {a: ['Colour', 'rgb', [1, 1, 1]], t: ['Factor', 'float', 1]}],
    surface: ['Surface', null, slots],
  }
  function initial() {
    return {name: 'Lagoon enamel', mode: 'pbr', ior: 0, double: false, nodes: [
      {id: 1, type: 'color', x: 40, y: 70, value: '#10666b', links: {}},
      {id: 2, type: 'color', x: 40, y: 212, value: '#68edcc', links: {}},
      {id: 3, type: 'value', x: 40, y: 354, value: .32, links: {}},
      {id: 4, type: 'mix', x: 300, y: 90, links: {a: 1, b: 2, t: 3}},
      {id: 5, type: 'value', x: 300, y: 290, value: .26, links: {}},
      {id: 6, type: 'value', x: 300, y: 428, value: .85, links: {}},
      {id: 7, type: 'surface', x: 565, y: 90, links: {base: 4, rough: 5, coat: 6}},
    ]}
  }
  const linear = hex => hex.slice(1).match(/../g).map(v => {
    const x = parseInt(v, 16) / 255
    return x <= .04045 ? x / 12.92 : ((x + .055) / 1.055) ** 2.4
  })
  const range = (n, max) => Number.isFinite(n) && n >= 0 && n <= max
  const fail = msg => { throw new Error(msg) }
  function compile(g) {
    if (!g || !Array.isArray(g.nodes) || g.nodes.length > 128 ||
        !['pbr', 'unlit'].includes(g.mode) || typeof g.double !== 'boolean' ||
        typeof g.name !== 'string' || g.name.length > 80 ||
        !(g.ior === 0 || (range(g.ior, 3) && g.ior >= 1))) fail('Invalid graph settings')
    const nodes = new Map()
    for (const n of g.nodes) {
      if (!n || !Number.isSafeInteger(n.id) || n.id < 1 || nodes.has(n.id) ||
          !Object.hasOwn(types, n.type) || typeof n.type !== 'string' ||
          !range(n.x, 4000) || !range(n.y, 3000) || !n.links ||
          typeof n.links !== 'object' || Array.isArray(n.links)) fail('Invalid node')
      if (n.type === 'color' && (typeof n.value !== 'string' || !/^#[\da-f]{6}$/i.test(n.value))) fail('Invalid swatch')
      if (n.type === 'value' && !range(n.value, 1)) fail('Value outside 0–1')
      if (n.type === 'checker' && !(Number.isInteger(n.value) && n.value >= 1 && n.value <= 64)) fail('Invalid UV scale')
      nodes.set(n.id, n)
    }
    const roots = g.nodes.filter(n => n.type === 'surface')
    if (roots.length !== 1) fail('A graph requires one surface')
    const root = roots[0], done = new Set(), active = new Set(), order = []
    function visit(n) {
      if (active.has(n)) fail('Connection would create a cycle')
      if (done.has(n)) return
      active.add(n)
      for (const [key, id] of Object.entries(n.links)) {
        const target = nodes.get(id), slot = types[n.type][2]
        if (!target || !Object.hasOwn(slot, key) || slot[key][1] !== types[target.type][1])
          fail('Connect matching socket colours')
        visit(target)
      }
      active.delete(n)
      done.add(n)
      order.push(n)
    }
    visit(root)
    // Detached nodes still have to pass the same type and cycle checks.
    const visible = order.slice()
    g.nodes.forEach(visit)
    const code = ['#include "lit_vertex.wgsl"', '', '@fragment',
      'fn fs_main(in: LitOut) -> @location(0) vec4<f32> {',
      '    if (cell_hidden(in.clip.xy, in.fade)) { discard; }']
    const literal = x => Array.isArray(x) ? 'vec3<f32>(' + x.map(literal).join(', ') + ')' : Number.isInteger(x) ? x + '.0' : String(x)
    const refs = (n, key) => n.links[key] ? 'v' + n.links[key] : literal(types[n.type][2][key][2])
    const ops = [], values = new Map()
    const read = (n, key) => values.get(n.links[key]) ?? types[n.type][2][key][2]
    for (const n of visible) {
      const input = key => refs(n, key)
      let expr
      switch (n.type) {
        case 'color':
        case 'value': {
          const value = n.type === 'color' ? linear(n.value) : n.value
          expr = literal(value)
          values.set(n.id, value)
          break
        }
        case 'checker':
          if (g.mode === 'pbr') fail('Choose Unlit WGSL for a connected UV checker')
          expr = 'f32((i32(floor(in.uv.x * ' + literal(n.value) + ')) + i32(floor(in.uv.y * ' + literal(n.value) + '))) & 1)'
          ops.push((u,v) => values.set(n.id, (Math.floor(u*n.value) + Math.floor(v*n.value)) & 1))
          break
        case 'scale':
        case 'mix': {
          const mix = n.type === 'mix'
          expr = mix ? 'mix(' + input('a') + ', ' + input('b') + ', ' + input('t') + ')' : input('a') + ' * ' + input('t')
          const dst = [0,0,0]
          values.set(n.id, dst)
          ops.push(() => {
            const a = read(n, 'a'), b = mix && read(n,'b'), t = read(n,'t')
            for (let i=0;i<3;i++) dst[i] = mix ? a[i]*(1-t) + b[i]*t : a[i]*t
          })
          break
        }
        case 'surface': continue
      }
      code.push('    let v' + n.id + ' = ' + expr + ';')
    }
    code.push('    let albedo = ' + refs(root, 'base') + ' * in.color.rgb;',
      '    let opacity = ' + refs(root, 'opacity') + ' * in.color.a;',
      '    return vec4<f32>(albedo + ' + refs(root,'glow') + ', opacity);', '}', '')
    function sample(u,v) {
      for (const op of ops) op(u,v)
      const get = key => read(root, key)
      return {base:get('base'), glow:get('glow'), opacity:get('opacity'), rough:get('rough'),
        metal:get('metal'), coat:get('coat'), scatter:get('scatter')}
    }
    const p = sample(0,0)
    const material = g.mode === 'pbr' ? {
      schema_version: 1, name: g.name, shader: 'pbr',
      base_color: [...p.base, p.opacity], emissive: p.glow, metallic:p.metal,
      roughness:p.rough, clearcoat:p.coat, glass_ior:g.ior, scatter:p.scatter,
      alpha_mode:g.ior || p.opacity < 1 ? 'blend' : 'opaque', double_sided:g.double,
    } : null
    return {sample, material, wgsl: g.mode === 'unlit' ? code.join('\n') : null,
      varies: visible.some(n => n.type === 'checker')}
  }
  return {initial, compile, types}
})()
if (typeof module === 'object') module.exports = Graph
