'use strict'
const $ = s => document.querySelector(s)
const viewport = $('#viewport')
const colors = {rgb:'#83e2c1', float:'#bda9ff'}
let graph = Graph.initial(), source, compiled, stack = [], before
const key = 'trogon.materialgraph'
function status(msg = 'Select an output, then a matching input. Click a connected input to disconnect.', error = false) {
  $('footer').textContent = msg
  $('footer').classList.toggle('error', error)
}

function update() {
  compiled = Graph.compile(graph)
  $('#index').textContent = graph.ior ? graph.ior.toFixed(2) : 'Off'
  $('pre').textContent = compiled.wgsl ?? JSON.stringify(compiled.material,null,2)
  try { localStorage.setItem(key, JSON.stringify(graph)) } catch {}
  preview()
}
function commit(fn, previous = JSON.stringify(graph)) {
  try {
    fn()
    Graph.compile(graph)
    if (previous !== JSON.stringify(graph)) {
      stack.push(previous)
      if (stack.length > 60) stack.shift()
    }
    draw()
  } catch (error) {
    graph = JSON.parse(previous)
    draw()
    status(error.message,true)
  }
}

function element(parent, tag, text = '', name = '') {
  const el = document.createElement(tag)
  el.textContent = text
  el.className = name
  parent.append(el)
  return el
}
function socket(row,n,type,key) {
  const port = element(row,'button','','port')
  port.style.setProperty('--port',colors[type])
  port.id = 'p' + n.id + '-' + key
  port.title = key === 'out' ? 'Connect ' + type : 'Input ' + key
  if (n.links[key]) port.classList.add('on')
  port.onclick = () => {
    if (key === 'out') {
      $('.active')?.classList.remove('active')
      source = source === n.id ? null : n.id
      if (!source) return status()
      port.classList.add('active')
      status('Choose a matching input. Esc cancels.')
    } else commit(() => {
      if (source) n.links[key] = source
      else delete n.links[key]
    })
  }
}
function wires() {
  const svg = $('svg'), origin = svg.getBoundingClientRect()
  svg.replaceChildren()
  for (const n of graph.nodes) for (const [slot,id] of Object.entries(n.links)) {
    const start = $('#p'+id+'-out'), end = $('#p'+n.id+'-'+slot)
    if (!end) continue
    const [a,b] = [start,end].map(el => {
      const r = el.getBoundingClientRect()
      return [r.left-origin.left+r.width/2, r.top-origin.top+r.height/2]
    })
    const d = Math.max(44, Math.abs(a[0]-b[0])*.5)
    const path = document.createElementNS(svg.namespaceURI,'path')
    path.setAttribute('d','M'+a+' C'+(a[0]+d)+' '+a[1]+' '+(b[0]-d)+' '+b[1]+' '+b)
    path.setAttribute('stroke',start.style.getPropertyValue('--port'))
    path.setAttribute('stroke-width','2')
    path.setAttribute('fill','none')
    svg.append(path)
  }
}
function draw() {
  source = null
  status()
  $('#undo').disabled = !stack.length
  $('#name').value = graph.name
  $('#mode').value = graph.mode
  $('#settings').hidden = graph.mode !== 'pbr'
  $('#export').textContent = graph.mode === 'pbr' ? 'Export .material' : 'Export WGSL'
  $('#glass').checked = !!graph.ior
  $('#double').checked = graph.double
  $('#ior').disabled = !graph.ior
  $('#ior').value = graph.ior || 1.5
  $('#nodes').replaceChildren()
  for (const n of graph.nodes) {
    const [label,type,slots] = Graph.types[n.type]
    const card = element($('#nodes'),'article','',n.type)
    function position() {
      card.style.left = n.x + 'px'
      card.style.top = n.y + 'px'
    }
    position()
    const handle = element(card,'h3',label)
    handle.onpointerdown = e => {
      if (e.target !== handle) return
      const x = e.clientX - n.x, y = e.clientY - n.y, prev = JSON.stringify(graph)
      card.parentNode.append(card)
      handle.setPointerCapture(e.pointerId)
      handle.onpointermove = ev => {
        n.x = Math.max(10,Math.min(4000,ev.clientX-x))
        n.y = Math.max(10,Math.min(3000,ev.clientY-y))
        position()
        wires()
      }
      handle.onlostpointercapture = () => commit(() => {},prev)
    }
    if (type) {
      const del = element(handle,'button','×')
      del.title = 'Delete node'
      del.onclick = () => commit(() => {
        graph.nodes = graph.nodes.filter(other => other !== n)
        for (const m of graph.nodes) for (const key in m.links) if (m.links[key] === n.id) delete m.links[key]
      })
    }
    if (['value','color','checker'].includes(n.type)) {
      const row = element(card,'div','','control')
      const field = element(row,'input'), out = element(row,'output')
      field.type = n.type === 'color' ? 'color' : 'range'
      field.setAttribute('aria-label',label)
      if (n.type === 'checker') Object.assign(field,{min:1,max:64,step:1})
      if (n.type === 'value') Object.assign(field,{min:0,max:1,step:.01})
      field.value = out.value = n.value
      field.oninput = () => {
        before ??= JSON.stringify(graph)
        n.value = field.type === 'color' ? field.value : +field.value
        out.value = n.value
        update()
      }
      field.onchange = () => {
        if (before) commit(() => {},before)
        before = null
      }
    }
    for (const [k,[title,t]] of Object.entries(slots)) {
      if (n.type === 'surface' && graph.mode === 'unlit' && !['base','glow','opacity'].includes(k)) continue
      socket(element(card,'div',title),n,t,k)
    }
    if (type) socket(element(card,'div',type === 'rgb' ? 'RGB' : 'Number','out'),n,type,'out')
  }
  wires()
  update()
}

