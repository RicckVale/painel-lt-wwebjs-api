#!/usr/bin/env node
// Teste de contrato das rotas P0 (as que o api/ chama) contra o serviço Go.
//
// Lê a tabela de rotas de docs/tecnicos/whatsmeow-contrato.md (seção 1.3) e, para cada linha P0, confere:
//   1. sem x-api-key → 403 {success:false, error:"Invalid API key"};
//   2. a rota existe (não cai no 404 "Not Found" nem em 405);
//   3. sessionId inválido → 422 "Session should be alphanumerical or -";
//   4. sessão inexistente → a resposta que o api/ espera (session_not_found nos formatos do contrato 1.1);
//   5. toda resposta é JSON com `success` booleano.
// Com --live, também abre uma sessão de verdade (sem parear): start 202, status, QR em texto e terminate.
//
// Uso (Node 20+, sem dependências):
//   node scripts/contract-p0.mjs                       # sobe whatsmeow/bin/wwebjs-whatsmeow numa porta livre
//   node scripts/contract-p0.mjs --bin /caminho/binario
//   node scripts/contract-p0.mjs --url http://127.0.0.1:7118 --key "$API_KEY"   # serviço já no ar
//   node scripts/contract-p0.mjs --live                # inclui start/QR/terminate (precisa de rede)
//
// Contra um serviço já no ar, use um sessionId que não exista (as rotas de sessão são chamadas com
// "contrato-p0-inexistente"; terminate nele só apaga credencial dessa sessão, que não existe).

import { spawn } from 'node:child_process'
import { mkdtempSync, readFileSync, rmSync, existsSync } from 'node:fs'
import { createServer } from 'node:net'
import { tmpdir } from 'node:os'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const root = resolve(dirname(fileURLToPath(import.meta.url)), '..')
const contractPath = join(root, 'docs/tecnicos/whatsmeow-contrato.md')
const SESSION = 'contrato-p0-inexistente'
const LIVE_SESSION = 'contrato-p0-live'
const BAD_SESSION = 'id%20inv%C3%A1lido!'

function parseArgs (argv) {
  const args = { bin: join(root, 'whatsmeow/bin/wwebjs-whatsmeow'), url: '', key: '', live: false }
  for (let i = 0; i < argv.length; i++) {
    const a = argv[i]
    if (a === '--bin') args.bin = argv[++i]
    else if (a === '--url') args.url = argv[++i].replace(/\/+$/, '')
    else if (a === '--key') args.key = argv[++i]
    else if (a === '--live') args.live = true
    else throw new Error(`argumento desconhecido: ${a}`)
  }
  return args
}

// Linhas "| P0 | POST | `/client/sendMessage/{sessionId}` | ..." da tabela 1.3.
export function readP0Routes (markdown) {
  const row = /^\| (P[012]) \| (GET|POST|DELETE|PUT) \| `([^`]+)` \|/
  const all = []
  for (const line of markdown.split('\n')) {
    const m = row.exec(line)
    if (m) all.push({ priority: m[1], method: m[2], path: m[3] })
  }
  return { all, p0: all.filter((r) => r.priority === 'P0') }
}

function freePort () {
  return new Promise((resolveP, reject) => {
    const srv = createServer()
    srv.unref()
    srv.on('error', reject)
    srv.listen(0, '127.0.0.1', () => {
      const { port } = srv.address()
      srv.close(() => resolveP(port))
    })
  })
}

async function startBinary (bin) {
  if (!existsSync(bin)) {
    throw new Error(`binário não encontrado: ${bin}. Rode: cd whatsmeow && go build -o bin/wwebjs-whatsmeow ./cmd/server`)
  }
  const port = await freePort()
  const sessions = mkdtempSync(join(tmpdir(), 'contrato-p0-'))
  const key = 'contrato-p0-key'
  const child = spawn(bin, [], {
    cwd: sessions,
    env: {
      PATH: process.env.PATH,
      PORT: String(port),
      SESSIONS_PATH: sessions,
      ENV_PATH: join(sessions, 'sem-env'),
      API_KEY: key,
      ENABLE_WEBHOOK: 'false',
      AUTO_START_SESSIONS: 'false',
      LOG_LEVEL: 'warn'
    },
    stdio: ['ignore', 'pipe', 'pipe']
  })
  let output = ''
  child.stdout.on('data', (d) => { output += d })
  child.stderr.on('data', (d) => { output += d })
  const url = `http://127.0.0.1:${port}`
  const deadline = Date.now() + 15000
  while (Date.now() < deadline) {
    if (child.exitCode !== null) throw new Error(`o serviço saiu com código ${child.exitCode}:\n${output}`)
    try {
      const res = await fetch(`${url}/ping`)
      if (res.ok) break
    } catch {}
    await new Promise((r) => setTimeout(r, 100))
  }
  const stop = () => {
    child.kill('SIGTERM')
    rmSync(sessions, { recursive: true, force: true })
  }
  return { url, key, stop, output: () => output }
}

