package server

import (
	channelhandlers "floume/wwebjs-whatsmeow/internal/handlers/channel"
	chathandlers "floume/wwebjs-whatsmeow/internal/handlers/chat"
	clienthandlers "floume/wwebjs-whatsmeow/internal/handlers/client"
	contacthandlers "floume/wwebjs-whatsmeow/internal/handlers/contact"
	groupchathandlers "floume/wwebjs-whatsmeow/internal/handlers/groupchat"
	"floume/wwebjs-whatsmeow/internal/handlers/health"
	messagehandlers "floume/wwebjs-whatsmeow/internal/handlers/messages"
	sessionhandlers "floume/wwebjs-whatsmeow/internal/handlers/session"
	"floume/wwebjs-whatsmeow/internal/httpapi"
)

// Modules é o registro de rotas do serviço. Cada fatia nova entra aqui com UMA linha, sem tocar no
// servidor nem nos middlewares:
//
//	messagehandlers.Routes, // internal/handlers/message
//	chathandlers.Routes,    // internal/handlers/chat
//
// Um módulo é uma função `func(httpapi.Deps) []httpapi.Route`. O servidor aplica, por rota:
// x-api-key (a menos que Public), validação do sessionId (Session) e rate limit (RateLimit).
// Rotas de /client, /chat, /groupChat, /message, /contact e /channel usam Session: httpapi.SessionConnected.
// Hooks de evento e o serializador completo de mensagens são registrados dentro do próprio módulo,
// por Deps.Sessions.OnEvent e Deps.Sessions.SetSerializer.
var Modules = []httpapi.Module{
	health.Routes,
	sessionhandlers.Routes,
	messagehandlers.Routes,   // internal/handlers/messages: envio, /message/*, lido e digitando
	chathandlers.Routes,      // /chat/* e as rotas de conversa de /client/*
	contacthandlers.Routes,   // /contact/* e as rotas de contato de /client/*
	groupchathandlers.Routes, // /groupChat/*, criar grupo e convites
	channelhandlers.Routes,   // /channel/* e as rotas de canal de /client/* (newsletter)
	clienthandlers.Routes,    // conta e conexão em /client/*: getClassInfo, getState, versão, recado, nome, foto, presença
}
