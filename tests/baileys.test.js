// Fluxo de sessão sobre o Baileys com socket mockado: sem rede, sem WhatsApp real, sem Chrome.
const EventEmitter = require('events')
const fs = require('fs')
const path = require('path')
const request = require('supertest')

process.env.API_KEY = 'test_api_key'
process.env.SESSIONS_PATH = './sessions_test_baileys'
process.env.BASE_WEBHOOK_URL = 'http://webhook.test/webhook/whatsapp'
process.env.ENABLE_WEBHOOK = 'TRUE'
process.env.BAILEYS_HISTORY_ON_DEMAND_TIMEOUT_MS = '250'
process.env.BAILEYS_HISTORY_READY_DEBOUNCE_MS = '150'

const mockSockets = []

const mockMakeSocket = () => {
  const ev = new EventEmitter()
  const rawResyncAppState = jest.fn(async () => { })
  const sock = {
    ev,
    // ws com um handler no lugar do CB:stream:error do Baileys: derruba o socket via end(), como o socket.js real.
    ws: (() => {
      const ws = new EventEmitter()
      ws.isOpen = true
      ws.on('CB:stream:error', (node) => { sock.end(Object.assign(new Error('Stream Errored'), { output: { statusCode: +(node.attrs?.code || 500) } })) })
      ws.on('CB:xmlstreamend', () => { sock.end(Object.assign(new Error('Connection Terminated by Server'), { output: { statusCode: 428 } })) })
      return ws
    })(),
    user: { id: '5511900000000:7@s.whatsapp.net', name: 'Loja Teste' },
    sendMessage: jest.fn(async (jid, content) => ({
      key: { remoteJid: jid, fromMe: true, id: `OUT${mockSockets.length}${Date.now()}` },
      message: content.text ? { conversation: content.text } : { imageMessage: { caption: content.caption, mimetype: content.mimetype } },
      messageTimestamp: 1732400000,
      status: 1
    })),
    sendPresenceUpdate: jest.fn(async () => { }),
    readMessages: jest.fn(async () => { }),
    onWhatsApp: jest.fn(async (digits) => [{ jid: `${digits}@s.whatsapp.net`, exists: true }]),
    profilePictureUrl: jest.fn(async () => 'https://pps.whatsapp.net/v/foto.jpg'),
    chatModify: jest.fn(async () => { }),
    requestPairingCode: jest.fn(async () => 'ABCD1234'),
    logout: jest.fn(async () => { }),
    end: jest.fn(),
    fetchMessageHistory: jest.fn(async () => 'req-1'),
    resyncAppState: rawResyncAppState,
    _rawResyncAppState: rawResyncAppState
  }
  return sock
}

jest.mock('../src/baileys/loader', () => ({
  loadBaileys: async () => ({
    makeWASocket: (opts) => {
      const sock = mockMakeSocket()
      sock.opts = opts
      mockSockets.push(sock)
      return sock
    },
    // Pastas de sessão "pareada" (sessao-h, sessao-pareada) já têm credencial: creds.me preenchido no QR.
    useMultiFileAuthState: async (dir) => ({
      state: {
        creds: /sessao-h$|pareada/.test(dir) ? { registered: false, me: { id: '5511900000000:9@s.whatsapp.net' } } : { registered: false },
        keys: {}
      },
      saveCreds: jest.fn(async () => { })
    }),
    downloadMediaMessage: async () => Buffer.from('conteudo-do-arquivo'),
    Browsers: { macOS: (name) => ['Mac OS', name, '14.4.1'], ubuntu: (name) => ['Ubuntu', name, '22.04.4'] }
  })
}))

const mockWebhookCalls = []
jest.mock('axios', () => {
  const post = jest.fn(async (url, body) => {
    mockWebhookCalls.push({ url, body })
    return { status: 200, data: { ok: true } }
  })
  return { post, get: jest.fn(), create: jest.fn() }
})

const app = require('../src/app')
const { sessions } = require('../src/sessions')

const KEY = { 'x-api-key': 'test_api_key' }

const waitFor = async (check, timeoutMs = 3000) => {
  const start = Date.now()
  while (Date.now() - start < timeoutMs) {
    const value = check()
    if (value) return value
    await new Promise((resolve) => setTimeout(resolve, 10))
  }
  throw new Error('waitFor timeout')
}

const socketOf = async (sessionId) => waitFor(() => sessions.get(sessionId)?.sock)
const webhooksOf = (dataType) => mockWebhookCalls.filter((c) => c.body.dataType === dataType)

beforeAll(() => {
  fs.rmSync(process.env.SESSIONS_PATH, { recursive: true, force: true })
})

afterAll(async () => {
  for (const [, client] of sessions) await client.destroy().catch(() => { })
  fs.rmSync(process.env.SESSIONS_PATH, { recursive: true, force: true })
})

describe('Sessão Baileys: start e QR', () => {
  it('start responde 202 na hora, sem esperar navegador nem QR', async () => {
    const res = await request(app).get('/session/start/sessao-a').set(KEY)
    expect(res.status).toBe(202)
    expect(res.body).toEqual({ success: true, message: 'session_initialization_started' })
  })

  it('start repetido enquanto sobe responde 202 session_initialization_in_progress', async () => {
    const res = await request(app).get('/session/start/sessao-a').set(KEY)
    expect(res.status).toBe(202)
    expect(res.body).toEqual({ success: true, message: 'session_initialization_in_progress' })
  })

  it('sem QR ainda, GET /session/qr devolve a message atual', async () => {
    await socketOf('sessao-a')
    const res = await request(app).get('/session/qr/sessao-a').set(KEY)
    expect(res.status).toBe(200)
    expect(res.body).toEqual({ success: false, message: 'qr code not ready or already scanned' })
  })

  it('sessão inexistente devolve session_not_found', async () => {
    const res = await request(app).get('/session/qr/nao-existe').set(KEY)
    expect(res.body).toEqual({ success: false, message: 'session_not_found' })
  })

  it('ao emitir qr, GET /session/qr devolve { success: true, qr } e o webhook qr sai', async () => {
    const sock = await socketOf('sessao-a')
    sock.ev.emit('connection.update', { qr: '2@QR-DE-TESTE' })

    const res = await request(app).get('/session/qr/sessao-a').set(KEY)
    expect(res.status).toBe(200)
    expect(res.body).toEqual({ success: true, qr: '2@QR-DE-TESTE' })

    const img = await request(app).get('/session/qr/sessao-a/image').set(KEY)
    expect(img.status).toBe(200)
    expect(img.headers['content-type']).toBe('image/png')

    const qrHook = webhooksOf('qr').pop()
    expect(qrHook.url).toBe('http://webhook.test/webhook/whatsapp')
    expect(qrHook.body).toEqual({ dataType: 'qr', data: { qr: '2@QR-DE-TESTE' }, sessionId: 'sessao-a' })
  })

  it('status aguardando QR segue o JSON atual (session_not_connected)', async () => {
    const res = await request(app).get('/session/status/sessao-a').set(KEY)
    expect(res.body).toEqual({ success: false, state: 'UNPAIRED', message: 'session_not_connected' })
  })

  it('não usa Chrome: credencial vai para a pasta baileys-<id> e o socket não pede navegador', async () => {
    const sock = await socketOf('sessao-a')
    expect(sock.opts.auth.creds).toEqual({ registered: false })
    expect(fs.existsSync(path.join(process.env.SESSIONS_PATH, 'baileys-sessao-a'))).toBe(true)
    expect(fs.existsSync(path.join(process.env.SESSIONS_PATH, 'session-sessao-a'))).toBe(false)
  })
})

