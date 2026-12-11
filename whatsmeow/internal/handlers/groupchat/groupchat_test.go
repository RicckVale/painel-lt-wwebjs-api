package groupchat

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"

	"floume/wwebjs-whatsmeow/internal/chatstore"
	"floume/wwebjs-whatsmeow/internal/chatstore/chatstoretest"
	"floume/wwebjs-whatsmeow/internal/handlers/common"
)

var (
	baseTime = time.Unix(1765450000, 0)
	maria    = types.NewJID("5511999990000", types.DefaultUserServer)
	mariaLID = types.NewJID("123456789012345", types.HiddenUserServer)
	joao     = types.NewJID("5511777770000", types.DefaultUserServer)
	group    = types.NewJID("120363000000000001", types.GroupServer)
)

const (
	mariaID = "5511999990000@c.us"
	joaoID  = "5511777770000@c.us"
	groupID = "120363000000000001@g.us"
)

type participantsCall struct {
	group  types.JID
	users  []types.JID
	action string
}

// fakeWA grava as chamadas e devolve o que o teste preparou.
type fakeWA struct {
	created       []whatsmeow.ReqCreateGroup
	createResult  *types.GroupInfo
	participants  []participantsCall
	participantOK []types.GroupParticipant
	inviteResets  []bool
	joined        []string
	linkInfo      *types.GroupInfo
	left          []types.JID
	names         []string
	topics        []string
	announce      []bool
	locked        []bool
	photos        [][]byte
	pending       []types.GroupParticipantRequest
	requests      []participantsCall
	err           error
}

func (f *fakeWA) CreateGroup(_ context.Context, req whatsmeow.ReqCreateGroup) (*types.GroupInfo, error) {
	if f.err != nil {
		return nil, f.err
	}
	f.created = append(f.created, req)
	return f.createResult, nil
}

func (f *fakeWA) UpdateGroupParticipants(_ context.Context, g types.JID, users []types.JID, action whatsmeow.ParticipantChange) ([]types.GroupParticipant, error) {
	if f.err != nil {
		return nil, f.err
	}
	f.participants = append(f.participants, participantsCall{group: g, users: users, action: string(action)})
	return f.participantOK, nil
}

func (f *fakeWA) GetGroupInviteLink(_ context.Context, _ types.JID, reset bool) (string, error) {
	if f.err != nil {
		return "", f.err
	}
	f.inviteResets = append(f.inviteResets, reset)
	if reset {
		return whatsmeow.InviteLinkPrefix + "NOVOCODIGO123", nil
	}
	return whatsmeow.InviteLinkPrefix + "CODIGOATUAL123", nil
}

func (f *fakeWA) JoinGroupWithLink(_ context.Context, code string) (types.JID, error) {
	if f.err != nil {
		return types.EmptyJID, f.err
	}
	f.joined = append(f.joined, code)
	return group, nil
}

func (f *fakeWA) GetGroupInfoFromLink(_ context.Context, code string) (*types.GroupInfo, error) {
	if f.err != nil {
		return nil, f.err
	}
	f.joined = append(f.joined, code)
	return f.linkInfo, nil
}

func (f *fakeWA) LeaveGroup(_ context.Context, g types.JID) error {
	if f.err != nil {
		return f.err
	}
	f.left = append(f.left, g)
	return nil
}

func (f *fakeWA) SetGroupName(_ context.Context, _ types.JID, name string) error {
	if f.err != nil {
		return f.err
	}
	f.names = append(f.names, name)
	return nil
}

func (f *fakeWA) SetGroupTopic(_ context.Context, _ types.JID, previousID, newID, topic string) error {
	if f.err != nil {
		return f.err
	}
	f.topics = append(f.topics, previousID+"|"+newID+"|"+topic)
	return nil
}

func (f *fakeWA) SetGroupAnnounce(_ context.Context, _ types.JID, announce bool) error {
	if f.err != nil {
		return f.err
	}
	f.announce = append(f.announce, announce)
	return nil
}

func (f *fakeWA) SetGroupLocked(_ context.Context, _ types.JID, locked bool) error {
	if f.err != nil {
		return f.err
	}
	f.locked = append(f.locked, locked)
	return nil
}

func (f *fakeWA) SetGroupPhoto(_ context.Context, _ types.JID, avatar []byte) (string, error) {
	if f.err != nil {
		return "", f.err
	}
	f.photos = append(f.photos, avatar)
	return "pic-1", nil
}

