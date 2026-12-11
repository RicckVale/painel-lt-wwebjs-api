package events

// Payloads de `data` por dataType. Structs (e não mapas) para a ordem das chaves ficar estável.

type QRData struct {
	QR string `json:"qr"`
}

type DisconnectedData struct {
	Reason string `json:"reason"`
}

type AuthFailureData struct {
	Msg string `json:"msg"`
}

type CodeData struct {
	Code string `json:"code"`
}

type StateData struct {
	State string `json:"state"`
}

// MessageData serve a `message` e `message_create`.
type MessageData struct {
	Message any `json:"message"`
}

type MessageAckData struct {
	Message any `json:"message"`
	Ack     int `json:"ack"`
}

type MessageReactionData struct {
	Reaction any `json:"reaction"`
}

type MessageEditData struct {
	Message  any    `json:"message"`
	NewBody  string `json:"newBody"`
	PrevBody string `json:"prevBody"`
}

type MessageRevokeData struct {
	Message    any `json:"message"`
	RevokedMsg any `json:"revokedMsg"`
}

// MessageMedia é a mídia em base64, como o whatsapp-web.js devolve.
type MessageMedia struct {
	Mimetype string `json:"mimetype"`
	Data     string `json:"data"`
	Filename string `json:"filename,omitempty"`
}

type MediaData struct {
	MessageMedia MessageMedia `json:"messageMedia"`
	Message      any          `json:"message"`
}

// HistoryReadyData: chats e messages são contagens, nunca listas.
type HistoryReadyData struct {
	SyncType string `json:"syncType"`
	IsLatest bool   `json:"isLatest"`
	Chats    int    `json:"chats"`
	Messages int    `json:"messages"`
}

type GroupNotificationData struct {
	Notification any `json:"notification"`
}

type CallData struct {
	Call any `json:"call"`
}