async function call (base, method, path, { key, body } = {}) {
  const headers = { 'content-type': 'application/json' }
  if (key) headers['x-api-key'] = key
  const res = await fetch(base + path, {
    method,
    headers,
    body: method === 'GET' || method === 'DELETE' ? undefined : JSON.stringify(body ?? {})
  })
  const text = await res.text()
  let json = null
  try { json = JSON.parse(text) } catch {}
  return { status: res.status, json, text, type: res.headers.get('content-type') || '' }
}

// Corpo mínimo por rota: o suficiente para passar da validação de entrada e chegar na checagem da sessão.
function bodyFor (path) {
  if (path.startsWith('/session/requestPairingCode')) return { phoneNumber: '5511999990000' }
  return { chatId: '5511999990000@c.us', contactId: '5511999990000@c.us', messageId: 'true_5511999990000@c.us_3EB0', status: 'x' }
}

// Resposta esperada para a sessão inexistente, por rota (contrato 1.1 e decisões em whatsmeow.md).
function expectedMissing (route) {
  const p = route.path
  if (p === '/session/getSessions') return { status: 200, check: (j) => j.success === true && Array.isArray(j.result) }
  if (p === '/session/terminateInactive') return { status: 200, check: (j) => j.success === true }
  if (p.startsWith('/session/status/')) return { status: 200, check: (j) => j.success === false && j.state === null && j.message === 'session_not_found' }
  if (p.startsWith('/session/qr/')) return { status: 200, check: (j) => j.success === false && j.message === 'session_not_found' }
  if (p.startsWith('/session/requestPairingCode/')) return { status: 200, check: (j) => j.success === false && j.message === 'session_not_found' }
  if (p.startsWith('/session/stop/')) return { status: 200, check: (j) => j.success === true }
  if (p.startsWith('/session/terminate/')) return { status: 200, check: (j) => j.success === true && j.message === 'session_not_found_auth_removed' }
  if (p.startsWith('/session/start/')) return null // abre conexão real: só com --live
  // /client, /chat, /groupChat, /message (e getState, que só valida o nome): 404 session_not_found.
  return { status: 404, check: (j) => j.success === false && j.error === 'session_not_found' }
}