func (f *fakeWA) GetGroupRequestParticipants(context.Context, types.JID) ([]types.GroupParticipantRequest, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.pending, nil
}

func (f *fakeWA) UpdateGroupRequestParticipants(_ context.Context, g types.JID, users []types.JID, action whatsmeow.ParticipantRequestChange) ([]types.GroupParticipant, error) {
	if f.err != nil {
		return nil, f.err
	}
	f.requests = append(f.requests, participantsCall{group: g, users: users, action: string(action)})
	out := make([]types.GroupParticipant, 0, len(users))
	for _, u := range users {
		out = append(out, types.GroupParticipant{JID: u})
	}
	return out, nil
}

type fakeBackend struct{ wa *fakeWA }

func (b fakeBackend) WA(string) (WA, bool) { return b.wa, b.wa != nil }

type fixture struct {
	t       *testing.T
	store   *chatstore.Service
	sess    *chatstoretest.Session
	wa      *fakeWA
	handler http.Handler
	now     time.Time
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	store, sessions := chatstoretest.New(t, nil)
	f := &fixture{t: t, store: store, wa: &fakeWA{}, now: baseTime}
	store.WithClock(func() time.Time { return f.now })
	f.sess = sessions.Add(chatstoretest.NewSession("s1"))
	f.handler = chatstoretest.Serve(RoutesFor(fakeBackend{f.wa}, store, common.Options{Log: zerolog.Nop(), BodyLimit: 1 << 20, QueryTimeout: 5 * time.Second}))
	return f
}

func (f *fixture) post(path, body string) (int, map[string]any) {
	f.t.Helper()
	return chatstoretest.Post(f.t, f.handler, path+"/s1", body)
}

func wantError(t *testing.T, status int, body map[string]any, wantStatus int, wantError string) {
	t.Helper()
	if status != wantStatus || body["success"] != false || body["error"] != wantError {
		t.Errorf("resposta = %d %v; esperado %d com error=%q", status, body, wantStatus, wantError)
	}
}

func TestCreateGroup(t *testing.T) {
	f := newFixture(t)
	f.wa.createResult = &types.GroupInfo{
		JID: group,
		Participants: []types.GroupParticipant{
			{JID: f.sess.MeJID, IsAdmin: true, IsSuperAdmin: true},
			{JID: mariaLID, PhoneNumber: maria},
			{JID: joao, Error: 403}, // privacidade: não pode ser adicionado direto
		},
	}
	// Participante como texto e como objeto de contato do whatsapp-web.js.
	status, body := f.post("/client/createGroup", `{"title":" Equipe ","participants":["`+mariaID+`",{"id":{"_serialized":"`+joaoID+`"}}]}`)
	if status != http.StatusOK || body["success"] != true {
		t.Fatalf("createGroup = %d %v", status, body)
	}
	if len(f.wa.created) != 1 || f.wa.created[0].Name != "Equipe" || len(f.wa.created[0].Participants) != 2 ||
		f.wa.created[0].Participants[0] != maria || f.wa.created[0].Participants[1] != joao {
		t.Fatalf("pedido de criação = %+v", f.wa.created)
	}
	// O CRM lê `response` e devolve como `group`.
	response, _ := body["response"].(map[string]any)
	gid, _ := response["gid"].(map[string]any)
	if response["title"] != "Equipe" || gid["_serialized"] != groupID {
		t.Errorf("response = %v", response)
	}
	participants, _ := response["participants"].(map[string]any)
	added, _ := participants[mariaID].(map[string]any)
	refused, _ := participants[joaoID].(map[string]any)
	creator, _ := participants["5511888880000@c.us"].(map[string]any)
	if added["statusCode"] != float64(200) || added["isGroupCreator"] != false || creator["isGroupCreator"] != true {
		t.Errorf("participantes adicionados = %v", participants)
	}
	if refused["statusCode"] != float64(403) || refused["message"] != "403" {
		t.Errorf("participante recusado pelo WhatsApp deveria sair com o código: %v", refused)
	}
}

