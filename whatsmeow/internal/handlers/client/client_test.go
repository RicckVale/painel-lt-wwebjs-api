package client

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"go.mau.fi/whatsmeow/appstate"
	wastore "go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"

	"floume/wwebjs-whatsmeow/internal/handlers/common"
	"floume/wwebjs-whatsmeow/internal/httpapi"
)

type fakeWA struct {
	err      error
	statuses []string
	presence []types.Presence
	patches  []appstate.PatchInfo
	photos   [][]byte
	targets  []types.JID
}

func (f *fakeWA) SetStatusMessage(_ context.Context, status types.SetStatusInput) error {
	f.statuses = append(f.statuses, *status.Text)
	return f.err
}

func (f *fakeWA) SendPresence(_ context.Context, state types.Presence) error {
	f.presence = append(f.presence, state)
	return f.err
}

func (f *fakeWA) SendAppState(_ context.Context, patch appstate.PatchInfo) error {
	f.patches = append(f.patches, patch)
	return f.err
}

func (f *fakeWA) SetGroupPhoto(_ context.Context, target types.JID, avatar []byte) (string, error) {
	f.targets = append(f.targets, target)
	f.photos = append(f.photos, avatar)
	return "1", f.err
}

type fakeBackend struct {
	wa      *fakeWA
	account *Account
	state   string
}

func (b fakeBackend) WA(string) (WA, bool) {
	if b.wa == nil {
		return nil, false
	}
	return b.wa, true
}

func (b fakeBackend) Account(string) (Account, bool) {
	if b.account == nil {
		return Account{}, false
	}
	return *b.account, true
}

func (b fakeBackend) State(string) (string, bool) { return b.state, b.state != "" }

func serve(t *testing.T, backend Backend, method, path, body string) (int, string) {
	t.Helper()
	mux := http.NewServeMux()
	for _, route := range RoutesFor(backend, common.Options{Log: zerolog.Nop(), BodyLimit: 1 << 20}) {
		mux.Handle(route.Method+" "+route.Path, route.Handler)
	}
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	raw, _ := io.ReadAll(rec.Result().Body)
	return rec.Code, strings.TrimSpace(string(raw))
}

func TestClassInfoHasWhatTheCRMReads(t *testing.T) {
	account := &Account{
		PushName: "Loja",
		Platform: "android",
		ID:       types.NewJID("5511999990000", types.DefaultUserServer),
		LID:      types.NewJID("123456789", types.HiddenUserServer),
	}
	status, body := serve(t, fakeBackend{account: account}, http.MethodGet, "/client/getClassInfo/s1", "")
	want := `{"success":true,"sessionInfo":{"pushname":"Loja",` +
		`"wid":{"server":"c.us","user":"5511999990000","_serialized":"5511999990000@c.us"},` +
		`"me":{"server":"c.us","user":"5511999990000","_serialized":"5511999990000@c.us"},` +
		`"lid":{"server":"lid","user":"123456789","_serialized":"123456789@lid"},` +
		`"platform":"android","engine":"whatsmeow"}}`
	if status != 200 || body != want {
		t.Fatalf("getClassInfo = %d %s", status, body)
	}
	if status, body := serve(t, fakeBackend{}, http.MethodGet, "/client/getClassInfo/s1", ""); status != 404 || !strings.Contains(body, "session_not_found") {
		t.Errorf("sem sessão = %d %s", status, body)
	}
}

func TestStateAndVersion(t *testing.T) {
	status, body := serve(t, fakeBackend{state: "OPENING"}, http.MethodGet, "/client/getState/s1", "")
	if status != 200 || body != `{"success":true,"state":"OPENING"}` {
		t.Errorf("getState = %d %s", status, body)
	}
	if status, _ := serve(t, fakeBackend{}, http.MethodGet, "/client/getState/s1", ""); status != 404 {
		t.Errorf("getState sem sessão = %d", status)
	}
	status, body = serve(t, fakeBackend{wa: &fakeWA{}}, http.MethodGet, "/client/getWWebVersion/s1", "")
	if status != 200 || body != `{"success":true,"result":"`+wastore.GetWAVersion().String()+`"}` {
		t.Errorf("getWWebVersion = %d %s", status, body)
	}
}

