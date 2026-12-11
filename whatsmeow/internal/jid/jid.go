// Package jid converte os JIDs do whatsmeow para os IDs no formato whatsapp-web.js que o Floume grava
// (espelho de src/baileys/jid.js). A fatia de mensagens amplia com a resolução LID → telefone pelo store.
package jid

import (
	"go.mau.fi/whatsmeow/types"
)

const (
	// UserServerWWebJS é o servidor de usuário no formato whatsapp-web.js.
	UserServerWWebJS = "c.us"
	StatusBroadcast  = "status@broadcast"
)

// WID é o objeto de ID do whatsapp-web.js: { server, user, _serialized }.
type WID struct {
	Server     string `json:"server"`
	User       string `json:"user"`
	Serialized string `json:"_serialized"`
}

// ToWWebJS devolve o ID sem device: usuário vira @c.us; LID, grupo, broadcast e newsletter mantêm o servidor.
func ToWWebJS(j types.JID) string {
	if j.IsEmpty() {
		return ""
	}
	server := j.Server
	if server == types.DefaultUserServer || server == types.LegacyUserServer {
		server = UserServerWWebJS
	}
	return j.User + "@" + server
}

// ToWID monta o objeto de ID; nil quando o JID é vazio.
func ToWID(j types.JID) *WID {
	serialized := ToWWebJS(j)
	if serialized == "" {
		return nil
	}
	server := j.Server
	if server == types.DefaultUserServer || server == types.LegacyUserServer {
		server = UserServerWWebJS
	}
	return &WID{Server: server, User: j.User, Serialized: serialized}
}

// IsLID diz se o JID é um LID (identificador oculto).
func IsLID(j types.JID) bool {
	return j.Server == types.HiddenUserServer
}

// Canonical prefere o telefone quando o endereço principal é LID e o alternativo é conhecido.
// Evita o mesmo contato aparecer no CRM como @lid e como @c.us.
func Canonical(primary, alt types.JID) types.JID {
	if IsLID(primary) && !alt.IsEmpty() && alt.Server == types.DefaultUserServer {
		return alt
	}
	return primary
}
