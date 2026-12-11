// Package events define os eventos que o serviço publica (webhook e WebSocket) e os payloads no formato
// do contrato (docs/tecnicos/whatsmeow-contrato.md, seção 2). Os nomes são os dataType do wwebjs atual.
package events

const (
	QR                    = "qr"
	Authenticated         = "authenticated"
	Ready                 = "ready"
	Disconnected          = "disconnected"
	AuthFailure           = "auth_failure"
	Code                  = "code"
	ChangeState           = "change_state"
	LoadingScreen         = "loading_screen"
	Message               = "message"
	MessageCreate         = "message_create"
	MessageAck            = "message_ack"
	MessageReaction       = "message_reaction"
	MessageEdit           = "message_edit"
	MessageRevokeEveryone = "message_revoke_everyone"
	Media                 = "media"
	HistoryReady          = "history_ready"
	ChatArchived          = "chat_archived"
	ChatUnarchived        = "chat_unarchived"
	ChatMuted             = "chat_muted"
	ChatUnmuted           = "chat_unmuted"
	ChatPinned            = "chat_pinned"
	ChatUnpinned          = "chat_unpinned"
	UnreadCount           = "unread_count"
	GroupJoin             = "group_join"
	GroupLeave            = "group_leave"
	GroupAdminChanged     = "group_admin_changed"
	Call                  = "call"
)

// Motivos de `disconnected` que o CRM já conhece.
const (
	ReasonLogout              = "LOGOUT"
	ReasonConflict            = "CONFLICT"
	ReasonForbidden           = "FORBIDDEN"
	ReasonMultideviceMismatch = "MULTIDEVICE_MISMATCH"
	ReasonConnectionLost      = "CONNECTION_LOST"
)

// Escala de ack do whatsapp-web.js.
const (
	AckError   = -1
	AckPending = 0
	AckServer  = 1
	AckDevice  = 2
	AckRead    = 3
	AckPlayed  = 4
)