func TestCreateGroupRejectsInvalidInput(t *testing.T) {
	f := newFixture(t)
	cases := map[string]string{
		`{"title":"","participants":["` + mariaID + `"]}`:                                 "invalid title",
		`{"title":"` + strings.Repeat("x", 101) + `","participants":["` + mariaID + `"]}`: "invalid title",
		`{"title":"Equipe"}`:                                    "participantIds is required",
		`{"title":"Equipe","participants":[]}`:                  "participantIds is required",
		`{"title":"Equipe","participants":["lixo"]}`:            "invalid participant id",
		`{"title":"Equipe","participants":["` + groupID + `"]}`: "invalid participant id",
	}
	for body, want := range cases {
		status, resp := f.post("/client/createGroup", body)
		wantError(t, status, resp, http.StatusBadRequest, want)
	}
	if len(f.wa.created) != 0 {
		t.Errorf("entrada inválida não pode criar grupo: %+v", f.wa.created)
	}
}

func TestInviteRoutes(t *testing.T) {
	f := newFixture(t)
	// Aceita o código ou o link inteiro.
	status, body := f.post("/client/acceptInvite", `{"inviteCode":"https://chat.whatsapp.com/AbCdEf123456?mode=x"}`)
	if status != http.StatusOK || body["acceptInvite"] != groupID || f.wa.joined[0] != "AbCdEf123456" {
		t.Fatalf("acceptInvite = %d %v (código %v)", status, body, f.wa.joined)
	}
	f.wa.linkInfo = &types.GroupInfo{JID: group, GroupName: types.GroupName{Name: "Equipe"}, Participants: []types.GroupParticipant{{JID: maria}}}
	status, body = f.post("/client/getInviteInfo", `{"inviteCode":"AbCdEf123456"}`)
	info, _ := body["inviteInfo"].(map[string]any)
	if status != http.StatusOK || info["subject"] != "Equipe" || info["size"] != float64(1) {
		t.Fatalf("getInviteInfo = %d %v", status, body)
	}
	for _, code := range []string{"", "a b", "../../etc", "x"} {
		status, body = f.post("/client/acceptInvite", `{"inviteCode":"`+code+`"}`)
		wantError(t, status, body, http.StatusBadRequest, "invalid inviteCode")
	}

	status, body = f.post("/groupChat/getInviteCode", `{"chatId":"`+groupID+`"}`)
	if status != http.StatusOK || body["inviteCode"] != "CODIGOATUAL123" {
		t.Fatalf("getInviteCode devolve só o código, sem o prefixo do link: %d %v", status, body)
	}
	status, body = f.post("/groupChat/revokeInvite", `{"chatId":"`+groupID+`"}`)
	if status != http.StatusOK || body["result"] != "NOVOCODIGO123" {
		t.Fatalf("revokeInvite devolve o código novo: %d %v", status, body)
	}
	if len(f.wa.inviteResets) != 2 || f.wa.inviteResets[0] || !f.wa.inviteResets[1] {
		t.Errorf("só o revokeInvite reinicia o link: %v", f.wa.inviteResets)
	}
}

func TestParticipantRoutes(t *testing.T) {
	f := newFixture(t)
	f.sess.MapLID(mariaLID, maria)
	f.wa.participantOK = []types.GroupParticipant{{JID: mariaLID}, {JID: joao, Error: 409}}
	want := map[string]string{
		"/groupChat/addParticipants":     "add",
		"/groupChat/removeParticipants":  "remove",
		"/groupChat/promoteParticipants": "promote",
		"/groupChat/demoteParticipants":  "demote",
	}
	for path, action := range want {
		f.wa.participants = nil
		status, body := f.post(path, `{"chatId":"`+groupID+`","participantIds":["`+mariaID+`","`+joaoID+`"]}`)
		if status != http.StatusOK || body["success"] != true {
			t.Fatalf("%s = %d %v", path, status, body)
		}
		call := f.wa.participants[0]
		if call.action != action || call.group != group || len(call.users) != 2 || call.users[0] != maria {
			t.Errorf("%s chamou %+v", path, call)
		}
		result, _ := body["result"].(map[string]any)
		ok, _ := result[mariaID].(map[string]any)
		failed, _ := result[joaoID].(map[string]any)
		// O participante que veio como LID sai pelo telefone conhecido.
		if ok["code"] != float64(200) || failed["code"] != float64(409) || failed["message"] != "409" {
			t.Errorf("%s result = %v", path, result)
		}
	}
	// contactIds é o nome antigo do campo; um id só também vale.
	f.wa.participants = nil
	if status, body := f.post("/groupChat/addParticipants", `{"chatId":"`+groupID+`","contactIds":"`+mariaID+`"}`); status != http.StatusOK {
		t.Fatalf("contactIds = %d %v", status, body)
	}
	if len(f.wa.participants) != 1 || len(f.wa.participants[0].users) != 1 {
		t.Errorf("contactIds com um id = %+v", f.wa.participants)
	}
	status, body := f.post("/groupChat/addParticipants", `{"chatId":"`+groupID+`"}`)
	wantError(t, status, body, http.StatusBadRequest, "participantIds is required")
	status, body = f.post("/groupChat/removeParticipants", `{"chatId":"`+groupID+`","participantIds":["`+groupID+`"]}`)
	wantError(t, status, body, http.StatusBadRequest, "invalid participant id")
}