describe('Sessão Baileys conectada', () => {
  it('connection open → status conectado, webhooks authenticated e ready, QR limpo', async () => {
    const sock = await socketOf('sessao-a')
    sock.ev.emit('connection.update', { connection: 'open' })

    const status = await request(app).get('/session/status/sessao-a').set(KEY)
    expect(status.body).toEqual({ success: true, state: 'CONNECTED', message: 'session_connected' })

    const qr = await request(app).get('/session/qr/sessao-a').set(KEY)
    expect(qr.body).toEqual({ success: false, message: 'qr code not ready or already scanned' })

    expect(webhooksOf('authenticated').length).toBeGreaterThan(0)
    expect(webhooksOf('ready').length).toBeGreaterThan(0)

    const info = await request(app).get('/client/getClassInfo/sessao-a').set(KEY)
    expect(info.body.success).toBe(true)
    expect(info.body.sessionInfo.wid.user).toBe('5511900000000')
    expect(info.body.sessionInfo.pushname).toBe('Loja Teste')
  })

  it('start com sessão conectada responde 200 sem recriar', async () => {
    const res = await request(app).get('/session/start/sessao-a').set(KEY)
    expect(res.status).toBe(200)
    expect(res.body).toEqual({ success: true, message: 'session_already_connected' })
  })

  it('sendMessage chama sendMessage do socket com o JID do Baileys', async () => {
    const sock = await socketOf('sessao-a')
    const res = await request(app).post('/client/sendMessage/sessao-a').set(KEY)
      .send({ chatId: '5511988887777@c.us', contentType: 'string', content: 'Olá do Floume', options: {} })
    expect(res.status).toBe(200)
    expect(sock.sendMessage).toHaveBeenCalledWith('5511988887777@s.whatsapp.net', { text: 'Olá do Floume' }, undefined)
    expect(res.body.success).toBe(true)
    expect(res.body.message.id._serialized).toMatch(/^true_5511988887777@c\.us_OUT/)
    expect(res.body.message.fromMe).toBe(true)
    expect(res.body.message.body).toBe('Olá do Floume')
  })

  it('sendMessage de mídia base64 envia image com legenda', async () => {
    const sock = await socketOf('sessao-a')
    const res = await request(app).post('/client/sendMessage/sessao-a').set(KEY).send({
      chatId: '5511988887777@c.us',
      contentType: 'MessageMedia',
      content: { mimetype: 'image/png', data: Buffer.from('png').toString('base64'), filename: 'a.png' },
      options: { caption: 'foto' }
    })
    expect(res.status).toBe(200)
    const [jid, payload] = sock.sendMessage.mock.calls.pop()
    expect(jid).toBe('5511988887777@s.whatsapp.net')
    expect(payload.caption).toBe('foto')
    expect(Buffer.isBuffer(payload.image)).toBe(true)
  })

  it('mensagem recebida dispara webhook message no formato que o ingest lê', async () => {
    const sock = await socketOf('sessao-a')
    sock.ev.emit('messages.upsert', {
      type: 'notify',
      messages: [{
        key: { remoteJid: '5511977776666@s.whatsapp.net', fromMe: false, id: '3EB0AAA111' },
        pushName: 'Cliente',
        messageTimestamp: 1732400100,
        message: { conversation: 'quero comprar' }
      }]
    })
    const hook = await waitFor(() => webhooksOf('message').pop())
    expect(hook.body.sessionId).toBe('sessao-a')
    const msg = hook.body.data.message
    expect(msg._data.id).toEqual({ fromMe: false, remote: '5511977776666@c.us', id: '3EB0AAA111', _serialized: 'false_5511977776666@c.us_3EB0AAA111' })
    expect(msg._data.body).toBe('quero comprar')
    expect(msg._data.type).toBe('chat')
    expect(msg._data.t).toBe(1732400100)
    expect(msg._data.notifyName).toBe('Cliente')
    expect(msg.from).toBe('5511977776666@c.us')
    expect(msg.to).toBe('5511900000000@c.us')
    expect(msg.fromMe).toBe(false)
    expect(msg.hasMedia).toBe(false)
    expect(webhooksOf('message_create').some((c) => c.body.data.message.id.id === '3EB0AAA111')).toBe(true)
    expect(webhooksOf('message').filter((c) => c.body.data.message.id.id === '3EB0AAA111')).toHaveLength(1)
  })

  it('notify de entrada emite message uma vez; stub sem conteúdo não emite e o notify seguinte com o mesmo id emite uma vez', async () => {
    await request(app).get('/session/start/sessao-retry').set(KEY).expect(202)
    const sock = await socketOf('sessao-retry')
    sock.ev.emit('connection.update', { connection: 'open' })
    const id = 'RETRY-LIVE-1'
    const key = { remoteJid: '5511933332222@s.whatsapp.net', fromMe: false, id }
    const before = webhooksOf('message').filter((c) => c.body.data.message.id.id === id).length

    // O Baileys faz upsert do stub (CIPHERTEXT) quando a decriptação falha e pede retry.
    // O log "timed out waiting for message" é o query (IQ) que não volta — não chega outro nó.
    sock.ev.emit('messages.upsert', {
      type: 'notify',
      messages: [{
        key,
        messageTimestamp: 1732400300,
        messageStubType: 2,
        messageStubParameters: ['Message absent from node']
      }]
    })
    await new Promise((resolve) => setTimeout(resolve, 40))
    expect(webhooksOf('message').filter((c) => c.body.data.message.id.id === id)).toHaveLength(before)

    sock.ev.emit('messages.upsert', {
      type: 'notify',
      messages: [{
        key,
        pushName: 'Cliente',
        messageTimestamp: 1732400301,
        message: { conversation: 'chegou agora' }
      }]
    })
    const hooks = await waitFor(() => {
      const found = webhooksOf('message').filter((c) => c.body.data.message.id.id === id)
      return found.length ? found : null
    })
    expect(hooks).toHaveLength(1)
    expect(hooks[0].body.data.message.body).toBe('chegou agora')

    sock.ev.emit('messages.upsert', {
      type: 'notify',
      messages: [{
        key,
        messageTimestamp: 1732400301,
        message: { conversation: 'chegou agora' }
      }]
    })
    await new Promise((resolve) => setTimeout(resolve, 40))
    expect(webhooksOf('message').filter((c) => c.body.data.message.id.id === id)).toHaveLength(1)
  })

  it('ack do Baileys vira message_ack com a escala do whatsapp-web.js', async () => {
    const sock = await socketOf('sessao-a')
    sock.ev.emit('messages.update', [{ key: { remoteJid: '5511977776666@s.whatsapp.net', fromMe: false, id: '3EB0AAA111' }, update: { status: 4 } }])
    const hook = await waitFor(() => webhooksOf('message_ack').pop())
    expect(hook.body.data.ack).toBe(3)
    expect(hook.body.data.message.id.id).toBe('3EB0AAA111')
  })

  it('envio pela API gera um único message_create quando o Baileys ecoa a mensagem', async () => {
    const sock = await socketOf('sessao-a')
    const res = await request(app).post('/client/sendMessage/sessao-a').set(KEY)
      .send({ chatId: '5511966665555@c.us', contentType: 'string', content: 'eco' })
    const sentId = res.body.message.id.id
    const echo = { key: { remoteJid: '5511966665555@s.whatsapp.net', fromMe: true, id: sentId }, message: { conversation: 'eco' }, messageTimestamp: 1732400050 }
    sock.ev.emit('messages.upsert', { type: 'append', messages: [echo] })
    sock.ev.emit('messages.upsert', { type: 'append', messages: [echo] })
    const creates = webhooksOf('message_create').filter((c) => c.body.data.message.id.id === sentId)
    expect(creates).toHaveLength(1)
    expect(creates[0].body.data.message.fromMe).toBe(true)
    expect(creates[0].body.data.message.from).toBe('5511900000000@c.us')
    expect(webhooksOf('message').some((c) => c.body.data.message.id.id === sentId)).toBe(false)
  })

  it('mensagem de LID com telefone alternativo chega com from @c.us', async () => {
    const sock = await socketOf('sessao-a')
    sock.ev.emit('messages.upsert', {
      type: 'notify',
      messages: [{
        key: { remoteJid: '123456789012345@lid', remoteJidAlt: '5511944443333@s.whatsapp.net', fromMe: false, id: 'LIDMSG1' },
        messageTimestamp: 1732400200,
        message: { extendedTextMessage: { text: 'oi via lid' } }
      }]
    })
    const msg = (await waitFor(() => webhooksOf('message').find((c) => c.body.data.message.id.id === 'LIDMSG1'))).body.data.message
    expect(msg.from).toBe('5511944443333@c.us')
    expect(msg._data.id.remote).toBe('5511944443333@c.us')
    expect(msg.body).toBe('oi via lid')

    const lid = await request(app).post('/client/getContactLidAndPhone/sessao-a').set(KEY).send({ userIds: ['123456789012345@lid'] })
    expect(lid.body).toEqual({ success: true, data: [{ lid: '123456789012345@lid', pn: '5511944443333@c.us' }] })
  })

  it('mensagem de grupo traz author do participante', async () => {
    const sock = await socketOf('sessao-a')
    sock.ev.emit('messages.upsert', {
      type: 'notify',
      messages: [{
        key: { remoteJid: '120363000000000001@g.us', participant: '5511933332222@s.whatsapp.net', fromMe: false, id: 'GRP1' },
        pushName: 'Membro',
        messageTimestamp: 1732400300,
        message: { imageMessage: { caption: 'olha', mimetype: 'image/jpeg', fileLength: 1234, mediaKey: Buffer.from('k') } }
      }]
    })
    const msg = (await waitFor(() => webhooksOf('message').find((c) => c.body.data.message.id.id === 'GRP1'))).body.data.message
    expect(msg.from).toBe('120363000000000001@g.us')
    expect(msg.author).toBe('5511933332222@c.us')
    expect(msg.id._serialized).toBe('false_120363000000000001@g.us_GRP1_5511933332222@c.us')
    expect(msg.type).toBe('image')
    expect(msg.hasMedia).toBe(true)
    expect(msg._data.body).toBe('olha')
    expect(msg.message.imageMessage.mediaKey).toBeUndefined()
    const media = await waitFor(() => webhooksOf('media').find((c) => c.body.data.message.id.id === 'GRP1'))
    expect(media.body.data.messageMedia).toEqual({ mimetype: 'image/jpeg', data: Buffer.from('conteudo-do-arquivo').toString('base64'), filename: null, filesize: 19 })
  })

  it('unreadCount do chats.update é incremento e dispara unread_count', async () => {
    const sock = await socketOf('sessao-a')
    sock.ev.emit('chats.update', [{ id: '5511977776666@s.whatsapp.net', unreadCount: 1 }])
    sock.ev.emit('chats.update', [{ id: '5511977776666@s.whatsapp.net', unreadCount: 2 }])
    const hook = webhooksOf('unread_count').pop()
    expect(hook.body.data.chatId).toBe('5511977776666@c.us')
    expect(hook.body.data.unreadCount).toBe(3)
    sock.ev.emit('chats.update', [{ id: '5511977776666@s.whatsapp.net', unreadCount: 0 }])
    expect(webhooksOf('unread_count').pop().body.data.unreadCount).toBe(0)
  })

  it('getChats e fetchMessages leem o store da sessão', async () => {
    const chats = await request(app).get('/client/getChats/sessao-a').set(KEY)
    expect(chats.body.success).toBe(true)
    const chat = chats.body.chats.find((c) => c.id._serialized === '5511977776666@c.us')
    expect(chat).toBeDefined()
    expect(chat.isGroup).toBe(false)
    expect(chat.lastMessage.timestamp).toBe(1732400100)

    const res = await request(app).post('/chat/fetchMessages/sessao-a').set(KEY)
      .send({ chatId: '5511977776666@c.us', searchOptions: { limit: 50 } })
    expect(res.body.success).toBe(true)
    expect(res.body.messages.map((m) => m.id.id)).toEqual(['3EB0AAA111'])
  })

  it('sendStateTyping manda presença composing para o chat (digitando no debounce)', async () => {
    const sock = await socketOf('sessao-a')
    const res = await request(app).post('/chat/sendStateTyping/sessao-a').set(KEY).send({ chatId: '5511977776666@c.us' })
    expect(res.status).toBe(200)
    expect(sock.sendPresenceUpdate).toHaveBeenCalledWith('composing', '5511977776666@s.whatsapp.net')
  })

  it('sendSeen marca as mensagens recebidas como lidas', async () => {
    const sock = await socketOf('sessao-a')
    const res = await request(app).post('/chat/sendSeen/sessao-a').set(KEY).send({ chatId: '5511977776666@c.us' })
    expect(res.status).toBe(200)
    expect(sock.readMessages).toHaveBeenCalledWith([{ remoteJid: '5511977776666@s.whatsapp.net', fromMe: false, id: '3EB0AAA111' }])
  })

  it('getNumberId devolve o wid @c.us', async () => {
    const res = await request(app).post('/client/getNumberId/sessao-a').set(KEY).send({ number: '5511955554444' })
    expect(res.body).toEqual({ success: true, result: { server: 'c.us', user: '5511955554444', _serialized: '5511955554444@c.us' } })
  })

  it('archive/mute/pin chamam chatModify', async () => {
    const sock = await socketOf('sessao-a')
    await request(app).post('/client/archiveChat/sessao-a').set(KEY).send({ chatId: '5511977776666@c.us' }).expect(200)
    await request(app).post('/client/pinChat/sessao-a').set(KEY).send({ chatId: '5511977776666@c.us' }).expect(200)
    await request(app).post('/client/muteChat/sessao-a').set(KEY).send({ chatId: '5511977776666@c.us' }).expect(200)
    const kinds = sock.chatModify.mock.calls.map(([mod]) => Object.keys(mod)[0])
    expect(kinds).toEqual(expect.arrayContaining(['archive', 'pin', 'mute']))
  })

  it('getProfilePicUrl usa profilePictureUrl do socket', async () => {
    const res = await request(app).post('/client/getProfilePicUrl/sessao-a').set(KEY).send({ contactId: '5511977776666@c.us' })
    expect(res.body).toEqual({ success: true, result: 'https://pps.whatsapp.net/v/foto.jpg' })
  })

  it('getProfilePicUrl aceita @c.us, @s.whatsapp.net e @lid', async () => {
    const sock = await socketOf('sessao-a')
    const ids = ['5511977776666@c.us', '5511977776666@s.whatsapp.net', '7770001112223@lid']
    for (const contactId of ids) {
      const res = await request(app).post('/client/getProfilePicUrl/sessao-a').set(KEY).send({ contactId })
      expect(res.status).toBe(200)
      expect(res.body).toEqual({ success: true, result: 'https://pps.whatsapp.net/v/foto.jpg' })
    }
    const jids = sock.profilePictureUrl.mock.calls.map((call) => call[0])
    expect(jids).toEqual(expect.arrayContaining(['5511977776666@s.whatsapp.net', '7770001112223@lid']))
  })

  it('rotas sem equivalente no Baileys respondem 501 estável', async () => {
    const shot = await request(app).get('/session/getPageScreenshot/sessao-a').set(KEY)
    expect(shot.status).toBe(501)
    expect(shot.body).toEqual({ success: false, error: 'not_supported_by_baileys', message: 'not_supported_by_baileys' })

    const open = await request(app).post('/client/openChatWindow/sessao-a').set(KEY).send({ chatId: '5511977776666@c.us' })
    expect(open.status).toBe(501)

    const run = await request(app).post('/client/runMethod/sessao-a').set(KEY).send({ method: 'logout' })
    expect(run.status).toBe(501)
    expect((await socketOf('sessao-a')).logout).not.toHaveBeenCalled()
  })

  it('terminate faz logout e remove só a pasta baileys-<id>', async () => {
    const legacyDir = path.join(process.env.SESSIONS_PATH, 'session-sessao-a')
    fs.mkdirSync(legacyDir, { recursive: true })
    const sock = await socketOf('sessao-a')
    const res = await request(app).get('/session/terminate/sessao-a').set(KEY)
    expect(res.body).toEqual({ success: true, message: 'Logged out successfully' })
    expect(sock.logout).toHaveBeenCalled()
    expect(fs.existsSync(path.join(process.env.SESSIONS_PATH, 'baileys-sessao-a'))).toBe(false)
    expect(fs.existsSync(legacyDir)).toBe(true)
  })

  it('terminate sem sessão em memória ainda remove só a pasta baileys-<id>', async () => {
    const authDir = path.join(process.env.SESSIONS_PATH, 'baileys-sessao-orfa')
    const otherDir = path.join(process.env.SESSIONS_PATH, 'baileys-sessao-vizinha')
    fs.mkdirSync(authDir, { recursive: true })
    fs.writeFileSync(path.join(authDir, 'creds.json'), JSON.stringify({ registered: true }))
    fs.mkdirSync(otherDir, { recursive: true })
    const res = await request(app).get('/session/terminate/sessao-orfa').set(KEY)
    expect(res.body).toEqual({ success: true, message: 'session_not_found_auth_removed' })
    expect(fs.existsSync(authDir)).toBe(false)
    expect(fs.existsSync(otherDir)).toBe(true)
  })
})

