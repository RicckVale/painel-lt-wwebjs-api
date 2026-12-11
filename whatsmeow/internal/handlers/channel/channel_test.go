package channel

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/util/jsontime"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"

	"floume/wwebjs-whatsmeow/internal/chatstore/chatstoretest"
	"floume/wwebjs-whatsmeow/internal/handlers/common"
	"floume/wwebjs-whatsmeow/internal/httpapi"
)

var (
	news    = types.NewJID("120363000000000099", types.NewsletterServer)
	me      = types.NewJID("5511888880000", types.DefaultUserServer)
	created = time.Unix(1765000000, 0)
)

const newsID = "120363000000000099@newsletter"

type fakeWA struct {
	err        error
	info       *types.NewsletterMetadata
	list       []*types.NewsletterMetadata
	createdIn  []whatsmeow.CreateNewsletterParams
	followed   []types.JID
	unfollowed []types.JID
	muted      []bool
	messages   []*types.NewsletterMessage
	fetchCount int
	viewed     []types.MessageServerID
	sent       []*waE2E.Message
	invites    []string
}

func (f *fakeWA) GetNewsletterInfo(_ context.Context, j types.JID) (*types.NewsletterMetadata, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.info, nil
}

func (f *fakeWA) GetNewsletterInfoWithInvite(_ context.Context, key string) (*types.NewsletterMetadata, error) {
	if f.err != nil {
		return nil, f.err
	}
	f.invites = append(f.invites, key)
	return f.info, nil
}

func (f *fakeWA) GetSubscribedNewsletters(context.Context) ([]*types.NewsletterMetadata, error) {
	return f.list, f.err
}

func (f *fakeWA) CreateNewsletter(_ context.Context, params whatsmeow.CreateNewsletterParams) (*types.NewsletterMetadata, error) {
	if f.err != nil {
		return nil, f.err
	}
	f.createdIn = append(f.createdIn, params)
	meta := metadata(params.Name, types.NewsletterRoleOwner)
	meta.ThreadMeta.Description.Text = params.Description
	return meta, nil
}

func (f *fakeWA) FollowNewsletter(_ context.Context, j types.JID) error {
	f.followed = append(f.followed, j)
	return f.err
}

func (f *fakeWA) UnfollowNewsletter(_ context.Context, j types.JID) error {
	f.unfollowed = append(f.unfollowed, j)
	return f.err
}

func (f *fakeWA) NewsletterToggleMute(_ context.Context, _ types.JID, mute bool) error {
	if f.err != nil {
		return f.err
	}
	f.muted = append(f.muted, mute)
	return nil
}

func (f *fakeWA) GetNewsletterMessages(_ context.Context, _ types.JID, params *whatsmeow.GetNewsletterMessagesParams) ([]*types.NewsletterMessage, error) {
	if f.err != nil {
		return nil, f.err
	}
	f.fetchCount = params.Count
	return f.messages, nil
}

func (f *fakeWA) NewsletterMarkViewed(_ context.Context, _ types.JID, ids []types.MessageServerID) error {
	if f.err != nil {
		return f.err
	}
	f.viewed = append(f.viewed, ids...)
	return nil
}

func (f *fakeWA) SendMessage(_ context.Context, _ types.JID, message *waE2E.Message, _ ...whatsmeow.SendRequestExtra) (whatsmeow.SendResponse, error) {
	if f.err != nil {
		return whatsmeow.SendResponse{}, f.err
	}
	f.sent = append(f.sent, message)
	return whatsmeow.SendResponse{ID: "3EB0CANAL1", ServerID: 77, Timestamp: created}, nil
}

type fakeBackend struct{ wa *fakeWA }

func (b fakeBackend) WA(sessionID string) (WA, types.JID, bool) {
	if b.wa == nil || sessionID != "s1" {
		return nil, types.EmptyJID, false
	}
	return b.wa, me, true
}

