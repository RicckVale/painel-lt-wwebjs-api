package messages

import (
	"net/http"

	"floume/wwebjs-whatsmeow/internal/httpapi"
)

// Rotas de /message que respondem 501 not_supported_by_baileys, texto que o api/ já trata.
// getInfo, getOrder, getPayment, getReactions e getPollVotes já eram 501 no Node; runMethod não é
// reproduzido (sem allowlist, decisão do contrato); getMentions depende do armazenamento de contatos.
var notSupportedPaths = []string{
	"/message/getInfo/{sessionId}",
	"/message/getOrder/{sessionId}",
	"/message/getPayment/{sessionId}",
	"/message/getReactions/{sessionId}",
	"/message/getPollVotes/{sessionId}",
	"/message/getMentions/{sessionId}",
	"/message/runMethod/{sessionId}",
}

func notSupportedRoutes() []httpapi.Route {
	routes := make([]httpapi.Route, 0, len(notSupportedPaths))
	for _, path := range notSupportedPaths {
		routes = append(routes, post(path, func(w http.ResponseWriter, _ *http.Request) {
			httpapi.SendNotSupported(w)
		}))
	}
	return routes
}