describe('Pairing code', () => {
  it('sem telefone responde 400', async () => {
    await request(app).get('/session/start/sessao-b').set(KEY).expect(202)
    const res = await request(app).post('/session/requestPairingCode/sessao-b').set(KEY).send({})
    expect(res.status).toBe(400)
    expect(res.body).toEqual({ success: false, error: 'phoneNumber is required' })
  })

  it('com telefone usa o pairing do Baileys', async () => {
    const sock = await socketOf('sessao-b')
    sock.ev.emit('connection.update', { qr: '2@QR-B' })
    const res = await request(app).post('/session/requestPairingCode/sessao-b').set(KEY).send({ phoneNumber: '+55 11 98888-7777' })
    expect(res.status).toBe(200)
    expect(res.body).toEqual({ success: true, result: 'ABCD1234', pairingCode: 'ABCD1234' })
    expect(sock.requestPairingCode).toHaveBeenCalledWith('5511988887777')
  })

  it('stop encerra o socket sem logout e mantém a pasta', async () => {
    const sock = await socketOf('sessao-b')
    const res = await request(app).get('/session/stop/sessao-b').set(KEY)
    expect(res.body).toEqual({ success: true, message: 'Session stopped successfully' })
    expect(sock.end).toHaveBeenCalled()
    expect(sock.logout).not.toHaveBeenCalled()
    expect(sessions.has('sessao-b')).toBe(false)
    expect(fs.existsSync(path.join(process.env.SESSIONS_PATH, 'baileys-sessao-b'))).toBe(true)
  })
})

describe('syncFullHistory: padrão histórico sob demanda', () => {
  const { BaileysClient } = require('../src/baileys/client')
  const directClients = []
  const startDirect = async (dirName, options) => {
    const client = new BaileysClient({ sessionId: dirName, authDir: path.join(process.env.SESSIONS_PATH, dirName), options: { fetchLatestVersion: false, ...options } })
    directClients.push(client)
    await client.initialize()
    return client
  }
  const closeWith = (sock, error) => sock.ev.emit('connection.update', { connection: 'close', lastDisconnect: { error } })
  const nextSocket = (sessionId, previous) => waitFor(() => (sessions.get(sessionId).sock !== previous ? sessions.get(sessionId).sock : null))

  afterAll(async () => {
    for (const c of directClients) await c.destroy().catch(() => { })
  })

  it('socket sem parear pede syncFullHistory e perfil web macOS Chrome (env padrão)', async () => {
    await request(app).get('/session/start/sessao-nova').set(KEY).expect(202)
    const sock = await socketOf('sessao-nova')
    expect(sock.opts.syncFullHistory).toBe(true)
    expect(sock.opts.browser).toEqual(['Mac OS', 'Chrome', '14.4.1'])
    for (const syncType of [0, 3, 6]) expect(sock.opts.shouldSyncHistoryMessage({ syncType })).toBe(true)
  })

  it('socket pareado (creds.me) pede syncFullHistory true com perfil Chrome (env padrão)', async () => {
    await request(app).get('/session/start/sessao-pareada').set(KEY).expect(202)
    const sock = await socketOf('sessao-pareada')
    expect(sock.opts.syncFullHistory).toBe(true)
    expect(sock.opts.browser).toEqual(['Mac OS', 'Chrome', '14.4.1'])
  })

  it('socket nasce com markOnlineOnConnect true (pareado e sem parear)', async () => {
    const freshSock = await socketOf('sessao-nova')
    const pairedSock = await socketOf('sessao-pareada')
    expect(freshSock.opts.markOnlineOnConnect).toBe(true)
    expect(pairedSock.opts.markOnlineOnConnect).toBe(true)
  })

  it('opção false (BAILEYS_SYNC_FULL_HISTORY=false) desliga no QR e na pareada', async () => {
    const off = await startDirect('direto-pareada-off', { syncFullHistory: false })
    expect(off.sock.opts.syncFullHistory).toBe(false)
    expect(off.sock.opts.browser).toEqual(['Mac OS', 'Chrome', '14.4.1'])
    const paired = await startDirect('direto-pareada-full', { syncFullHistory: true })
    expect(paired.sock.opts.syncFullHistory).toBe(true)
    expect(paired.sock.opts.browser).toEqual(['Mac OS', 'Chrome', '14.4.1'])
    const fresh = await startDirect('direto-nova-full', { syncFullHistory: true })
    expect(fresh.sock.opts.syncFullHistory).toBe(true)
    expect(fresh.sock.opts.browser).toEqual(['Mac OS', 'Chrome', '14.4.1'])
  })

  it('fechamento 515 depois do QR agenda reconexão imediata; já com creds.me pede histórico, sempre com Chrome', async () => {
    const first = await socketOf('sessao-nova')
    first.ev.emit('connection.update', { qr: '2@QR-NOVA' })
    first.ev.emit('creds.update', { me: { id: '5511900000000:11@s.whatsapp.net' } })
    const client = sessions.get('sessao-nova')
    client.authState.creds.me = { id: '5511900000000:11@s.whatsapp.net' }
    const t0 = Date.now()
    closeWith(first, { message: 'Stream Errored (restart required)', output: { statusCode: 515 }, data: { tag: 'stream:error', attrs: { code: '515' } } })
    const second = await nextSocket('sessao-nova', first)
    expect(Date.now() - t0).toBeLessThan(500)
    expect(client.reconnectAttempts).toBe(0)
    expect(first.opts.syncFullHistory).toBe(true)
    expect(second.opts.syncFullHistory).toBe(true)
    expect(second.opts.browser).toEqual(['Mac OS', 'Chrome', '14.4.1'])
  })

  it('515 só nos attrs do stream:error (statusCode ausente) também é restart', async () => {
    const client = sessions.get('sessao-nova')
    const current = client.sock
    closeWith(current, { message: 'Stream Errored (unknown)', data: { attrs: { code: '515' } } })
    const next = await nextSocket('sessao-nova', current)
    expect(client.reconnectAttempts).toBe(0)
    expect(next.opts.browser).toEqual(['Mac OS', 'Chrome', '14.4.1'])
  })

  it('428 logo após o pareamento (antes do primeiro open) é tratado como o restart pós-QR', async () => {
    await request(app).get('/session/start/sessao-qr428').set(KEY).expect(202)
    const first = await socketOf('sessao-qr428')
    first.ev.emit('connection.update', { qr: '2@QR-428' })
    first.ev.emit('creds.update', { me: { id: '5511900000000:12@s.whatsapp.net' } })
    closeWith(first, { message: 'Connection Terminated', output: { statusCode: 428 } })
    const second = await nextSocket('sessao-qr428', first)
    const client = sessions.get('sessao-qr428')
    expect(client.reconnectAttempts).toBe(0)
    expect(second.opts.syncFullHistory).toBe(true)
  })
})