func metadata(name string, role types.NewsletterRole) *types.NewsletterMetadata {
	return &types.NewsletterMetadata{
		ID: news,
		ThreadMeta: types.NewsletterThreadMetadata{
			CreationTime:      jsontime.UnixString{Time: created},
			InviteCode:        "0029VaCodigo",
			Name:              types.NewsletterText{Text: name},
			Description:       types.NewsletterText{Text: "Novidades da loja"},
			SubscriberCount:   42,
			VerificationState: types.NewsletterVerificationStateVerified,
			Picture:           &types.ProfilePictureInfo{URL: "https://pps.test/foto.jpg"},
		},
		ViewerMeta: &types.NewsletterViewerMetadata{Mute: types.NewsletterMuteOn, Role: role},
	}
}

type fixture struct {
	t       *testing.T
	wa      *fakeWA
	handler http.Handler
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	wa := &fakeWA{info: metadata("Canal da Loja", types.NewsletterRoleSubscriber)}
	routes := RoutesFor(fakeBackend{wa}, common.Options{Log: zerolog.Nop(), BodyLimit: 1 << 20})
	return &fixture{t: t, wa: wa, handler: chatstoretest.Serve(routes)}
}

func (f *fixture) post(path, body string) (int, map[string]any) {
	f.t.Helper()
	return chatstoretest.Post(f.t, f.handler, path+"/s1", body)
}

func wantError(t *testing.T, status int, body map[string]any, wantStatus int, wantMessage string) {
	t.Helper()
	if status != wantStatus || body["success"] != false || body["error"] != wantMessage {
		t.Errorf("= %d %v; quero %d %q", status, body, wantStatus, wantMessage)
	}
}

func TestRoutesAreRegisteredOnceAndRequireConnectedSession(t *testing.T) {
	routes := RoutesFor(fakeBackend{}, common.Options{Log: zerolog.Nop()})
	seen := map[string]bool{}
	for _, r := range routes {
		key := r.Method + " " + r.Path
		if seen[key] {
			t.Errorf("rota duplicada: %s", key)
		}
		seen[key] = true
		if r.Public || r.Session != httpapi.SessionConnected || !strings.HasSuffix(r.Path, "/{sessionId}") {
			t.Errorf("rota %s: public=%v session=%v", key, r.Public, r.Session)
		}
	}
	// As 17 rotas /channel do contrato e as 6 de canal em /client.
	for _, want := range []string{
		"GET /client/getChannels/{sessionId}", "POST /client/getChannelByInviteCode/{sessionId}", "POST /client/createChannel/{sessionId}",
		"POST /client/subscribeToChannel/{sessionId}", "POST /client/unsubscribeFromChannel/{sessionId}", "POST /client/searchChannels/{sessionId}",
		"POST /channel/getClassInfo/{sessionId}", "POST /channel/fetchMessages/{sessionId}", "POST /channel/sendMessage/{sessionId}",
		"POST /channel/sendSeen/{sessionId}", "POST /channel/mute/{sessionId}", "POST /channel/unmute/{sessionId}",
		"POST /channel/setSubject/{sessionId}", "POST /channel/setDescription/{sessionId}", "POST /channel/setProfilePicture/{sessionId}",
		"POST /channel/setReactionSetting/{sessionId}", "POST /channel/deleteChannel/{sessionId}", "POST /channel/getSubscribers/{sessionId}",
		"POST /channel/acceptChannelAdminInvite/{sessionId}", "POST /channel/sendChannelAdminInvite/{sessionId}",
		"POST /channel/revokeChannelAdminInvite/{sessionId}", "POST /channel/demoteChannelAdmin/{sessionId}",
		"POST /channel/transferChannelOwnership/{sessionId}",
	} {
		if !seen[want] {
			t.Errorf("rota do contrato ausente: %s", want)
		}
	}
	if len(routes) != 23 {
		t.Errorf("rotas = %d; quero 23", len(routes))
	}
}