func TestOnlyGroupsAreAccepted(t *testing.T) {
	f := newFixture(t)
	paths := []string{
		"/groupChat/getClassInfo", "/groupChat/addParticipants", "/groupChat/getInviteCode", "/groupChat/leave",
		"/groupChat/setSubject", "/groupChat/setDescription", "/groupChat/setInfoAdminsOnly", "/groupChat/setMessagesAdminsOnly",
		"/groupChat/setPicture", "/groupChat/deletePicture", "/groupChat/getGroupMembershipRequests", "/groupChat/revokeInvite",
	}
	for _, path := range paths {
		for _, id := range []string{mariaID, "", "lixo", "120363111@newsletter"} {
			status, body := f.post(path, `{"chatId":"`+id+`","participantIds":["`+mariaID+`"],"subject":"x","description":"y"}`)
			wantError(t, status, body, http.StatusInternalServerError, "The chat is not a group")
		}
	}
	if len(f.wa.left)+len(f.wa.names)+len(f.wa.participants)+len(f.wa.photos) != 0 {
		t.Errorf("conversa que não é grupo não pode chegar ao WhatsApp")
	}
	status, body := f.post("/groupChat/runMethod", `{"chatId":"`+groupID+`"}`)
	wantError(t, status, body, http.StatusNotImplemented, "not_supported_by_baileys")
}

func TestSubjectDescriptionAndSettings(t *testing.T) {
	f := newFixture(t)
	status, body := f.post("/groupChat/setSubject", `{"chatId":"`+groupID+`","subject":" Novo nome "}`)
	if status != http.StatusOK || body["result"] != true || f.wa.names[0] != "Novo nome" {
		t.Fatalf("setSubject = %d %v %v", status, body, f.wa.names)
	}
	// O nome novo já aparece na lista de conversas.
	chats, err := f.store.Chats(context.Background(), "s1", chatstore.ChatListOptions{})
	if err != nil || len(chats) != 1 || chats[0].Name != "Novo nome" {
		t.Errorf("conversa depois do setSubject = %v, %v", chats, err)
	}
	for body, want := range map[string]string{
		`{"chatId":"` + groupID + `"}`:                                              "subject is required",
		`{"chatId":"` + groupID + `","subject":"  "}`:                               "invalid subject",
		`{"chatId":"` + groupID + `","subject":"` + strings.Repeat("x", 101) + `"}`: "invalid subject",
	} {
		status, resp := f.post("/groupChat/setSubject", body)
		wantError(t, status, resp, http.StatusBadRequest, want)
	}

	status, body = f.post("/groupChat/setDescription", `{"chatId":"`+groupID+`","description":"Regras do grupo"}`)
	if status != http.StatusOK || body["result"] != true || f.wa.topics[0] != "||Regras do grupo" {
		t.Fatalf("setDescription = %d %v %v", status, body, f.wa.topics)
	}
	// Descrição vazia apaga a descrição; campo ausente é erro.
	if status, _ = f.post("/groupChat/setDescription", `{"chatId":"`+groupID+`","description":""}`); status != http.StatusOK {
		t.Errorf("descrição vazia deveria ser aceita: %d", status)
	}
	status, body = f.post("/groupChat/setDescription", `{"chatId":"`+groupID+`"}`)
	wantError(t, status, body, http.StatusBadRequest, "description is required")

	// adminsOnly: padrão true, como no Node.
	f.post("/groupChat/setInfoAdminsOnly", `{"chatId":"`+groupID+`"}`)
	f.post("/groupChat/setInfoAdminsOnly", `{"chatId":"`+groupID+`","adminsOnly":false}`)
	f.post("/groupChat/setMessagesAdminsOnly", `{"chatId":"`+groupID+`","adminsOnly":true}`)
	f.post("/groupChat/setMessagesAdminsOnly", `{"chatId":"`+groupID+`","adminsOnly":false}`)
	if fmt.Sprint(f.wa.locked) != "[true false]" || fmt.Sprint(f.wa.announce) != "[true false]" {
		t.Errorf("info só admins = %v; mensagens só admins = %v", f.wa.locked, f.wa.announce)
	}

	status, body = f.post("/groupChat/leave", `{"chatId":"`+groupID+`"}`)
	if status != http.StatusOK || body["result"] != true || len(f.wa.left) != 1 || f.wa.left[0] != group {
		t.Errorf("leave = %d %v %v", status, body, f.wa.left)
	}
}