for (const btn of document.querySelectorAll('[data-add]')) btn.onclick = () => commit(() => {
  const type = btn.dataset.add
  let id = 1
  while (graph.nodes.some(n => n.id === id)) id++
  const w = viewport.clientWidth, h = viewport.clientHeight
  let x = viewport.scrollLeft + 24, y = viewport.scrollTop + 24
  // Prefer a free space in the visible portion of the canvas.
  search: for(let j=20;j<h-130;j+=20) for(let i=20;i<w-205;i+=20) {
    const px = viewport.scrollLeft + i, py = viewport.scrollTop + j
    if (!graph.nodes.some(n => Math.abs(n.x-px)<215 && n.y-py<204 && py-n.y<(n.type==='surface'?308:n.type==='mix'?204:145))) {
      x=px; y=py; break search
    }
  }
  graph.nodes.push({id,type,x:Math.min(x,4000),y:Math.min(y,3000),links:{},
    value:type==='color'?'#eb6565':type==='checker'?10:.5})
})
$('#name').onchange = e => commit(() => graph.name = e.target.value)
$('#mode').onchange = e => commit(() => graph.mode = e.target.value)
$('#double').onchange = e => commit(() => graph.double = e.target.checked)
$('#glass').onchange = e => commit(() => graph.ior = e.target.checked ? 1.5 : 0)
$('#ior').onchange = e => commit(() => graph.ior = +e.target.value)
$('#light').oninput = preview
$('#undo').onclick = () => { if (stack.length) {graph = JSON.parse(stack.pop()); draw()} }
document.onkeydown = e => { if (e.key === 'Escape') draw() }
$('#reset').onclick = () => commit(() => {graph = Graph.initial(); viewport.scrollTo(0,0)})
$('#open').onclick = () => $('#file').click()
$('#file').onchange = async e => {
  const file = e.target.files[0]
  e.target.value = ''
  if (!file) return
  try {
    if (file.size > 262144) throw Error('Graph exceeds 256 KiB')
    const data = JSON.parse(await file.text())
    commit(() => {graph = data; viewport.scrollTo(0,0)})
  } catch (error) {status(error.message,true)}
}
function download(body, ext) {
  const a = document.createElement('a')
  a.href = URL.createObjectURL(new Blob([body],{type:'text/plain'}))
  a.download = (graph.name.replace(/[^a-z0-9_-]/gi,'_') || 'surface') + ext
  a.click()
  setTimeout(() => URL.revokeObjectURL(a.href),3000)
}
$('#save').onclick = () => download(JSON.stringify(graph,null,2),'.graph.json')
$('#export').onclick = () => download($('pre').textContent,compiled.wgsl?'.wgsl':'.material')

// A small studio sphere, evaluated in linear light with an approximate
// softbox reflection. The renderer remains the reference for final shading.
function preview() {
  const canvas = $('canvas'), ctx = canvas.getContext('2d')
  const w = canvas.width, h = canvas.height, img = ctx.createImageData(w,h)
  const angle = +$('#light').value * Math.PI/180
  const lx = .8*Math.sin(angle), ly = .6, lz = .8*Math.cos(angle)
  const half = Math.sqrt(2+2*lz)
  const one = compiled.sample(0,0)
  for(let y=0;y<h;y++) for(let x=0;x<w;x++) {
    const index = (y*w+x)*4
    const nx = (x-w/2)/132, ny = (h*.46-y)/132
    const r = nx*nx+ny*ny, z = Math.sqrt(Math.max(0,1-r))
    const bg = .06+.08*(1-y/h)+.02*((x>>5 ^ y>>5)&1) - .06*Math.exp(-nx*nx*2-(ny+1.03)**2*140)
    const p = compiled.varies ? compiled.sample(.5+Math.atan2(nx,z)/(2*Math.PI),.5-Math.asin(Math.min(1,Math.max(-1,ny)))/Math.PI) : one
    const nl = nx*lx+ny*ly+z*lz, hv = Math.max(0,(nl+z)/half)
    const highlight = Math.pow(hv,2+210*(1-p.rough)**4)
    const rim = (1-z)**4
    for(let c=0;c<3;c++) {
      let v = bg
      if (r<1) {
        let lit = p.base[c]
        if (graph.mode === 'pbr') {
          const diff = Math.max(0,nl)*(1-p.scatter[c])+Math.max(0,nl+.5)*p.scatter[c]/2.25
          lit *= (.14+.09*ny+.95*diff)*(1-.78*p.metal)
          lit += highlight*(.2+.75*p.metal*p.base[c]) + rim*(.08+.3*p.metal)
          if (graph.ior) {
            const f = ((graph.ior-1)/(graph.ior+1))**2
            const refract = .3+.12*Math.sin((nx+ny)*graph.ior*8)
            lit = refract*p.base[c]+(f+rim)*(.5+highlight)
          }
          lit += p.coat*(.55*hv**320+.32*rim)
        }
        v = (lit+p.glow[c])*p.opacity + bg*(1-p.opacity)
      }
      img.data[index+c] = 255*Math.pow(Math.max(0,v/(1+.4*v)),1/2.2)
    }
    img.data[index+3]=255
  }
  ctx.putImageData(img,0,0)
}
try {
  const saved = JSON.parse(localStorage.getItem(key))
  if (saved) {Graph.compile(saved); graph = saved}
} catch {}
draw()
