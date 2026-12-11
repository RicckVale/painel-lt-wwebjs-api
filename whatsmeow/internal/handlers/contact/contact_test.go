package contact

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
	waEvents "go.mau.fi/whatsmeow/types/events"

	"floume/wwebjs-whatsmeow/internal/chatstore"
	"floume/wwebjs-whatsmeow/internal/chatstore/chatstoretest"
	"floume/wwebjs-whatsmeow/internal/handlers/common"
)

var (
	baseTime = time.Unix(1765450000, 0)
	maria    = types.NewJID("5511999990000", types.DefaultUserServer)
	mariaLID = types.NewJID("123456789012345", types.HiddenUserServer)
	group    = types.NewJID("120363000000000001", types.GroupServer)
)

const mariaID = "5511999990000@c.us"

type blockCall struct {
	jid    types.JID
	action waEvents.BlocklistChangeAction
}

// fakeWA responde como o WhatsApp responderia.
type fakeWA struct {
	registered  map[string]types.JID // "+5511..." → JID registrado
	lookups     []string
	about       map[types.JID]string
	pictures    map[types.JID]string
	pictureErr  error
	pictureJIDs []types.JID
	blocklist   []types.BlocklistItem
	blocks      []blockCall
	err         error
}

func (f *fakeWA) IsOnWhatsApp(_ context.Context, phones []string) ([]types.IsOnWhatsAppResponse, error) {
	if f.err != nil {
		return nil, f.err
	}
	f.lookups = append(f.lookups, phones...)
	out := make([]types.IsOnWhatsAppResponse, 0, len(phones))
	for _, phone := range phones {
		registered, ok := f.registered[phone]
		out = append(out, types.IsOnWhatsAppResponse{Query: phone, JID: registered, IsIn: ok})
	}
	return out, nil
}

func (f *fakeWA) GetUserInfo(_ context.Context, jids []types.JID) (map[types.JID]types.UserInfo, error) {
	if f.err != nil {
		return nil, f.err
	}
	out := map[types.JID]types.UserInfo{}
	for _, j := range jids {
		out[j] = types.UserInfo{Status: f.about[j]}
	}
	return out, nil
}

func (f *fakeWA) GetProfilePictureInfo(_ context.Context, j types.JID, _ *whatsmeow.GetProfilePictureParams) (*types.ProfilePictureInfo, error) {
	f.pictureJIDs = append(f.pictureJIDs, j)
	if f.pictureErr != nil {
		return nil, f.pictureErr
	}
	url, ok := f.pictures[j]
	if !ok {
		return nil, whatsmeow.ErrProfilePictureNotSet
	}
	return &types.ProfilePictureInfo{URL: url, ID: "1"}, nil
}

func (f *fakeWA) GetBlocklist(context.Context, string) (*types.Blocklist, error) {
	if f.err != nil {
		return nil, f.err
	}
	return &types.Blocklist{Items: f.blocklist}, nil
}