func TestPictureIsCheckedByContent(t *testing.T) {
	f := newFixture(t)
	jpeg := append([]byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00}, make([]byte, 32)...)
	status, body := f.post("/groupChat/setPicture", `{"chatId":"`+groupID+`","pictureMimeType":"image/jpeg","pictureData":"`+base64.StdEncoding.EncodeToString(jpeg)+`"}`)
	if status != http.StatusOK || body["result"] != true || len(f.wa.photos) != 1 || len(f.wa.photos[0]) != len(jpeg) {
		t.Fatalf("setPicture = %d %v", status, body)
	}
	// Mimetype diz JPEG, mas o conteúdo é outro: recusa pelo conteúdo.
	notImage := base64.StdEncoding.EncodeToString([]byte("#!/bin/sh\necho oi\n"))
	status, body = f.post("/groupChat/setPicture", `{"chatId":"`+groupID+`","pictureMimeType":"image/jpeg","pictureData":"`+notImage+`"}`)
	wantError(t, status, body, http.StatusBadRequest, "picture must be a JPEG image")
	for _, data := range []string{"", "isto não é base64!"} {
		status, body = f.post("/groupChat/setPicture", `{"chatId":"`+groupID+`","pictureData":"`+data+`"}`)
		wantError(t, status, body, http.StatusBadRequest, "invalid pictureData")
	}
	if len(f.wa.photos) != 1 {
		t.Errorf("foto inválida não pode chegar ao WhatsApp: %d envios", len(f.wa.photos))
	}

	status, body = f.post("/groupChat/deletePicture", `{"chatId":"`+groupID+`"}`)
	if status != http.StatusOK || body["result"] != true || len(f.wa.photos) != 2 || f.wa.photos[1] != nil {
		t.Errorf("deletePicture = %d %v", status, body)
	}
}

func TestMembershipRequests(t *testing.T) {
	f := newFixture(t)
	f.sess.MapLID(mariaLID, maria)
	f.wa.pending = []types.GroupParticipantRequest{{JID: mariaLID, RequestedAt: baseTime}, {JID: joao, RequestedAt: baseTime.Add(time.Minute)}}

	status, body := f.post("/groupChat/getGroupMembershipRequests", `{"chatId":"`+groupID+`"}`)
	list, _ := body["result"].([]any)
	if status != http.StatusOK || len(list) != 2 {
		t.Fatalf("getGroupMembershipRequests = %d %v", status, body)
	}
	first, _ := list[0].(map[string]any)
	if id, _ := first["id"].(map[string]any); id["_serialized"] != mariaID || first["t"] != float64(baseTime.Unix()) {
		t.Errorf("pedido = %v", first)
	}

	// Sem requesterIds: vale para todos os pendentes.
	status, body = f.post("/groupChat/approveGroupMembershipRequests", `{"chatId":"`+groupID+`"}`)
	approved, _ := body["result"].([]any)
	if status != http.StatusOK || len(approved) != 2 || f.wa.requests[0].action != "approve" || len(f.wa.requests[0].users) != 2 {
		t.Fatalf("approve sem ids = %d %v %+v", status, body, f.wa.requests)
	}
	if one, _ := approved[0].(map[string]any); one["requesterId"] != mariaID || one["message"] != "" {
		t.Errorf("resultado da aprovação = %v", approved)
	}
	// Com requesterIds: só os informados.
	status, body = f.post("/groupChat/rejectGroupMembershipRequests", `{"chatId":"`+groupID+`","options":{"requesterIds":["`+joaoID+`"]}}`)
	if status != http.StatusOK || f.wa.requests[1].action != "reject" || len(f.wa.requests[1].users) != 1 || f.wa.requests[1].users[0] != joao {
		t.Fatalf("reject com ids = %d %v %+v", status, body, f.wa.requests)
	}
	// Nada pendente: lista vazia, sem chamada.
	f.wa.pending = nil
	status, body = f.post("/groupChat/approveGroupMembershipRequests", `{"chatId":"`+groupID+`"}`)
	if empty, ok := body["result"].([]any); status != http.StatusOK || !ok || len(empty) != 0 || len(f.wa.requests) != 2 {
		t.Errorf("sem pendentes = %d %v", status, body)
	}
}