describe('Watchdog do socket conectado (TCP meio-aberto sem close)', () => {
  const { BaileysClient } = require('../src/baileys/client')
  const directClients = []
  const probeOptions = { fetchLatestVersion: false, probeIntervalMs: 20, probeTimeoutMs: 50, probeMaxFailures: 2 }
  const startOpen = async (dirName, query, extra = {}) => {
    const client = new BaileysClient({ sessionId: dirName, authDir: path.join(process.env.SESSIONS_PATH, dirName), options: { ...probeOptions, ...extra } })
    directClients.push(client)
    await client.initialize()
    const sock = client.sock
    sock.query = query
    sock.ev.emit('connection.update', { connection: 'open' })
    return { client, sock }
  }

  afterAll(async () => {
    for (const c of directClients) await c.destroy().catch(() => { })
  })

  it('socket nasce com keep-alive e timeouts do ambiente (padrões 30s/60s/60s)', async () => {
    await request(app).get('/session/start/sessao-ka').set(KEY).expect(202)
    const sock = await socketOf('sessao-ka')
    expect(sock.opts).toMatchObject({ keepAliveIntervalMs: 30000, connectTimeoutMs: 60000, defaultQueryTimeoutMs: 60000 })
  })

  it('uma falha só do ping não reconecta e o socket segue o mesmo', async () => {
    const query = jest.fn()
      .mockRejectedValueOnce(new Error('ping timed out'))
      .mockResolvedValue({ tag: 'iq', attrs: { type: 'result' } })
    const { client, sock } = await startOpen('direto-probe-uma', query)
    await waitFor(() => query.mock.calls.length >= 4)
    expect(query.mock.calls[0][0]).toMatchObject({ tag: 'iq', attrs: { to: '@s.whatsapp.net', type: 'get', xmlns: 'w:p' }, content: [{ tag: 'ping', attrs: {} }] })
    expect(query.mock.calls[0][1]).toBe(50)
    expect(sock.end).not.toHaveBeenCalled()
    expect(client.reconnectTimer).toBeNull()
    expect(client.sock).toBe(sock)
    expect(client.getStateSync()).toBe('CONNECTED')
  })

  it('duas falhas seguidas encerram o socket com 408 e agendam a reconexão (end sem close)', async () => {
    const query = jest.fn(async () => { throw new Error('ping timed out') })
    const { client, sock } = await startOpen('direto-probe-duas', query, { inboundSilenceMs: 3600000 })
    await waitFor(() => client.reconnectTimer)
    expect(query).toHaveBeenCalledTimes(2)
    expect(sock.end).toHaveBeenCalledTimes(1)
    expect(sock.end.mock.calls[0][0].output.statusCode).toBe(408)
    expect(sock.end.mock.calls[0][0].message).toMatch(/ping/)
    expect(sock.logout).not.toHaveBeenCalled()
    expect(client.loggedOut).toBe(false)
    expect(client.getStateSync()).toBe('OPENING')
    expect(client.probeTimer).toBeNull()
    const next = await waitFor(() => (client.sock && client.sock !== sock ? client.sock : null))
    expect(client.reconnectAttempts).toBe(1)
    expect(next.opts.browser).toEqual(['Mac OS', 'Chrome', '14.4.1'])
  })

  it('silêncio de mensagem com ping ok encerra com 408 e reconecta sem logout', async () => {
    const { logger } = require('../src/logger')
    const warn = jest.spyOn(logger, 'warn')
    const query = jest.fn(async () => ({ tag: 'iq', attrs: { type: 'result' } }))
    const { client, sock } = await startOpen('direto-silencio', query, { probeIntervalMs: 30, inboundSilenceMs: 80 })
    await waitFor(() => sock.end.mock.calls.length >= 1)
    expect(query.mock.calls.length).toBeGreaterThan(0)
    expect(sock.end).toHaveBeenCalledTimes(1)
    expect(sock.end.mock.calls[0][0].output.statusCode).toBe(408)
    expect(sock.end.mock.calls[0][0].message).toMatch(/[Ss]ilêncio/)
    expect(sock.logout).not.toHaveBeenCalled()
    expect(client.loggedOut).toBe(false)
    expect(client.terminal).toBe(false)
    expect(client.lastInboundEvent).toBe('connection.open')
    expect(warn).toHaveBeenCalledWith(
      expect.objectContaining({ sessionId: 'direto-silencio', reason: 'silence', lastInboundEvent: 'connection.open' }),
      expect.any(String)
    )
    expect(client.getStateSync()).toBe('OPENING')
    const next = await waitFor(() => (client.sock && client.sock !== sock ? client.sock : null))
    expect(client.reconnectAttempts).toBe(1)
    expect(next.opts.browser).toEqual(['Mac OS', 'Chrome', '14.4.1'])
    warn.mockRestore()
  })

  it('messages.upsert adia a queda por silêncio; ping ok não zera o relógio', async () => {
    const query = jest.fn(async () => ({ tag: 'iq', attrs: { type: 'result' } }))
    const { client, sock } = await startOpen('direto-silencio-upsert', query, { probeIntervalMs: 30, inboundSilenceMs: 200 })
    await new Promise((resolve) => setTimeout(resolve, 80))
    expect(sock.end).not.toHaveBeenCalled()
    sock.ev.emit('messages.upsert', {
      type: 'notify',
      messages: [{
        key: { remoteJid: '5511999999999@s.whatsapp.net', fromMe: false, id: 'SIL-UPSERT' },
        messageTimestamp: Math.floor(Date.now() / 1000),
        message: { conversation: 'ainda chega' }
      }]
    })
    expect(client.lastInboundEvent).toBe('messages.upsert')
    await new Promise((resolve) => setTimeout(resolve, 80))
    expect(query.mock.calls.length).toBeGreaterThan(0)
    expect(sock.end).not.toHaveBeenCalled()
    await waitFor(() => sock.end.mock.calls.length >= 1)
    expect(sock.end.mock.calls[0][0].output.statusCode).toBe(408)
    expect(sock.logout).not.toHaveBeenCalled()
    expect(client.loggedOut).toBe(false)
    expect(client.lastInboundEvent).toBe('messages.upsert')
  })

  it('messages.update adia a queda por silêncio', async () => {
    const query = jest.fn(async () => ({ tag: 'iq', attrs: { type: 'result' } }))
    const { client, sock } = await startOpen('direto-silencio-update', query, { probeIntervalMs: 30, inboundSilenceMs: 200 })
    await new Promise((resolve) => setTimeout(resolve, 80))
    sock.ev.emit('messages.update', [{ key: { remoteJid: '5511999999999@s.whatsapp.net', fromMe: false, id: 'SIL-UPD' }, update: { status: 3 } }])
    expect(client.lastInboundEvent).toBe('messages.update')
    await new Promise((resolve) => setTimeout(resolve, 80))
    expect(sock.end).not.toHaveBeenCalled()
    await waitFor(() => sock.end.mock.calls.length >= 1)
    expect(sock.end.mock.calls[0][0].message).toMatch(/[Ss]ilêncio/)
    expect(client.loggedOut).toBe(false)
    expect(sock.logout).not.toHaveBeenCalled()
  })

  it('quando end() emite close, a reconexão sai pelo _onClose uma vez só', async () => {
    const query = jest.fn(async () => { throw new Error('ping timed out') })
    const { client, sock } = await startOpen('direto-probe-close', query)
    sock.end = jest.fn(async (error) => sock.ev.emit('connection.update', { connection: 'close', lastDisconnect: { error } }))
    await waitFor(() => client.reconnectTimer)
    expect(sock.end).toHaveBeenCalledTimes(1)
    expect(client.reconnectAttempts).toBe(1)
    await waitFor(() => (client.sock && client.sock !== sock ? client.sock : null))
    expect(client.reconnectAttempts).toBe(1)
  })

  it('destroy limpa o timer do watchdog', async () => {
    const query = jest.fn(async () => ({ tag: 'iq', attrs: { type: 'result' } }))
    const { client } = await startOpen('direto-probe-destroy', query)
    expect(client.probeTimer).not.toBeNull()
    await client.destroy()
    expect(client.probeTimer).toBeNull()
    const calls = query.mock.calls.length
    await new Promise((resolve) => setTimeout(resolve, 80))
    expect(query.mock.calls.length).toBe(calls)
  })

  it('ping ok renova presença available sem jid; falha na presença só loga warn e ping com erro não manda presença', async () => {
    const { logger } = require('../src/logger')
    const warn = jest.spyOn(logger, 'warn')
    const query = jest.fn()
      .mockRejectedValueOnce(new Error('ping timed out'))
      .mockResolvedValue({ tag: 'iq', attrs: { type: 'result' } })
    const { client, sock } = await startOpen('direto-presenca-ok', query, { probeIntervalMs: 50, inboundSilenceMs: 3600000 })
    const initialInboundAt = client.lastInboundAt
    const initialInboundEvent = client.lastInboundEvent

    // Primeiro ping falha: não deve mandar presença
    await waitFor(() => query.mock.calls.length >= 1)
    await new Promise((resolve) => setTimeout(resolve, 10))
    expect(sock.sendPresenceUpdate).not.toHaveBeenCalled()

    // Segundo ping dá certo: deve chamar sendPresenceUpdate('available') sem jid
    await waitFor(() => sock.sendPresenceUpdate.mock.calls.length >= 1)
    expect(sock.sendPresenceUpdate).toHaveBeenCalledWith('available')
    expect(sock.sendPresenceUpdate.mock.calls[0]).toEqual(['available'])
    expect(client.lastInboundAt).toBe(initialInboundAt)
    expect(client.lastInboundEvent).toBe(initialInboundEvent)

    // Falha ao enviar presença não derruba socket, não conta falha de ping e só loga warn
    sock.sendPresenceUpdate.mockRejectedValueOnce(new Error('presence timeout'))
    const callsBefore = query.mock.calls.length
    await waitFor(() => query.mock.calls.length > callsBefore + 1)
    expect(sock.end).not.toHaveBeenCalled()
    expect(client.probeFailures).toBe(0)
    expect(client.lastInboundAt).toBe(initialInboundAt)
    expect(client.lastInboundEvent).toBe(initialInboundEvent)
    expect(warn).toHaveBeenCalledWith(
      expect.objectContaining({ sessionId: 'direto-presenca-ok', err: expect.stringContaining('presence timeout') }),
      expect.any(String)
    )
    warn.mockRestore()
  })
})

