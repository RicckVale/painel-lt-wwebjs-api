// PM2 de produção (Server 2): o processo crm-wwebjs-api roda o binário Go, não mais o node server.js.
// cwd é a raiz do repositório: o binário lê ./.env e grava em ./sessions/whatsmeow.db (SESSIONS_PATH).
// Primeira troca: pm2 delete crm-wwebjs-api && pm2 start ecosystem.config.cjs && pm2 save
// Deploys seguintes: scripts/build.sh && pm2 restart crm-wwebjs-api
module.exports = {
  apps: [
    {
      name: 'crm-wwebjs-api',
      cwd: __dirname,
      script: './whatsmeow/bin/wwebjs-whatsmeow',
      interpreter: 'none',
      exec_mode: 'fork',
      instances: 1,
      autorestart: true,
      // SIGTERM fecha as sessões sem logout (a credencial fica no banco); o binário espera até 20 s.
      kill_timeout: 25000,
      env: {
        PORT: '7118'
      }
    }
  ]
}