func TestGetClassInfo(t *testing.T) {
	f := newFixture(t)
	f.sess.Groups[group] = &types.GroupInfo{JID: group, GroupName: types.GroupName{Name: "Equipe"}, Participants: []types.GroupParticipant{{JID: maria, IsAdmin: true}}}
	status, body := f.post("/groupChat/getClassInfo", `{"chatId":"`+groupID+`"}`)
	chat, _ := body["chat"].(map[string]any)
	if status != http.StatusOK || chat["name"] != "Equipe" || chat["isGroup"] != true {
		t.Fatalf("getClassInfo = %d %v", status, body)
	}
	if participants, _ := chat["participants"].([]any); len(participants) != 1 {
		t.Errorf("participantes = %v", chat["participants"])
	}
	// Grupo que não existe para esta conta.
	status, body = f.post("/groupChat/getClassInfo", `{"chatId":"120363999999999999@g.us"}`)
	wantError(t, status, body, http.StatusNotFound, "Chat not Found")
}

func TestWhatsAppErrorsBecomeStableCodes(t *testing.T) {
	f := newFixture(t)
	body := `{"chatId":"` + groupID + `","participantIds":["` + mariaID + `"],"subject":"x","description":"y"}`
	for _, tc := range []struct {
		err  error
		path string
		want string
	}{
		{whatsmeow.ErrNotInGroup, "/groupChat/setSubject", "not_in_group"},
		{whatsmeow.ErrGroupNotFound, "/groupChat/leave", "group_not_found"},
		{whatsmeow.ErrGroupInviteLinkUnauthorized, "/groupChat/getInviteCode", "group_not_authorized"},
		{whatsmeow.ErrIQForbidden, "/groupChat/addParticipants", "group_not_authorized"},
		{whatsmeow.ErrInvalidImageFormat, "/groupChat/deletePicture", "invalid_image_format"},
		{errors.New("websocket not connected: /root/sessions/x"), "/groupChat/setDescription", "group_set_description_failed"},
		{errors.New("falha qualquer"), "/groupChat/removeParticipants", "group_remove_participants_failed"},
		{errors.New("falha qualquer"), "/groupChat/revokeInvite", "group_revoke_invite_failed"},
		{errors.New("falha qualquer"), "/groupChat/getGroupMembershipRequests", "group_membership_requests_failed"},
	} {
		f.wa.err = tc.err
		status, resp := f.post(tc.path, body)
		wantError(t, status, resp, http.StatusInternalServerError, tc.want)
	}
	f.wa.err = whatsmeow.ErrInviteLinkRevoked
	status, resp := f.post("/client/acceptInvite", `{"inviteCode":"AbCdEf123456"}`)
	wantError(t, status, resp, http.StatusInternalServerError, "invite_link_revoked")
	f.wa.err = whatsmeow.ErrInviteLinkInvalid
	status, resp = f.post("/client/getInviteInfo", `{"inviteCode":"AbCdEf123456"}`)
	wantError(t, status, resp, http.StatusInternalServerError, "invite_link_invalid")
	f.wa.err = errors.New("406 not-acceptable")
	status, resp = f.post("/client/createGroup", `{"title":"Equipe","participants":["`+mariaID+`"]}`)
	wantError(t, status, resp, http.StatusInternalServerError, "group_create_failed")
}

func TestSessionWithoutClientIsNotFound(t *testing.T) {
	store, sessions := chatstoretest.New(t, nil)
	sessions.Add(chatstoretest.NewSession("s1"))
	handler := chatstoretest.Serve(RoutesFor(fakeBackend{}, store, common.Options{Log: zerolog.Nop(), BodyLimit: 1 << 20}))
	status, body := chatstoretest.Post(t, handler, "/groupChat/leave/s1", `{"chatId":"`+groupID+`"}`)
	wantError(t, status, body, http.StatusNotFound, "session_not_found")
	status, body = chatstoretest.Post(t, handler, "/client/createGroup/s1", `{"title":"Equipe","participants":["`+mariaID+`"]}`)
	wantError(t, status, body, http.StatusNotFound, "session_not_found")
}