describe('stream:error de ack de status', () => {
  const { BaileysClient } = require('../src/baileys/client')
  const clients = []
  const startOpen = async (dirName) => {
    const client = new BaileysClient({ sessionId: dirName, authDir: path.join(process.env.SESSIONS_PATH, dirName), options: { fetchLatestVersion: false, probeIntervalMs: 0 } })
    clients.push(client)
    await client.initialize()
    const sock = client.sock
    sock.ev.emit('connection.update', { connection: 'open' })
    return { client, sock }
  }
  const streamError = (attrs, content) => ({ tag: 'stream:error', attrs, content })

  afterAll(async () => {
    for (const c of clients) await c.destroy().catch(() => { })
  })

  it.each([
    ['class status', { class: 'status', type: 'media' }],
    ['só type media', { type: 'media' }]
  ])('ack %s não encerra o socket, não agenda reconexão e mantém CONNECTED', async (_nome, ackAttrs) => {
    const { client, sock } = await startOpen(`direto-ack-${_nome.replace(/\s/g, '-')}`)
    sock.ws.emit('CB:stream:error', streamError({}, [{ tag: 'ack', attrs: ackAttrs }]))
    await new Promise((resolve) => setTimeout(resolve, 30))
    expect(sock.end).not.toHaveBeenCalled()
    expect(client.reconnectTimer).toBeNull()
    expect(client.sock).toBe(sock)
    expect(client.getStateSync()).toBe('CONNECTED')
  })

  it('stream:error de verdade (conflict) segue para o end() do Baileys', async () => {
    const { sock } = await startOpen('direto-ack-conflict')
    sock.ws.emit('CB:stream:error', streamError({}, [{ tag: 'conflict', attrs: { type: 'replaced' } }]))
    expect(sock.end).toHaveBeenCalledTimes(1)
  })

  it('stream:error com código (515) ou ack misturado com outro filho também encerra', async () => {
    const { sock } = await startOpen('direto-ack-515')
    sock.ws.emit('CB:stream:error', streamError({ code: '515' }, [{ tag: 'ack', attrs: { class: 'status' } }]))
    expect(sock.end).toHaveBeenCalledTimes(1)
    sock.ws.emit('CB:stream:error', streamError({}, [{ tag: 'ack', attrs: { class: 'status' } }, { tag: 'conflict', attrs: {} }]))
    expect(sock.end).toHaveBeenCalledTimes(2)
  })

  it('socket real que cai por stream:error (conflict) reconecta como antes', async () => {
    const { client, sock } = await startOpen('direto-ack-reconecta')
    sock.end.mockImplementation((err) => sock.ev.emit('connection.update', { connection: 'close', lastDisconnect: { error: err } }))
    sock.ws.emit('CB:stream:error', streamError({ code: '500' }, [{ tag: 'xml-not-well-formed', attrs: {} }]))
    expect(client.reconnectTimer).not.toBeNull()
  })

  it('ack class=status seguido de CB:xmlstreamend com ws aberto não chama end() e mantém CONNECTED', async () => {
    const { client, sock } = await startOpen('direto-ack-xmlstreamend-aberto')
    sock.ws.isOpen = true
    sock.ws.emit('CB:stream:error', streamError({}, [{ tag: 'ack', attrs: { class: 'status', type: 'text' } }]))
    sock.ws.emit('CB:xmlstreamend', { tag: 'xmlstreamend', attrs: {} })
    await new Promise((resolve) => setTimeout(resolve, 30))
    expect(sock.end).not.toHaveBeenCalled()
    expect(client.reconnectTimer).toBeNull()
    expect(client.getStateSync()).toBe('CONNECTED')
  })

  it('CB:xmlstreamend após ack com ws fechado chama end()', async () => {
    const { client, sock } = await startOpen('direto-ack-xmlstreamend-fechado')
    sock.end.mockImplementation((err) => sock.ev.emit('connection.update', { connection: 'close', lastDisconnect: { error: err } }))
    sock.ws.emit('CB:stream:error', streamError({}, [{ tag: 'ack', attrs: { class: 'status', type: 'text' } }]))
    sock.ws.isOpen = false
    sock.ws.emit('CB:xmlstreamend', { tag: 'xmlstreamend', attrs: {} })
    expect(sock.end).toHaveBeenCalledTimes(1)
    expect(client.reconnectTimer).not.toBeNull()
  })

  it('CB:xmlstreamend sem ack anterior (ou fora da janela de 1s) chama end()', async () => {
    const { client, sock } = await startOpen('direto-xmlstreamend-sem-ack')
    sock.end.mockImplementation((err) => sock.ev.emit('connection.update', { connection: 'close', lastDisconnect: { error: err } }))
    sock.ws.isOpen = true
    sock.ws.emit('CB:xmlstreamend', { tag: 'xmlstreamend', attrs: {} })
    expect(sock.end).toHaveBeenCalledTimes(1)
    expect(client.reconnectTimer).not.toBeNull()
  })
})