async function main () {
  const args = parseArgs(process.argv.slice(2))
  const { p0, all } = readP0Routes(readFileSync(contractPath, 'utf8'))
  if (p0.length === 0) throw new Error('nenhuma rota P0 lida do contrato')

  let service = null
  let base = args.url
  let key = args.key
  if (!base) {
    service = await startBinary(args.bin)
    base = service.url
    key = service.key
  }

  const failures = []
  let checks = 0
  const fail = (route, what, res) => failures.push(`${route.method} ${route.path}: ${what} (recebido ${res.status} ${res.text.slice(0, 160)})`)
  const isJSON = (res) => res.type.includes('application/json') && res.json && typeof res.json.success === 'boolean'

  try {
    for (const route of p0) {
      const path = route.path.replace('{sessionId}', SESSION)
      const hasSession = route.path.includes('{sessionId}')

      if (key) {
        const noKey = await call(base, route.method, path, { body: bodyFor(route.path) })
        checks++
        if (noKey.status !== 403 || noKey.json?.error !== 'Invalid API key') fail(route, 'sem x-api-key deveria dar 403 Invalid API key', noKey)
      }

      if (hasSession) {
        const bad = await call(base, route.method, route.path.replace('{sessionId}', BAD_SESSION), { key, body: bodyFor(route.path) })
        checks++
        if (bad.status !== 422 || bad.json?.error !== 'Session should be alphanumerical or -') fail(route, 'sessionId inválido deveria dar 422', bad)
      }

      const expected = expectedMissing(route)
      if (!expected) continue
      const res = await call(base, route.method, path, { key, body: bodyFor(route.path) })
      checks++
      if (res.status === 405 || (res.status === 404 && res.json?.error === 'Not Found')) {
        fail(route, 'rota não existe no serviço', res)
        continue
      }
      checks++
      if (!isJSON(res)) {
        fail(route, 'resposta não é JSON com success booleano', res)
        continue
      }
      checks++
      if (res.status !== expected.status || !expected.check(res.json)) fail(route, `sessão inexistente deveria dar ${expected.status} no formato do contrato`, res)
    }

    // Corpo sem telefone no pareamento: 400, como no Node.
    const noPhone = await call(base, 'POST', `/session/requestPairingCode/${SESSION}`, { key, body: {} })
    checks++
    if (noPhone.status !== 400) fail({ method: 'POST', path: '/session/requestPairingCode/{sessionId}' }, 'sem phoneNumber deveria dar 400', noPhone)

    if (args.live) await liveChecks(base, key, fail, () => checks++)
  } finally {
    if (service) {
      if (failures.length && process.env.CONTRACT_DEBUG) console.error(service.output())
      service.stop()
    }
  }

  const skipped = p0.filter((r) => !expectedMissing(r)).map((r) => `${r.method} ${r.path}`)
  console.log(`Contrato: ${all.length} rotas, ${p0.length} P0. Verificações: ${checks}. Falhas: ${failures.length}.`)
  if (!args.live && skipped.length) console.log(`Só com --live: ${skipped.join(', ')}`)
  for (const f of failures) console.log(`  FALHA ${f}`)
  process.exitCode = failures.length ? 1 : 0
}

// Sessão real sem parear: start → 202, status com estado de pareamento, QR em texto, terminate.
async function liveChecks (base, key, fail, count) {
  const route = (method, path) => ({ method, path })
  const start = await call(base, 'GET', `/session/start/${LIVE_SESSION}`, { key })
  count()
  if (start.status !== 202 || start.json?.message !== 'session_initialization_started') fail(route('GET', '/session/start/{sessionId}'), 'start deveria dar 202 session_initialization_started', start)
  try {
    let qr = null
    const deadline = Date.now() + 30000
    while (Date.now() < deadline && !qr) {
      const res = await call(base, 'GET', `/session/qr/${LIVE_SESSION}`, { key })
      if (res.json?.qr) qr = res.json.qr
      else await new Promise((r) => setTimeout(r, 500))
    }
    count()
    if (!qr) fail(route('GET', '/session/qr/{sessionId}'), 'QR não saiu em 30 s', { status: 0, text: '' })
    const status = await call(base, 'GET', `/session/status/${LIVE_SESSION}`, { key })
    count()
    if (status.json?.message !== 'session_not_connected' || !['STARTING', 'UNPAIRED'].includes(status.json?.state)) {
      fail(route('GET', '/session/status/{sessionId}'), 'sessão sem parear deveria estar STARTING/UNPAIRED com session_not_connected', status)
    }
    const again = await call(base, 'GET', `/session/start/${LIVE_SESSION}`, { key })
    count()
    if (again.status !== 202 || again.json?.message !== 'session_initialization_in_progress') fail(route('GET', '/session/start/{sessionId}'), 'segundo start deveria dar 202 session_initialization_in_progress', again)
  } finally {
    const term = await call(base, 'GET', `/session/terminate/${LIVE_SESSION}`, { key })
    count()
    if (term.status !== 200 || term.json?.success !== true) fail(route('GET', '/session/terminate/{sessionId}'), 'terminate deveria dar 200', term)
  }
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  main().catch((err) => {
    console.error(err.message)
    process.exitCode = 1
  })
}