func TestGetChannelsAndClassInfo(t *testing.T) {
	f := newFixture(t)
	f.wa.list = []*types.NewsletterMetadata{metadata("Canal da Loja", types.NewsletterRoleOwner)}
	status, body := chatstoretest.Do(t, f.handler, http.MethodGet, "/client/getChannels/s1", "")
	list, _ := body["result"].([]any)
	if status != http.StatusOK || len(list) != 1 {
		t.Fatalf("getChannels = %d %v", status, body)
	}
	ch := list[0].(map[string]any)
	id, _ := ch["id"].(map[string]any)
	if id["_serialized"] != newsID || id["server"] != "newsletter" || ch["name"] != "Canal da Loja" || ch["isChannel"] != true ||
		ch["isGroup"] != false || ch["isReadOnly"] != false || ch["isMuted"] != true || ch["description"] != "Novidades da loja" ||
		ch["timestamp"] != float64(created.Unix()) {
		t.Errorf("canal = %v", ch)
	}
	meta, _ := ch["channelMetadata"].(map[string]any)
	if meta["inviteCode"] != "0029VaCodigo" || meta["subscribersCount"] != float64(42) || meta["verified"] != true ||
		meta["membershipType"] != "owner" || meta["pictureUrl"] != "https://pps.test/foto.jpg" {
		t.Errorf("channelMetadata = %v", meta)
	}

	// Lista vazia sai como [], não null.
	f.wa.list = nil
	if _, body := chatstoretest.Do(t, f.handler, http.MethodGet, "/client/getChannels/s1", ""); body["result"] == nil {
		t.Errorf("lista vazia deveria ser []: %v", body)
	}

	status, body = f.post("/channel/getClassInfo", `{"chatId":"`+newsID+`"}`)
	channel, _ := body["channel"].(map[string]any)
	if status != http.StatusOK || channel["name"] != "Canal da Loja" || channel["isReadOnly"] != true {
		t.Errorf("getClassInfo de quem só segue = %d %v", status, body)
	}
}

func TestChannelIDValidationFollowsTheNodeTexts(t *testing.T) {
	f := newFixture(t)
	for _, path := range []string{"/channel/getClassInfo", "/channel/fetchMessages", "/channel/sendSeen", "/channel/mute", "/channel/sendMessage"} {
		status, body := f.post(path, `{"chatId":""}`)
		wantError(t, status, body, http.StatusNotFound, "Channel not Found")
		status, body = f.post(path, `{"chatId":"5511999990000@c.us"}`)
		wantError(t, status, body, http.StatusBadRequest, "The chat is not a channel")
	}
	// Canal que a conta não enxerga.
	f.wa.info = nil
	status, body := f.post("/channel/getClassInfo", `{"chatId":"`+newsID+`"}`)
	wantError(t, status, body, http.StatusNotFound, "Channel not Found")
	status, body = f.post("/channel/mute", `{"chatId":`)
	wantError(t, status, body, http.StatusBadRequest, "invalid request body")
	if len(f.wa.muted) != 0 {
		t.Errorf("nada deveria ter sido enviado: %v", f.wa.muted)
	}
}