func TestSetStatusAndPresence(t *testing.T) {
	wa := &fakeWA{}
	backend := fakeBackend{wa: wa}
	if status, body := serve(t, backend, http.MethodPost, "/client/setStatus/s1", `{"status":"Atendendo"}`); status != 200 || body != `{"success":true}` {
		t.Fatalf("setStatus = %d %s", status, body)
	}
	if len(wa.statuses) != 1 || wa.statuses[0] != "Atendendo" {
		t.Errorf("recado enviado: %v", wa.statuses)
	}
	serve(t, backend, http.MethodPost, "/client/sendPresenceAvailable/s1", "")
	serve(t, backend, http.MethodPost, "/client/sendPresenceUnavailable/s1", "")
	if len(wa.presence) != 2 || wa.presence[0] != types.PresenceAvailable || wa.presence[1] != types.PresenceUnavailable {
		t.Errorf("presenças: %v", wa.presence)
	}
	wa.err = errors.New("boom")
	if status, body := serve(t, backend, http.MethodPost, "/client/setStatus/s1", `{"status":"x"}`); status != 500 || body != `{"success":false,"error":"set_status_failed"}` {
		t.Errorf("falha não vaza o erro interno: %d %s", status, body)
	}
}

func TestDisplayName(t *testing.T) {
	wa := &fakeWA{}
	if status, _ := serve(t, fakeBackend{wa: wa}, http.MethodPost, "/client/setDisplayName/s1", `{"displayName":"  "}`); status != 400 {
		t.Errorf("nome vazio = %d", status)
	}
	status, body := serve(t, fakeBackend{wa: wa}, http.MethodPost, "/client/setDisplayName/s1", `{"displayName":"Loja Centro"}`)
	if status != 200 || body != `{"success":true,"result":true}` || len(wa.patches) != 1 {
		t.Fatalf("setDisplayName = %d %s (%d patches)", status, body, len(wa.patches))
	}
	if wa.patches[0].Type != appstate.BuildSettingPushName("x").Type {
		t.Errorf("patch errado: %v", wa.patches[0].Type)
	}
}

func TestProfilePicture(t *testing.T) {
	wa := &fakeWA{}
	backend := fakeBackend{wa: wa}
	png := base64.StdEncoding.EncodeToString([]byte("\x89PNG\r\n\x1a\n0000"))
	if status, _ := serve(t, backend, http.MethodPost, "/client/setProfilePicture/s1", `{"pictureMimetype":"image/png","pictureData":"`+png+`"}`); status != 400 {
		t.Errorf("PNG deve ser recusado com 400: %d", status)
	}
	jpeg := base64.StdEncoding.EncodeToString([]byte("\xff\xd8\xff\xe0\x00\x10JFIF\x00"))
	status, body := serve(t, backend, http.MethodPost, "/client/setProfilePicture/s1", `{"pictureMimetype":"image/jpeg","pictureData":"`+jpeg+`"}`)
	if status != 200 || body != `{"success":true,"result":true}` {
		t.Fatalf("setProfilePicture = %d %s", status, body)
	}
	if status, _ := serve(t, backend, http.MethodDelete, "/client/deleteProfilePicture/s1", ""); status != 200 {
		t.Fatalf("deleteProfilePicture = %d", status)
	}
	if len(wa.targets) != 2 || !wa.targets[0].IsEmpty() || !wa.targets[1].IsEmpty() || wa.photos[1] != nil {
		t.Errorf("foto da conta vai sem target e a remoção sem bytes: %v %v", wa.targets, wa.photos)
	}
}

func TestUnsupportedRoutesAnswer501(t *testing.T) {
	for _, path := range []string{"setAutoDownloadAudio", "setAutoDownloadDocuments", "setAutoDownloadPhotos", "setAutoDownloadVideos", "setBackgroundSync", "openChatWindow", "openChatWindowAt", "resetState", "runMethod"} {
		status, body := serve(t, fakeBackend{wa: &fakeWA{}}, http.MethodPost, "/client/"+path+"/s1", `{}`)
		if status != 501 || !strings.Contains(body, httpapi.NotSupportedMessage) {
			t.Errorf("%s = %d %s", path, status, body)
		}
	}
}

func TestRouteChecks(t *testing.T) {
	for _, route := range RoutesFor(fakeBackend{}, common.Options{}) {
		want := httpapi.SessionConnected
		if route.Path == "/client/getState/{sessionId}" {
			want = httpapi.SessionName
		}
		if route.Session != want || route.Public {
			t.Errorf("%s %s: checagem de sessão %v, público %v", route.Method, route.Path, route.Session, route.Public)
		}
	}
}
