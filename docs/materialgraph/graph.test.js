const {test} = require('node:test')
const assert = require('node:assert/strict')
const {compile, initial} = require('./graph')

test('PBR material folds a linear graph and preserves glass controls', () => {
  const g = initial()
  g.nodes[0].value = '#000000'
  g.nodes[1].value = '#ff0000'
  g.nodes[6].links.scatter = 4
  g.ior = 1.51
  const {material} = compile(g)
  assert.deepEqual(material.base_color,[.32,0,0,1])
  assert.deepEqual(material.scatter,[.32,0,0])
  assert.equal(material.clearcoat,.85)
  assert.equal(material.alpha_mode,'blend')
  assert.equal(material.glass_ior,1.51)
  assert.deepEqual(compile(JSON.parse(JSON.stringify(g))).material,material)
})

test('checker drives mix from UV and emits one declaration per input', () => {
  const g = initial()
  g.nodes.push({id:8,type:'checker',value:8,x:0,y:0,links:{}})
  g.nodes[3].links.t = 8
  assert.throws(()=>compile(g), /Unlit/)
  g.mode='unlit'
  const {sample,wgsl} = compile(g)
  assert.notDeepEqual([...sample(0,0).base],sample(.125,0).base)
  assert.match(wgsl,/floor\(in.uv.x \* 8.0\)/)
  assert.match(wgsl,/mix\(v1, v2, v8\)/)
})

test('rejects invalid wiring and malformed graph values', () => {
  for (const [id,error] of [[4,/cycle/],[3,/matching/],[123,/matching/]]) {
    const g = initial()
    g.nodes[3].links.a = id
    assert.throws(()=>compile(g),error)
  }
  const g = initial()
  g.nodes[0].value = 'invalid'
  assert.throws(()=>compile(g),/swatch/)
  g.ior = .5
  assert.throws(()=>compile(g),/settings/)
})