func (f *fakeWA) UpdateBlocklist(_ context.Context, j types.JID, action waEvents.BlocklistChangeAction, _ string) (*types.Blocklist, error) {
	if f.err != nil {
		return nil, f.err
	}
	f.blocks = append(f.blocks, blockCall{jid: j, action: action})
	return &types.Blocklist{}, nil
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
	f := &fixture{t: t, store: store, now: baseTime, wa: &fakeWA{
		registered: map[string]types.JID{}, about: map[types.JID]string{}, pictures: map[types.JID]string{},
	}}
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

func TestGetContactsAndContactByID(t *testing.T) {
	f := newFixture(t)
	f.sess.MapLID(mariaLID, maria)
	f.sess.ContactsMap[maria] = types.ContactInfo{Found: true, FullName: "Maria Souza"}
	f.sess.ContactsMap[mariaLID] = types.ContactInfo{Found: true, PushName: "Mari"}

	status, body := chatstoretest.Do(t, f.handler, http.MethodGet, "/client/getContacts/s1", "")
	contacts, _ := body["contacts"].([]any)
	if status != http.StatusOK || body["success"] != true || len(contacts) != 1 {
		t.Fatalf("getContacts = %d %v", status, body)
	}
	first, _ := contacts[0].(map[string]any)
	if first["name"] != "Maria Souza" || first["pushname"] != "Mari" || first["number"] != "5511999990000" ||
		first["isMyContact"] != true || first["isGroup"] != false || first["lid"] != "123456789012345@lid" {
		t.Errorf("contato = %v", first)
	}

	for _, path := range []string{"/client/getContactById", "/contact/getClassInfo"} {
		status, body = f.post(path, `{"contactId":"123456789012345@lid"}`)
		contact, _ := body["contact"].(map[string]any)
		id, _ := contact["id"].(map[string]any)
		if status != http.StatusOK || id["_serialized"] != mariaID || contact["name"] != "Maria Souza" {
			t.Errorf("%s pelo LID = %d %v", path, status, body)
		}
	}
	// Sem contato nenhum a lista sai vazia, nunca null.
	empty := newFixture(t)
	_, body = chatstoretest.Do(t, empty.handler, http.MethodGet, "/client/getContacts/s1", "")
	if list, ok := body["contacts"].([]any); !ok || len(list) != 0 {
		t.Errorf("lista vazia deveria ser []: %v", body["contacts"])
	}
}

func TestInvalidContactIsRejected(t *testing.T) {
	f := newFixture(t)
	for _, path := range []string{"/contact/getClassInfo", "/contact/block", "/contact/getAbout", "/contact/getProfilePicUrl", "/client/getContactById"} {
		for _, id := range []string{"", "isto não é contato", "120363111@newsletter", "status@broadcast"} {
			status, body := f.post(path, `{"contactId":"`+id+`"}`)
			wantError(t, status, body, http.StatusInternalServerError, "Contact not found")
		}
	}
	status, body := f.post("/contact/block", `[`)
	wantError(t, status, body, http.StatusBadRequest, "invalid request body")
	if len(f.wa.blocks) != 0 || len(f.wa.pictureJIDs) != 0 {
		t.Errorf("contato inválido não pode chegar ao WhatsApp: %+v %+v", f.wa.blocks, f.wa.pictureJIDs)
	}
}

func TestProfilePicURL(t *testing.T) {
	f := newFixture(t)
	f.sess.MapLID(mariaLID, maria)
	f.wa.pictures[maria] = "https://pps.whatsapp.net/maria.jpg"
	f.wa.pictures[group] = "https://pps.whatsapp.net/grupo.jpg"

	// Pelo LID, a consulta vai para o telefone conhecido.
	status, body := f.post("/client/getProfilePicUrl", `{"contactId":"123456789012345@lid"}`)
	if status != http.StatusOK || body["result"] != "https://pps.whatsapp.net/maria.jpg" || f.wa.pictureJIDs[0] != maria {
		t.Fatalf("getProfilePicUrl = %d %v (consultou %v)", status, body, f.wa.pictureJIDs)
	}
	// O CRM pede a foto do grupo pela mesma rota.
	status, body = f.post("/contact/getProfilePicUrl", `{"contactId":"120363000000000001@g.us"}`)
	if status != http.StatusOK || body["result"] != "https://pps.whatsapp.net/grupo.jpg" {
		t.Fatalf("foto do grupo = %d %v", status, body)
	}
	// Sem foto, foto oculta ou falha da consulta: result null, sem erro.
	for _, picErr := range []error{nil, whatsmeow.ErrProfilePictureUnauthorized, errors.New("timeout")} {
		f.wa.pictureErr = picErr
		status, body = f.post("/client/getProfilePicUrl", `{"contactId":"5511000000000"}`)
		result, has := body["result"]
		if status != http.StatusOK || body["success"] != true || !has || result != nil {
			t.Errorf("sem foto (%v) = %d %v", picErr, status, body)
		}
	}
}

func TestAboutFormattedNumberAndChat(t *testing.T) {
	f := newFixture(t)
	f.wa.about[maria] = "Disponível"
	status, body := f.post("/contact/getAbout", `{"contactId":"`+mariaID+`"}`)
	if status != http.StatusOK || body["result"] != "Disponível" {
		t.Fatalf("getAbout = %d %v", status, body)
	}
	status, body = f.post("/contact/getAbout", `{"contactId":"5511000000000@c.us"}`)
	if result, has := body["result"]; status != http.StatusOK || !has || result != nil {
		t.Errorf("sem recado deveria ser null: %d %v", status, body)
	}

	status, body = f.post("/contact/getFormattedNumber", `{"contactId":"`+mariaID+`"}`)
	if status != http.StatusOK || body["result"] != "+5511999990000" {
		t.Errorf("getFormattedNumber = %d %v", status, body)
	}
	status, body = f.post("/contact/getFormattedNumber", `{"contactId":"999000111222333@lid"}`)
	if result, has := body["result"]; status != http.StatusOK || !has || result != nil {
		t.Errorf("LID sem telefone não tem número: %d %v", status, body)
	}

	status, body = f.post("/contact/getChat", `{"contactId":"`+mariaID+`"}`)
	chat, _ := body["result"].(map[string]any)
	if id, _ := chat["id"].(map[string]any); status != http.StatusOK || id["_serialized"] != mariaID {
		t.Errorf("getChat = %d %v", status, body)
	}
	status, body = f.post("/contact/getChat", `{"contactId":"5511888880000@c.us"}`)
	if result, has := body["result"]; status != http.StatusOK || !has || result != nil {
		t.Errorf("a própria conta não tem conversa: %d %v", status, body)
	}
}

func TestBlockAndUnblock(t *testing.T) {
	f := newFixture(t)
	f.sess.MapLID(mariaLID, maria)
	status, body := f.post("/contact/block", `{"contactId":"123456789012345@lid"}`)
	if status != http.StatusOK || body["result"] != true {
		t.Fatalf("block = %d %v", status, body)
	}
	status, body = f.post("/contact/unblock", `{"contactId":"`+mariaID+`"}`)
	if status != http.StatusOK || body["result"] != true {
		t.Fatalf("unblock = %d %v", status, body)
	}
	want := []blockCall{{maria, waEvents.BlocklistChangeActionBlock}, {maria, waEvents.BlocklistChangeActionUnblock}}
	if len(f.wa.blocks) != 2 || f.wa.blocks[0] != want[0] || f.wa.blocks[1] != want[1] {
		t.Errorf("chamadas de bloqueio = %+v", f.wa.blocks)
	}
}

func TestBlockedContacts(t *testing.T) {
	f := newFixture(t)
	f.sess.ContactsMap[maria] = types.ContactInfo{Found: true, FullName: "Maria Souza"}
	onlyLID := types.NewJID("999000111222333", types.HiddenUserServer)
	f.wa.blocklist = []types.BlocklistItem{{PN: maria, LID: mariaLID}, {LID: onlyLID}, {}}

	status, body := f.post("/client/getBlockedContacts", "")
	blocked, _ := body["blockedContacts"].([]any)
	if status != http.StatusOK || len(blocked) != 2 {
		t.Fatalf("getBlockedContacts = %d %v", status, body)
	}
	first, _ := blocked[0].(map[string]any)
	id, _ := first["id"].(map[string]any)
	if id["_serialized"] != mariaID || first["isBlocked"] != true || first["name"] != "Maria Souza" || first["lid"] != "123456789012345@lid" {
		t.Errorf("bloqueado com telefone = %v", first)
	}
	second, _ := blocked[1].(map[string]any)
	if id, _ := second["id"].(map[string]any); id["_serialized"] != "999000111222333@lid" || second["isBlocked"] != true {
		t.Errorf("bloqueado só com LID = %v", second)
	}
	f.wa.blocklist = nil
	_, body = f.post("/client/getBlockedContacts", "")
	if list, ok := body["blockedContacts"].([]any); !ok || len(list) != 0 {
		t.Errorf("lista vazia deveria ser []: %v", body)
	}
}

func TestNumberIDAndIsRegisteredUser(t *testing.T) {
	f := newFixture(t)
	// O WhatsApp devolve o id canônico, que pode diferir do digitado (nono dígito).
	f.wa.registered["+5511999990000"] = types.NewJID("551199990000", types.DefaultUserServer)

	status, body := f.post("/client/getNumberId", `{"number":"+55 (11) 99999-0000"}`)
	result, _ := body["result"].(map[string]any)
	if status != http.StatusOK || result["_serialized"] != "551199990000@c.us" || result["user"] != "551199990000" || result["server"] != "c.us" {
		t.Fatalf("getNumberId = %d %v", status, body)
	}
	// Mesmo número de novo (em outro formato): responde do cache, sem consultar.
	status, body = f.post("/client/isRegisteredUser", `{"number":5511999990000}`)
	if status != http.StatusOK || body["result"] != true || len(f.wa.lookups) != 1 {
		t.Fatalf("isRegisteredUser com cache = %d %v (consultas: %v)", status, body, f.wa.lookups)
	}

	status, body = f.post("/client/getNumberId", `{"number":"5511000000000@c.us"}`)
	if value, has := body["result"]; status != http.StatusOK || !has || value != nil {
		t.Errorf("número sem WhatsApp deveria ser null: %d %v", status, body)
	}
	status, body = f.post("/client/isRegisteredUser", `{"number":"5511000000000"}`)
	if status != http.StatusOK || body["result"] != false || len(f.wa.lookups) != 2 {
		t.Errorf("número sem WhatsApp = %d %v (consultas: %v)", status, body, f.wa.lookups)
	}
	// O "não existe" vale só 1 minuto: o número pode ter sido cadastrado.
	f.now = baseTime.Add(2 * time.Minute)
	f.wa.registered["+5511000000000"] = types.NewJID("5511000000000", types.DefaultUserServer)
	status, body = f.post("/client/isRegisteredUser", `{"number":"5511000000000"}`)
	if status != http.StatusOK || body["result"] != true {
		t.Errorf("depois de vencer o cache negativo = %d %v", status, body)
	}

	// Sem dígitos não há consulta.
	before := len(f.wa.lookups)
	status, body = f.post("/client/isRegisteredUser", `{"number":"sem número"}`)
	if status != http.StatusOK || body["result"] != false || len(f.wa.lookups) != before {
		t.Errorf("entrada sem dígitos = %d %v", status, body)
	}
}

func TestNumberIDResolvesKnownLIDWithoutQuery(t *testing.T) {
	f := newFixture(t)
	f.sess.MapLID(mariaLID, maria)
	status, body := f.post("/client/getNumberId", `{"number":"123456789012345@lid"}`)
	result, _ := body["result"].(map[string]any)
	if status != http.StatusOK || result["_serialized"] != mariaID || len(f.wa.lookups) != 0 {
		t.Fatalf("LID mapeado deveria devolver o telefone sem consulta: %d %v %v", status, body, f.wa.lookups)
	}
}

func TestContactLidAndPhone(t *testing.T) {
	f := newFixture(t)
	f.sess.MapLID(mariaLID, maria)
	status, body := f.post("/client/getContactLidAndPhone", `{"userIds":["123456789012345@lid","5511000000000@c.us"]}`)
	data, _ := body["data"].([]any)
	if status != http.StatusOK || len(data) != 2 {
		t.Fatalf("getContactLidAndPhone = %d %v", status, body)
	}
	first, _ := data[0].(map[string]any)
	second, _ := data[1].(map[string]any)
	if first["lid"] != "123456789012345@lid" || first["pn"] != mariaID || second["lid"] != nil || second["pn"] != "5511000000000@c.us" {
		t.Errorf("pares = %v", data)
	}
	// Um id só, fora de lista, também vale.
	status, body = f.post("/client/getContactLidAndPhone", `{"userIds":"`+mariaID+`"}`)
	if data, _ = body["data"].([]any); status != http.StatusOK || len(data) != 1 {
		t.Errorf("id único = %d %v", status, body)
	}
	many := `["` + strings.Repeat(`5511000000000@c.us","`, maxLidLookups) + `5511000000000@c.us"]`
	status, body = f.post("/client/getContactLidAndPhone", `{"userIds":`+many+`}`)
	wantError(t, status, body, http.StatusBadRequest, "too many userIds")
}

func TestWhatsAppFailureReturnsShortCode(t *testing.T) {
	f := newFixture(t)
	f.wa.err = errors.New("websocket not connected: detalhe interno")
	cases := map[string][2]string{
		"/contact/block":             {`{"contactId":"` + mariaID + `"}`, "contact_block_failed"},
		"/contact/unblock":           {`{"contactId":"` + mariaID + `"}`, "contact_unblock_failed"},
		"/contact/getAbout":          {`{"contactId":"` + mariaID + `"}`, "contact_about_failed"},
		"/client/getBlockedContacts": {``, "blocklist_fetch_failed"},
		"/client/getNumberId":        {`{"number":"5511999990000"}`, "number_lookup_failed"},
		"/client/isRegisteredUser":   {`{"number":"5511999990001"}`, "number_lookup_failed"},
	}
	for path, tc := range cases {
		status, body := f.post(path, tc[0])
		wantError(t, status, body, http.StatusInternalServerError, tc[1])
	}
}

func TestRoutesWithoutWhatsmeowEquivalentAreNotSupported(t *testing.T) {
	f := newFixture(t)
	for _, path := range []string{
		"/client/getCommonGroups", "/client/getContactDeviceCount", "/client/getCountryCode", "/client/getFormattedNumber",
		"/contact/getCountryCode", "/contact/getCommonGroups",
	} {
		status, body := f.post(path, `{"contactId":"`+mariaID+`"}`)
		wantError(t, status, body, http.StatusNotImplemented, "not_supported_by_baileys")
	}
}

func TestSessionWithoutClientIsNotFound(t *testing.T) {
	store, sessions := chatstoretest.New(t, nil)
	sessions.Add(chatstoretest.NewSession("s1"))
	handler := chatstoretest.Serve(RoutesFor(fakeBackend{}, store, common.Options{Log: zerolog.Nop(), BodyLimit: 1 << 20}))
	status, body := chatstoretest.Post(t, handler, "/contact/block/s1", `{"contactId":"`+mariaID+`"}`)
	wantError(t, status, body, http.StatusNotFound, "session_not_found")
	status, body = chatstoretest.Do(t, handler, http.MethodGet, "/client/getContacts/outra", "")
	wantError(t, status, body, http.StatusNotFound, "session_not_found")
}