describe('Sincronização de histórico (messaging-history.set e fetchMessageHistory)', () => {
  const now = () => Math.floor(Date.now() / 1000)
  const chatJid = '5511922221111@s.whatsapp.net'
  const chatId = '5511922221111@c.us'
  let base

  it('sessão pareada: pede histórico (syncFullHistory true, shouldSyncHistoryMessage true, perfil web Chrome)', async () => {
    await request(app).get('/session/start/sessao-h').set(KEY).expect(202)
    const sock = await socketOf('sessao-h')
    expect(sock.opts.syncFullHistory).toBe(true)
    for (const syncType of [0, 1, 2, 3, 4, 5, 6]) {
      expect(sock.opts.shouldSyncHistoryMessage({ syncType })).toBe(true)
    }
    expect(sock.opts.browser).toEqual(['Mac OS', 'Chrome', '14.4.1'])
  })

  it('desconectado: as duas rotas respondem 422 history_sync_not_connected', async () => {
    const sock = await socketOf('sessao-h')
    sock.ev.emit('connection.update', { qr: '2@QR-H' })
    for (const route of ['/chat/syncHistory/sessao-h', '/client/syncHistory/sessao-h']) {
      const res = await request(app).post(route).set(KEY).send({ chatId })
      expect(res.status).toBe(422)
      expect(res.body).toEqual({ success: false, error: 'history_sync_not_connected', message: 'history_sync_not_connected' })
    }
    expect(sock.fetchMessageHistory).not.toHaveBeenCalled()
  })

  it('chat sem mensagem guardada responde history_sync_waiting_initial', async () => {
    const sock = await socketOf('sessao-h')
    sock.ev.emit('connection.update', { connection: 'open' })
    const res = await request(app).post('/chat/syncHistory/sessao-h').set(KEY).send({ chatId })
    expect(res.status).toBe(200)
    expect(res.body).toEqual({ success: true, message: 'history_sync_waiting_initial' })
    expect(sock.fetchMessageHistory).not.toHaveBeenCalled()
  })

  it('messaging-history.set com 2 mensagens e uma repetida grava 2 e o webhook sai uma vez por id', async () => {
    const sock = await socketOf('sessao-h')
    base = now()
    const m1 = { key: { remoteJid: chatJid, fromMe: false, id: 'HIST-IN-1' }, pushName: 'Cliente H', messageTimestamp: base - 120, message: { conversation: 'mensagem antiga recebida' } }
    const m2 = { key: { remoteJid: chatJid, fromMe: true, id: 'HIST-OUT-2' }, messageTimestamp: base - 60, message: { conversation: 'resposta da loja' } }
    const payload = {
      chats: [{ id: chatJid, name: 'Cliente H', conversationTimestamp: base - 60, unreadCount: 1 }],
      contacts: [{ id: chatJid, notify: 'Cliente H' }],
      messages: [m2, m1, { ...m1 }],
      isLatest: false,
      progress: 40,
      syncType: 0
    }
    sock.ev.emit('messaging-history.set', payload)
    sock.ev.emit('messaging-history.set', payload)
    await sessions.get('sessao-h').historyQueue

    const fetched = await request(app).post('/chat/fetchMessages/sessao-h').set(KEY).send({ chatId, searchOptions: { limit: 50 } })
    expect(fetched.body.messages.map((m) => m.id.id)).toEqual(['HIST-IN-1', 'HIST-OUT-2'])
    expect(fetched.body.messages[0].from).toBe(chatId)

    const inHooks = webhooksOf('message').filter((c) => c.body.data.message.id.id === 'HIST-IN-1')
    const outHooks = webhooksOf('message_create').filter((c) => c.body.data.message.id.id === 'HIST-OUT-2')
    expect(inHooks).toHaveLength(1)
    expect(outHooks).toHaveLength(1)
    expect(inHooks[0].body.sessionId).toBe('sessao-h')
    expect(inHooks[0].body.data.message._data.id.remote).toBe(chatId)
    expect(inHooks[0].body.data.message._data.notifyName).toBe('Cliente H')

    const chats = await request(app).get('/client/getChats/sessao-h').set(KEY)
    expect(chats.body.chats.find((c) => c.id._serialized === chatId).name).toBe('Cliente H')
    expect(sessions.get('sessao-h').getHistorySyncState()).toMatchObject({ syncType: 'INITIAL_BOOTSTRAP', progress: 40, isLatest: false })
  })

  it('mensagem antiga do histórico vai para o store mas não vira webhook (não aciona chatbot)', async () => {
    const sock = await socketOf('sessao-h')
    sock.ev.emit('messaging-history.set', {
      chats: [],
      contacts: [],
      messages: [{ key: { remoteJid: '5511911110000@s.whatsapp.net', fromMe: false, id: 'HIST-OLD' }, messageTimestamp: now() - 3 * 86400, message: { conversation: 'de três dias atrás' } }],
      syncType: 2,
      progress: 80,
      isLatest: false
    })
    await sessions.get('sessao-h').historyQueue
    const fetched = await request(app).post('/chat/fetchMessages/sessao-h').set(KEY).send({ chatId: '5511911110000@c.us', searchOptions: { limit: 10 } })
    expect(fetched.body.messages.map((m) => m.id.id)).toEqual(['HIST-OLD'])
    expect(mockWebhookCalls.some((c) => c.body.data?.message?.id?.id === 'HIST-OLD')).toBe(false)
  })

  it('chat @lid sem telefone conhecido devolve o id no formato antigo (@lid)', async () => {
    const sock = await socketOf('sessao-h')
    sock.ev.emit('messaging-history.set', {
      chats: [],
      contacts: [],
      messages: [{ key: { remoteJid: '7770001112223@lid', fromMe: false, id: 'HIST-LID' }, messageTimestamp: now() - 30, message: { conversation: 'oi lid' } }],
      syncType: 3
    })
    await sessions.get('sessao-h').historyQueue
    const fetched = await request(app).post('/chat/fetchMessages/sessao-h').set(KEY).send({ chatId: '7770001112223@lid', searchOptions: { limit: 10 } })
    expect(fetched.body.messages[0].id._serialized).toBe('false_7770001112223@lid_HIST-LID')
    const hook = webhooksOf('message').find((c) => c.body.data.message.id.id === 'HIST-LID')
    expect(hook.body.data.message.from).toBe('7770001112223@lid')
  })

  it('POST /chat/syncHistory chama fetchMessageHistory com a chave mais antiga e devolve syncType, progress e isLatest', async () => {
    sessions.get('sessao-h').historySyncCooldown?.clear()
    const sock = await socketOf('sessao-h')
    sock.fetchMessageHistory.mockImplementationOnce(async () => {
      setImmediate(() => sock.ev.emit('messaging-history.set', {
        chats: [],
        contacts: [],
        messages: [{ key: { remoteJid: chatJid, fromMe: false, id: 'HIST-OLDER-0' }, messageTimestamp: base - 86400, message: { conversation: 'mais antiga ainda' } }],
        syncType: 6,
        progress: 100,
        isLatest: true,
        peerDataRequestSessionId: 'pdo-1'
      }))
      return 'pdo-1'
    })
    const res = await request(app).post('/chat/syncHistory/sessao-h').set(KEY).send({ chatId, count: 30 })
    expect(res.status).toBe(200)
    expect(res.body).toEqual({ success: true, syncType: 'ON_DEMAND', progress: 100, isLatest: true, received: 1, requestId: 'pdo-1', count: 30 })
    expect(sock.fetchMessageHistory).toHaveBeenCalledWith(30, { remoteJid: chatJid, id: 'HIST-IN-1', fromMe: false }, base - 120)

    const fetched = await request(app).post('/chat/fetchMessages/sessao-h').set(KEY).send({ chatId, searchOptions: { limit: 50 } })
    expect(fetched.body.messages.map((m) => m.id.id)).toEqual(['HIST-OLDER-0', 'HIST-IN-1', 'HIST-OUT-2'])
  })

  it('POST /client/syncHistory segue o mesmo caminho (count padrão 50, nova chave mais antiga)', async () => {
    sessions.get('sessao-h').historySyncCooldown?.clear()
    const sock = await socketOf('sessao-h')
    sock.fetchMessageHistory.mockImplementationOnce(async () => {
      setImmediate(() => sock.ev.emit('messaging-history.set', { chats: [], contacts: [], messages: [], syncType: 6, progress: 100, isLatest: true, peerDataRequestSessionId: 'pdo-2' }))
      return 'pdo-2'
    })
    const res = await request(app).post('/client/syncHistory/sessao-h').set(KEY).send({ chatId, count: 'abc' })
    expect(res.status).toBe(200)
    expect(res.body).toMatchObject({ success: true, syncType: 'ON_DEMAND', progress: 100, isLatest: true, received: 0, count: 50 })
    expect(sock.fetchMessageHistory).toHaveBeenLastCalledWith(50, { remoteJid: chatJid, id: 'HIST-OLDER-0', fromMe: false }, base - 86400)
  })

  it('fetchMessages espera o on-demand quando o store tem menos que o limit e não estoura sem chave', async () => {
    await request(app).get('/session/start/sessao-ond').set(KEY).expect(202)
    const sock = await socketOf('sessao-ond')
    sock.ev.emit('connection.update', { connection: 'open' })
    const stamp = now()
    const ondJid = '5511933334444@s.whatsapp.net'
    sock.ev.emit('messaging-history.set', {
      chats: [{ id: ondJid, conversationTimestamp: stamp }],
      contacts: [],
      messages: [{ key: { remoteJid: ondJid, fromMe: false, id: 'OND-NEW' }, messageTimestamp: stamp, message: { conversation: 'recente' } }],
      syncType: 3,
      isLatest: false
    })
    await sessions.get('sessao-ond').historyQueue
    sock.fetchMessageHistory.mockImplementationOnce(async () => {
      setImmediate(() => sock.ev.emit('messaging-history.set', {
        chats: [],
        contacts: [],
        messages: [{ key: { remoteJid: ondJid, fromMe: false, id: 'OND-OLD' }, messageTimestamp: stamp - 5000, message: { conversation: 'anterior' } }],
        syncType: 6,
        progress: 100,
        isLatest: true,
        peerDataRequestSessionId: 'ond-1'
      }))
      return 'ond-1'
    })
    const res = await request(app).post('/chat/fetchMessages/sessao-ond').set(KEY)
      .send({ chatId: '5511933334444@c.us', searchOptions: { limit: 10 } })
    expect(res.status).toBe(200)
    expect(res.body.messages.map((m) => m.id.id)).toEqual(['OND-OLD', 'OND-NEW'])
    expect(sock.fetchMessageHistory).toHaveBeenCalledWith(10, { remoteJid: ondJid, id: 'OND-NEW', fromMe: false }, stamp)
    expect(webhooksOf('history_ready').some((c) => c.body.data?.syncType === 'ON_DEMAND')).toBe(false)

    const empty = await request(app).post('/chat/fetchMessages/sessao-ond').set(KEY)
      .send({ chatId: '5511900001111@c.us', searchOptions: { limit: 10 } })
    expect(empty.status).toBe(200)
    expect(empty.body).toEqual({ success: true, messages: [] })
  })

  it('INITIAL_BOOTSTRAP com isLatest emite um único history_ready e não um message por mensagem antiga', async () => {
    const sock = await socketOf('sessao-ond')
    const beforeReady = webhooksOf('history_ready').length
    const oldTs = now() - 3 * 86400
    const ondJid = '5511933334444@s.whatsapp.net'
    sock.ev.emit('messaging-history.set', {
      chats: [{ id: ondJid }],
      contacts: [],
      messages: [{ key: { remoteJid: ondJid, fromMe: false, id: 'BOOT-OLD' }, messageTimestamp: oldTs, message: { conversation: 'velha' } }],
      syncType: 0,
      progress: 40,
      isLatest: false
    })
    await sessions.get('sessao-ond').historyQueue
    expect(webhooksOf('history_ready').length).toBe(beforeReady)
    expect(mockWebhookCalls.some((c) => c.body.data?.message?.id?.id === 'BOOT-OLD')).toBe(false)

    sock.ev.emit('messaging-history.set', {
      chats: [{ id: ondJid }, { id: '5511900002222@s.whatsapp.net' }],
      contacts: [],
      messages: [{ key: { remoteJid: ondJid, fromMe: false, id: 'BOOT-END' }, messageTimestamp: oldTs, message: { conversation: 'fim' } }],
      syncType: 0,
      progress: 100,
      isLatest: true
    })
    await sessions.get('sessao-ond').historyQueue
    const ready = webhooksOf('history_ready').slice(beforeReady)
    expect(ready).toHaveLength(1)
    expect(ready[0].body).toMatchObject({
      dataType: 'history_ready',
      sessionId: 'sessao-ond',
      data: { syncType: 'INITIAL_BOOTSTRAP', isLatest: true, chats: 2, messages: 1 }
    })
    expect(mockWebhookCalls.some((c) => c.body.data?.message?.id?.id === 'BOOT-END')).toBe(false)
  })

  it('syncHistory pede a mensagem mais antiga mesmo se a lista chegou da mais nova para a mais antiga, e o ON_DEMAND de grupo entra no mesmo chat', async () => {
    await request(app).get('/session/start/sessao-grp').set(KEY).expect(202)
    const sock = await socketOf('sessao-grp')
    sock.ev.emit('connection.update', { connection: 'open' })
    const stamp = now()
    const group = '120363000000000099@g.us'
    const newest = {
      key: { remoteJid: group, fromMe: false, id: 'G-NEW', participant: '5511999000111@s.whatsapp.net' },
      messageTimestamp: stamp,
      message: { conversation: 'nova' }
    }
    const oldest = {
      key: { remoteJid: group, fromMe: true, id: 'G-OLD', participant: '5511999000222@s.whatsapp.net' },
      messageTimestamp: stamp - 5000,
      message: { conversation: 'velha' }
    }
    sock.ev.emit('messaging-history.set', {
      chats: [{ id: group, conversationTimestamp: stamp }],
      contacts: [],
      messages: [newest, oldest],
      syncType: 2,
      isLatest: false
    })
    await sessions.get('sessao-grp').historyQueue

    sock.fetchMessageHistory.mockImplementationOnce(async () => {
      setImmediate(() => sock.ev.emit('messaging-history.set', {
        chats: [],
        contacts: [],
        messages: [{
          key: { remoteJid: '120363000000000099@s.whatsapp.net', fromMe: false, id: 'G-OLDER', participant: '5511999000333@s.whatsapp.net' },
          messageTimestamp: stamp - 9000,
          message: { conversation: 'antes' }
        }],
        syncType: 6,
        progress: 100,
        isLatest: true,
        peerDataRequestSessionId: 'outro-id'
      }))
      return undefined
    })
    const res = await request(app).post('/chat/syncHistory/sessao-grp').set(KEY).send({ chatId: group, count: 20 })
    expect(res.status).toBe(200)
    expect(res.body.pending).toBeUndefined()
    expect(sock.fetchMessageHistory).toHaveBeenCalledWith(
      20,
      { remoteJid: group, id: 'G-OLD', fromMe: true, participant: '5511999000222@s.whatsapp.net' },
      stamp - 5000
    )
    const fetched = await request(app).post('/chat/fetchMessages/sessao-grp').set(KEY).send({ chatId: group, searchOptions: { limit: 10 } })
    expect(fetched.body.messages.map((m) => m.id.id)).toEqual(['G-OLDER', 'G-OLD', 'G-NEW'])
  })

  it('ON_DEMAND que chega depois do timeout fica no store do mesmo grupo', async () => {
    sessions.get('sessao-grp').historySyncCooldown?.clear()
    const sock = await socketOf('sessao-grp')
    const stamp = now()
    const group = '120363000000000099@g.us'
    sock.fetchMessageHistory.mockImplementationOnce(async () => {
      setTimeout(() => sock.ev.emit('messaging-history.set', {
        chats: [],
        contacts: [],
        messages: [{
          key: { remoteJid: '120363000000000099@lid', fromMe: false, id: 'G-LATE', participant: '5511999000444@s.whatsapp.net' },
          messageTimestamp: stamp - 20000,
          message: { conversation: 'atrasada' }
        }],
        syncType: 6,
        isLatest: true,
        peerDataRequestSessionId: 'g-late'
      }), 400)
      return undefined
    })
    const res = await request(app).post('/chat/syncHistory/sessao-grp').set(KEY).send({ chatId: group, count: 20 })
    expect(res.status).toBe(200)
    expect(res.body.pending).toBe(true)
    await new Promise((resolve) => setTimeout(resolve, 500))
    await sessions.get('sessao-grp').historyQueue
    const fetched = await request(app).post('/chat/fetchMessages/sessao-grp').set(KEY).send({ chatId: group, searchOptions: { limit: 10 } })
    expect(fetched.status).toBe(200)
    expect(fetched.body.messages.map((m) => m.id.id)).toContain('G-LATE')
  })

  const historyBlock = (jid, id, ts, syncType, isLatest = false) => ({
    chats: [{ id: jid }],
    contacts: [],
    messages: [{ key: { remoteJid: jid, fromMe: false, id }, messageTimestamp: ts, message: { conversation: id } }],
    syncType,
    isLatest
  })
  const liveWebhookFor = (id) => mockWebhookCalls.some((c) => ['message', 'message_create'].includes(c.body.dataType) && c.body.data?.message?.id?.id === id)
  const sleepMs = (ms) => new Promise((resolve) => setTimeout(resolve, ms))

  it('após reconexão, dois RECENT sem isLatest geram um único history_ready depois do intervalo, sem webhook message para mensagem com mais de 900s', async () => {
    await request(app).get('/session/start/sessao-rec').set(KEY).expect(202)
    const first = await socketOf('sessao-rec')
    first.ev.emit('connection.update', { connection: 'open' })
    const client = sessions.get('sessao-rec')
    expect(client.historyBatch).toBeNull()
    first.ev.emit('connection.update', { connection: 'close', lastDisconnect: { error: { message: 'Socket sem resposta', output: { statusCode: 408 } } } })
    const sock = await waitFor(() => (client.sock && client.sock !== first ? client.sock : null))
    sock.ev.emit('connection.update', { connection: 'open' })
    const beforeReady = webhooksOf('history_ready').length
    const recJid = '5511944445555@s.whatsapp.net'

    sock.ev.emit('messaging-history.set', historyBlock(recJid, 'REC-OND', now() - 5 * 86400, 6))
    sock.ev.emit('messaging-history.set', historyBlock(recJid, 'REC-OFFLINE', now() - 2 * 86400, 3))
    await client.historyQueue
    sock.ev.emit('messaging-history.set', historyBlock(recJid, 'REC-OFFLINE-2', now() - 86400, 3))
    await client.historyQueue
    expect(webhooksOf('history_ready').length).toBe(beforeReady)

    await waitFor(() => webhooksOf('history_ready').length > beforeReady)
    await sleepMs(300)
    const ready = webhooksOf('history_ready').slice(beforeReady)
    expect(ready).toHaveLength(1)
    expect(ready[0].body).toMatchObject({ dataType: 'history_ready', sessionId: 'sessao-rec', data: { syncType: 'RECENT', isLatest: false, chats: 2, messages: 2 } })
    for (const id of ['REC-OND', 'REC-OFFLINE', 'REC-OFFLINE-2']) expect(liveWebhookFor(id)).toBe(false)
    expect(client.store.getMessage('5511944445555@c.us', 'REC-OFFLINE-2')).toBeTruthy()

    // lote já avisado: bloco solto sem isLatest não gera outro history_ready
    sock.ev.emit('messaging-history.set', historyBlock(recJid, 'REC-LATER', now() - 3600, 3))
    await client.historyQueue
    await sleepMs(300)
    expect(webhooksOf('history_ready').length).toBe(beforeReady + 1)
  })

  it('sessão já pareada ao subir o processo: blocos juntam até isLatest e saem num único history_ready na hora', async () => {
    await request(app).get('/session/start/sessao-pareada-rec').set(KEY).expect(202)
    const sock = await socketOf('sessao-pareada-rec')
    const client = sessions.get('sessao-pareada-rec')
    expect(client.connectedOnce).toBe(false)
    sock.ev.emit('connection.update', { connection: 'open' })
    const beforeReady = webhooksOf('history_ready').length
    const jid = '5511955556666@s.whatsapp.net'

    sock.ev.emit('messaging-history.set', historyBlock(jid, 'PAR-1', now() - 3 * 86400, 0))
    sock.ev.emit('messaging-history.set', historyBlock(jid, 'PAR-2', now() - 2 * 86400, 3))
    sock.ev.emit('messaging-history.set', historyBlock(jid, 'PAR-3', now() - 86400, 3, true))
    await client.historyQueue
    const ready = webhooksOf('history_ready').slice(beforeReady)
    expect(ready).toHaveLength(1)
    expect(ready[0].body.data).toEqual({ syncType: 'RECENT', isLatest: true, chats: 3, messages: 3 })
    await sleepMs(300)
    expect(webhooksOf('history_ready').length).toBe(beforeReady + 1)
    for (const id of ['PAR-1', 'PAR-2', 'PAR-3']) expect(liveWebhookFor(id)).toBe(false)
  })

  it('setBackgroundSync: false desliga nas próximas conexões sem apagar o store; true volta', async () => {
    const client = sessions.get('sessao-h')
    await request(app).post('/client/setBackgroundSync/sessao-h').set(KEY).send({ flag: false }).expect(200)
    expect(client.getHistorySyncState().backgroundSync).toBe(false)
    expect(client.store.listMessages(chatId)).toHaveLength(3)
    await request(app).post('/client/setBackgroundSync/sessao-h').set(KEY).send({ flag: true }).expect(200)
    expect(client.getHistorySyncState().backgroundSync).toBe(true)
    expect(client.socketSyncFullHistory()).toBe(true)
  })
})