func TestInviteCreateFollowAndMute(t *testing.T) {
	f := newFixture(t)
	status, body := f.post("/client/getChannelByInviteCode", `{"inviteCode":"https://whatsapp.com/channel/0029VaCodigo"}`)
	if result, _ := body["result"].(map[string]any); status != http.StatusOK || result["name"] != "Canal da Loja" {
		t.Errorf("getChannelByInviteCode = %d %v", status, body)
	}
	if len(f.wa.invites) != 1 || f.wa.invites[0] != "0029VaCodigo" {
		t.Errorf("código enviado = %v", f.wa.invites)
	}
	status, body = f.post("/client/getChannelByInviteCode", `{"inviteCode":" "}`)
	wantError(t, status, body, http.StatusBadRequest, "inviteCode is required")

	jpeg := base64.StdEncoding.EncodeToString([]byte("\xff\xd8\xff\xe0\x00\x10JFIF\x00rest"))
	status, body = f.post("/client/createChannel", `{"title":"Ofertas","options":{"description":"Só promoções","picture":{"mimetype":"image/jpeg","data":"`+jpeg+`"}}}`)
	result, _ := body["result"].(map[string]any)
	nid, _ := result["nid"].(map[string]any)
	if status != http.StatusOK || result["title"] != "Ofertas" || nid["_serialized"] != newsID ||
		result["inviteLink"] != "https://whatsapp.com/channel/0029VaCodigo" || result["createdAtTs"] != float64(created.Unix()) {
		t.Errorf("createChannel = %d %v", status, body)
	}
	if got := f.wa.createdIn[0]; got.Name != "Ofertas" || got.Description != "Só promoções" || len(got.Picture) == 0 {
		t.Errorf("parâmetros = %+v", got)
	}
	status, body = f.post("/client/createChannel", `{"title":""}`)
	wantError(t, status, body, http.StatusBadRequest, "title is required")
	status, body = f.post("/client/createChannel", `{"title":"x","options":{"picture":{"mimetype":"image/png","data":"`+base64.StdEncoding.EncodeToString([]byte("não é jpeg"))+`"}}}`)
	wantError(t, status, body, http.StatusBadRequest, "invalid picture")
	if len(f.wa.createdIn) != 1 {
		t.Errorf("entrada inválida não pode chegar ao WhatsApp: %d", len(f.wa.createdIn))
	}

	for path, list := range map[string]*[]types.JID{"/client/subscribeToChannel": &f.wa.followed, "/client/unsubscribeFromChannel": &f.wa.unfollowed} {
		status, body := f.post(path, `{"channelId":"`+newsID+`"}`)
		if status != http.StatusOK || body["result"] != true || len(*list) != 1 || (*list)[0] != news {
			t.Errorf("%s = %d %v %v", path, status, body, *list)
		}
		status, body = f.post(path, `{"channelId":"5511999990000@c.us"}`)
		wantError(t, status, body, http.StatusBadRequest, "The chat is not a channel")
	}

	for _, path := range []string{"/channel/mute", "/channel/unmute"} {
		if status, body := f.post(path, `{"chatId":"`+newsID+`"}`); status != http.StatusOK || body["result"] != true {
			t.Errorf("%s = %d %v", path, status, body)
		}
	}
	if len(f.wa.muted) != 2 || !f.wa.muted[0] || f.wa.muted[1] {
		t.Errorf("mute = %v", f.wa.muted)
	}
}