describe('Cooldown de sincronização (resyncAppState e syncHistory)', () => {
  it('resyncAppState(collection, false) bloqueia repetição por 6h, registra log e libera isInitialSync true', async () => {
    const { logger } = require('../src/logger')
    const infoSpy = jest.spyOn(logger, 'info').mockImplementation(() => { })
    const warnSpy = jest.spyOn(logger, 'warn').mockImplementation(() => { })
    const nowSpy = jest.spyOn(Date, 'now')
    let fakeNow = 1796670000000
    nowSpy.mockImplementation(() => fakeNow)

    try {
      await request(app).get('/session/start/sessao-cd-app').set(KEY).expect(202)
      const sock = await socketOf('sessao-cd-app')
      sock.ev.emit('connection.update', { connection: 'open' })

      // Primeira de cada collection passa
      await sock.resyncAppState(['critical_unblock_low'], false)
      expect(sock._rawResyncAppState).toHaveBeenCalledTimes(1)
      expect(sock._rawResyncAppState).toHaveBeenLastCalledWith(['critical_unblock_low'], false)

      await sock.resyncAppState(['regular_high'], false)
      expect(sock._rawResyncAppState).toHaveBeenCalledTimes(2)
      expect(sock._rawResyncAppState).toHaveBeenLastCalledWith(['regular_high'], false)

      // Segunda da mesma collection dentro de 6h não chama a original e loga sessionId + collection
      fakeNow += 10 * 60 * 1000
      await sock.resyncAppState(['critical_unblock_low'], false)
      expect(sock._rawResyncAppState).toHaveBeenCalledTimes(2)
      const logged = [...infoSpy.mock.calls, ...warnSpy.mock.calls].some(
        ([meta]) => meta && meta.sessionId === 'sessao-cd-app' && meta.collection === 'critical_unblock_low'
      )
      expect(logged).toBe(true)

      // isInitialSync true segue normal
      await sock.resyncAppState(['critical_unblock_low'], true)
      expect(sock._rawResyncAppState).toHaveBeenCalledTimes(3)
      expect(sock._rawResyncAppState).toHaveBeenLastCalledWith(['critical_unblock_low'], true)

      // Passadas 6 horas, libera novamente
      fakeNow += 6 * 60 * 60 * 1000
      await sock.resyncAppState(['critical_unblock_low'], false)
      expect(sock._rawResyncAppState).toHaveBeenCalledTimes(4)
      expect(sock._rawResyncAppState).toHaveBeenLastCalledWith(['critical_unblock_low'], false)
    } finally {
      nowSpy.mockRestore()
      infoSpy.mockRestore()
      warnSpy.mockRestore()
    }
  })

  it('syncHistory do mesmo chat dentro de 30 min não chama fetchMessageHistory e devolve history_sync_cooldown', async () => {
    const nowSpy = jest.spyOn(Date, 'now')
    let fakeNow = 1796670000000
    nowSpy.mockImplementation(() => fakeNow)

    try {
      await request(app).get('/session/start/sessao-cd-hist').set(KEY).expect(202)
      const sock = await socketOf('sessao-cd-hist')
      sock.ev.emit('connection.update', { connection: 'open' })

      const jidA = '5511977771111@s.whatsapp.net'
      const chatA = '5511977771111@c.us'
      const jidB = '5511977772222@s.whatsapp.net'
      const chatB = '5511977772222@c.us'
      const ts = Math.floor(fakeNow / 1000) - 600

      sock.ev.emit('messaging-history.set', {
        chats: [{ id: jidA }, { id: jidB }],
        contacts: [],
        messages: [
          { key: { remoteJid: jidA, fromMe: false, id: 'CD-A1' }, messageTimestamp: ts, message: { conversation: 'oi A' } },
          { key: { remoteJid: jidB, fromMe: false, id: 'CD-B1' }, messageTimestamp: ts, message: { conversation: 'oi B' } }
        ],
        syncType: 3,
        isLatest: false
      })
      await sessions.get('sessao-cd-hist').historyQueue

      sock.fetchMessageHistory.mockImplementation(async () => 'req-cd')

      // Primeiro pedido do chat A chama fetchMessageHistory
      const first = await request(app).post('/chat/syncHistory/sessao-cd-hist').set(KEY).send({ chatId: chatA, count: 20 })
      expect(first.status).toBe(200)
      expect(sock.fetchMessageHistory).toHaveBeenCalledTimes(1)

      // Segundo pedido do chat A dentro de 30 min não chama fetchMessageHistory
      fakeNow += 5 * 60 * 1000
      const second = await request(app).post('/chat/syncHistory/sessao-cd-hist').set(KEY).send({ chatId: chatA, count: 20 })
      expect(second.status).toBe(200)
      expect(second.body).toMatchObject({ success: true, pending: false, reason: 'history_sync_cooldown' })
      expect(sock.fetchMessageHistory).toHaveBeenCalledTimes(1)

      // Chat B ainda não pediu, então passa normalmente
      const otherChat = await request(app).post('/chat/syncHistory/sessao-cd-hist').set(KEY).send({ chatId: chatB, count: 20 })
      expect(otherChat.status).toBe(200)
      expect(sock.fetchMessageHistory).toHaveBeenCalledTimes(2)

      // Passados 30 minutos desde o primeiro pedido de A, libera novamente
      fakeNow += 25 * 60 * 1000
      const afterCooldown = await request(app).post('/chat/syncHistory/sessao-cd-hist').set(KEY).send({ chatId: chatA, count: 20 })
      expect(afterCooldown.status).toBe(200)
      expect(sock.fetchMessageHistory).toHaveBeenCalledTimes(3)
    } finally {
      nowSpy.mockRestore()
    }
  })
})

describe('Lote offline e recibo ativo (offline_batch e isOnline)', () => {
  const { BaileysClient } = require('../src/baileys/client')
  const clients = []
  const startDirect = async (dirName, extra = {}) => {
    const client = new BaileysClient({
      sessionId: dirName,
      authDir: path.join(process.env.SESSIONS_PATH, dirName),
      options: { fetchLatestVersion: false, probeIntervalMs: 0, offlineBatchFallbackMs: 40, ...extra }
    })
    clients.push(client)
    const origLoad = require('../src/baileys/loader').loadBaileys
    await client.initialize()
    return { client, sock: client.sock, origLoad }
  }

  afterAll(async () => {
    for (const c of clients) await c.destroy().catch(() => { })
  })

  it('ao vincular o socket, ev recebe connection.update { isOnline: true } sem zerar lastInboundAt', async () => {
    const client = new BaileysClient({
      sessionId: 'direto-isonline',
      authDir: path.join(process.env.SESSIONS_PATH, 'direto-isonline'),
      options: { fetchLatestVersion: false, probeIntervalMs: 0, offlineBatchFallbackMs: 40 }
    })
    clients.push(client)
    client.baileys = await require('../src/baileys/loader').loadBaileys()
    const origMake = client.baileys.makeWASocket
    const updates = []
    client.baileys = {
      ...client.baileys,
      makeWASocket: (opts) => {
        const sock = origMake(opts)
        sock.ev.on('connection.update', (u) => updates.push(u))
        return sock
      }
    }
    client.authState = { creds: { registered: true, me: { id: '5511900000000:9@s.whatsapp.net' } }, keys: {} }
    client.saveCreds = jest.fn(async () => { })
    client._connect()
    expect(updates).toContainEqual({ isOnline: true })
    expect(client.lastInboundAt).toBeNull()
  })

  it('sem CB:ib,,offline_preview, envia offline_batch count 100 após o timer e não derruba se sendNode falhar', async () => {
    const { logger } = require('../src/logger')
    const warn = jest.spyOn(logger, 'warn')
    const { client, sock } = await startDirect('direto-offline-sem-preview')
    client.authState.creds.me = { id: '5511900000000:9@s.whatsapp.net', name: 'Loja Teste' }
    sock.sendNode = jest.fn(async () => { throw new Error('sendNode failed') })
    sock.ev.emit('connection.update', { connection: 'open' })

    await waitFor(() => sock.sendNode.mock.calls.length >= 1)
    expect(sock.sendNode).toHaveBeenCalledTimes(1)
    expect(sock.sendNode).toHaveBeenCalledWith({
      tag: 'ib',
      attrs: {},
      content: [{ tag: 'offline_batch', attrs: { count: '100' } }]
    })
    expect(sock.end).not.toHaveBeenCalled()
    expect(client.getStateSync()).toBe('CONNECTED')
    expect(warn).toHaveBeenCalledWith(
      expect.objectContaining({ sessionId: 'direto-offline-sem-preview' }),
      expect.any(String)
    )
    warn.mockRestore()
  })

  it('se ws emitir CB:ib,,offline_preview antes do timer, sendNode não é chamado', async () => {
    const { client, sock } = await startDirect('direto-offline-com-preview')
    client.authState.creds.me = { id: '5511900000000:9@s.whatsapp.net', name: 'Loja Teste' }
    sock.sendNode = jest.fn(async () => { })
    sock.ev.emit('connection.update', { connection: 'open' })
    sock.ws.emit('CB:ib,,offline_preview', { tag: 'ib', attrs: {}, content: [{ tag: 'offline_preview', attrs: {} }] })

    await new Promise((resolve) => setTimeout(resolve, 90))
    expect(sock.sendNode).not.toHaveBeenCalled()
  })

  it('sem me.name no open, não chama presença nem dispara offline_batch', async () => {
    const { client, sock } = await startDirect('direto-sem-nome-nao-manda-offline', {
      presenceRetryIntervalMs: 30,
      presenceRetryTimeoutMs: 100
    })
    sock.sendNode = jest.fn(async () => { })
    sock.ev.emit('connection.update', { connection: 'open' })

    await new Promise((resolve) => setTimeout(resolve, 160))
    expect(sock.sendPresenceUpdate).not.toHaveBeenCalled()
    expect(sock.sendNode).not.toHaveBeenCalled()
    expect(client.getStateSync()).toBe('CONNECTED')
  })

  it('quando creds.update traz me.name após open, envia presença available uma vez e só então dispara offline_batch', async () => {
    const { client, sock } = await startDirect('direto-nome-por-creds-update', {
      presenceRetryIntervalMs: 500,
      presenceRetryTimeoutMs: 2000
    })
    const order = []
    sock.sendPresenceUpdate = jest.fn(async (type) => { order.push(`presence:${type}`) })
    sock.sendNode = jest.fn(async (node) => { order.push(`node:${node?.content?.[0]?.tag}`) })

    sock.ev.emit('connection.update', { connection: 'open' })
    const inboundBefore = client.lastInboundAt
    await new Promise((resolve) => setTimeout(resolve, 80))
    expect(sock.sendPresenceUpdate).not.toHaveBeenCalled()
    expect(sock.sendNode).not.toHaveBeenCalled()

    sock.ev.emit('creds.update', { me: { id: '5511900000000:9@s.whatsapp.net', name: 'Loja Teste' } })
    await waitFor(() => sock.sendNode.mock.calls.length >= 1)

    expect(sock.sendPresenceUpdate).toHaveBeenCalledTimes(1)
    expect(sock.sendPresenceUpdate).toHaveBeenCalledWith('available')
    expect(sock.sendNode).toHaveBeenCalledTimes(1)
    expect(order).toEqual(['presence:available', 'node:offline_batch'])
    expect(client.lastInboundAt).toBe(inboundBefore)
  })

  it('quando me.name aparece no retry curto sem creds.update, envia presença uma vez e dispara offline_batch se preview não veio', async () => {
    const { client, sock } = await startDirect('direto-nome-por-retry', {
      presenceRetryIntervalMs: 25,
      presenceRetryTimeoutMs: 500
    })
    sock.sendNode = jest.fn(async () => { })

    sock.ev.emit('connection.update', { connection: 'open' })
    await new Promise((resolve) => setTimeout(resolve, 40))
    expect(sock.sendPresenceUpdate).not.toHaveBeenCalled()
    expect(sock.sendNode).not.toHaveBeenCalled()

    client.authState.creds.me = { id: '5511900000000:9@s.whatsapp.net', name: 'Loja Retry' }
    await waitFor(() => sock.sendNode.mock.calls.length >= 1)

    expect(sock.sendPresenceUpdate).toHaveBeenCalledTimes(1)
    expect(sock.sendPresenceUpdate).toHaveBeenCalledWith('available')
    expect(sock.sendNode).toHaveBeenCalledTimes(1)
  })
})

describe('syncHistory com latest: true (página recente)', () => {
  it('com latest true pede fetchMessageHistory perto de agora com id novo, sem usar a âncora antiga e com cooldown separado', async () => {
    const nowSpy = jest.spyOn(Date, 'now')
    let fakeNow = 1796800000000
    nowSpy.mockImplementation(() => fakeNow)

    try {
      await request(app).get('/session/start/sessao-latest').set(KEY).expect(202)
      const sock = await socketOf('sessao-latest')
      sock.ev.emit('connection.update', { connection: 'open' })

      const jid = '5511966665555@s.whatsapp.net'
      const chat = '5511966665555@c.us'
      const oldTs = Math.floor(fakeNow / 1000) - 86400

      // Sem nenhuma mensagem no store ainda: com latest true NÃO devolve history_sync_waiting_initial
      sock.fetchMessageHistory.mockImplementationOnce(async () => {
        setImmediate(() => sock.ev.emit('messaging-history.set', {
          chats: [],
          contacts: [],
          messages: [{ key: { remoteJid: jid, fromMe: false, id: 'LAT-1' }, messageTimestamp: Math.floor(fakeNow / 1000) - 60, message: { conversation: 'oi recente' } }],
          syncType: 6,
          progress: 100,
          isLatest: true,
          peerDataRequestSessionId: 'lat-empty'
        }))
        return 'lat-empty'
      })
      const emptyLatest = await request(app).post('/chat/syncHistory/sessao-latest').set(KEY).send({ chatId: '5511966664444@c.us', count: 25, latest: true })
      expect(emptyLatest.status).toBe(200)
      expect(emptyLatest.body.message).not.toBe('history_sync_waiting_initial')
      expect(sock.fetchMessageHistory).toHaveBeenCalledTimes(1)
      expect(sock.fetchMessageHistory).toHaveBeenLastCalledWith(
        25,
        { remoteJid: '5511966664444@s.whatsapp.net', fromMe: false, id: expect.any(String) },
        Math.floor(fakeNow / 1000)
      )

      // Coloca mensagem antiga no store para o chat principal
      sock.ev.emit('messaging-history.set', {
        chats: [{ id: jid }],
        contacts: [],
        messages: [{ key: { remoteJid: jid, fromMe: false, id: 'OLD-ANCHOR' }, messageTimestamp: oldTs, message: { conversation: 'velha' } }],
        syncType: 3,
        isLatest: false
      })
      await sessions.get('sessao-latest').historyQueue

      sock.fetchMessageHistory.mockImplementationOnce(async () => {
        setImmediate(() => sock.ev.emit('messaging-history.set', {
          chats: [],
          contacts: [],
          messages: [{ key: { remoteJid: jid, fromMe: false, id: 'NEW-2242' }, messageTimestamp: Math.floor(fakeNow / 1000) - 30, message: { conversation: 'so tomar meu banho' } }],
          syncType: 6,
          progress: 100,
          isLatest: true,
          peerDataRequestSessionId: 'lat-1'
        }))
        return 'lat-1'
      })

      const res = await request(app).post('/chat/syncHistory/sessao-latest').set(KEY).send({ chatId: chat, count: 30, latest: true })
      expect(res.status).toBe(200)
      expect(res.body).toMatchObject({ success: true, syncType: 'ON_DEMAND', received: 1, count: 30 })
      const [, keyArg, tsArg] = sock.fetchMessageHistory.mock.calls[1]
      expect(keyArg).toMatchObject({ remoteJid: jid, fromMe: false })
      expect(keyArg.id).toBeTruthy()
      expect(keyArg.id).not.toBe('OLD-ANCHOR')
      expect(tsArg).toBe(Math.floor(fakeNow / 1000))

      // Cooldown próprio do latest bloqueia segunda chamada latest em 5 min
      fakeNow += 5 * 60 * 1000
      const resCd = await request(app).post('/chat/syncHistory/sessao-latest').set(KEY).send({ chatId: chat, count: 30, latest: true })
      expect(resCd.status).toBe(200)
      expect(resCd.body).toMatchObject({ success: true, pending: false, reason: 'history_sync_cooldown' })
      expect(sock.fetchMessageHistory).toHaveBeenCalledTimes(2)

      // Mas o pedido SEM latest (histórico antigo) NÃO foi bloqueado pelo cooldown do latest
      sock.fetchMessageHistory.mockImplementationOnce(async () => {
        setImmediate(() => sock.ev.emit('messaging-history.set', {
          chats: [],
          contacts: [],
          messages: [],
          syncType: 6,
          progress: 100,
          isLatest: true,
          peerDataRequestSessionId: 'old-1'
        }))
        return 'old-1'
      })
      const resOld = await request(app).post('/chat/syncHistory/sessao-latest').set(KEY).send({ chatId: chat, count: 20 })
      expect(resOld.status).toBe(200)
      expect(sock.fetchMessageHistory).toHaveBeenCalledTimes(3)
      expect(sock.fetchMessageHistory).toHaveBeenLastCalledWith(20, { remoteJid: jid, fromMe: false, id: 'OLD-ANCHOR' }, oldTs)
    } finally {
      nowSpy.mockRestore()
    }
  })
})