func TestFetchSeenAndSend(t *testing.T) {
	f := newFixture(t)
	f.wa.messages = []*types.NewsletterMessage{
		{MessageServerID: 10, MessageID: "M10", Timestamp: created, Message: &waE2E.Message{Conversation: proto.String("primeiro post")}},
		{MessageServerID: 11, MessageID: "M11", Timestamp: created.Add(time.Hour), Message: &waE2E.Message{Conversation: proto.String("segundo post")}},
		{MessageServerID: 12, Timestamp: created.Add(2 * time.Hour)}, // sem conteúdo (só contadores)
	}
	status, body := f.post("/channel/fetchMessages", `{"chatId":"`+newsID+`","searchOptions":{"limit":2}}`)
	msgs, _ := body["messages"].([]any)
	if status != http.StatusOK || len(msgs) != 2 || f.wa.fetchCount != 2 {
		t.Fatalf("fetchMessages = %d %v (count %d)", status, body, f.wa.fetchCount)
	}
	first := msgs[0].(map[string]any)
	id, _ := first["id"].(map[string]any)
	if first["body"] != "primeiro post" || id["remote"] != newsID || id["id"] != "M10" || first["from"] != newsID {
		t.Errorf("mensagem = %v", first)
	}
	// Limite padrão e teto.
	f.post("/channel/fetchMessages", `{"chatId":"`+newsID+`"}`)
	if f.wa.fetchCount != defaultFetchLimit {
		t.Errorf("limite padrão = %d", f.wa.fetchCount)
	}
	f.post("/channel/fetchMessages", `{"chatId":"`+newsID+`","searchOptions":{"limit":100000}}`)
	if f.wa.fetchCount != maxFetchLimit {
		t.Errorf("teto = %d", f.wa.fetchCount)
	}

	if status, body := f.post("/channel/sendSeen", `{"chatId":"`+newsID+`"}`); status != http.StatusOK || body["result"] != true {
		t.Errorf("sendSeen = %d %v", status, body)
	}
	if len(f.wa.viewed) != 3 || f.wa.viewed[0] != 10 || f.wa.viewed[2] != 12 {
		t.Errorf("visualizadas = %v", f.wa.viewed)
	}

	status, body = f.post("/channel/sendMessage", `{"chatId":"`+newsID+`","contentType":"string","content":"post novo"}`)
	msg, _ := body["message"].(map[string]any)
	if status != http.StatusOK || msg["body"] != "post novo" || msg["fromMe"] != true || len(f.wa.sent) != 1 || f.wa.sent[0].GetConversation() != "post novo" {
		t.Errorf("sendMessage = %d %v", status, body)
	}
	status, body = f.post("/channel/sendMessage", `{"chatId":"`+newsID+`","contentType":"string","content":""}`)
	wantError(t, status, body, http.StatusBadRequest, "invalid content")
	status, body = f.post("/channel/sendMessage", `{"chatId":"`+newsID+`","contentType":"MessageMedia","content":{"mimetype":"image/jpeg","data":"AAAA"}}`)
	if status != http.StatusNotImplemented || body["error"] != httpapi.NotSupportedMessage {
		t.Errorf("mídia em canal = %d %v", status, body)
	}
	status, body = f.post("/channel/sendMessage", `{"chatId":"`+newsID+`","contentType":"qualquer","content":"x"}`)
	wantError(t, status, body, http.StatusBadRequest, "invalid contentType")
}

func TestUnsupportedAndFailures(t *testing.T) {
	f := newFixture(t)
	for _, path := range []string{"/client/searchChannels", "/channel/setSubject", "/channel/deleteChannel", "/channel/transferChannelOwnership"} {
		status, body := f.post(path, `{"chatId":"`+newsID+`"}`)
		if status != http.StatusNotImplemented || body["error"] != httpapi.NotSupportedMessage || body["message"] != httpapi.NotSupportedMessage {
			t.Errorf("%s = %d %v", path, status, body)
		}
	}

	f.wa.err = errors.New("mex error: detalhe interno /root/sessions")
	cases := map[string]string{
		"/channel/getClassInfo":  "channel_info_failed",
		"/channel/fetchMessages": "channel_messages_failed",
		"/channel/mute":          "channel_mute_failed",
		"/channel/sendSeen":      "channel_messages_failed",
		"/channel/sendMessage":   "channel_send_failed",
	}
	for path, code := range cases {
		status, body := f.post(path, `{"chatId":"`+newsID+`","contentType":"string","content":"x"}`)
		wantError(t, status, body, http.StatusInternalServerError, code)
	}
	status, body := chatstoretest.Do(t, f.handler, http.MethodGet, "/client/getChannels/s1", "")
	wantError(t, status, body, http.StatusInternalServerError, "channel_list_failed")
	status, body = f.post("/client/subscribeToChannel", `{"channelId":"`+newsID+`"}`)
	wantError(t, status, body, http.StatusInternalServerError, "channel_follow_failed")

	// Sessão que saiu da memória entre o middleware e o handler.
	handler := chatstoretest.Serve(RoutesFor(fakeBackend{}, common.Options{Log: zerolog.Nop(), BodyLimit: 1 << 20}))
	status, body = chatstoretest.Post(t, handler, "/channel/mute/s1", `{"chatId":"`+newsID+`"}`)
	wantError(t, status, body, http.StatusNotFound, "session_not_found")
}
