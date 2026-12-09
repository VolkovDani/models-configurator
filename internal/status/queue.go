package status

import (
	"cmp"
	_ "embed"
	"net/http"
	"strings"
)

//go:embed queue.html
var queueHTML string
var queuePage = newPanelTemplate("queue", queueHTML, nil)

//go:embed queue.js
var queueScript string

type queueView struct {
	locale
	PanelRoot string
	Labels    map[string]string
}

func RegisterQueue(mux *http.ServeMux, panelRoot string) {
	mux.HandleFunc("GET /queue.js", themeAsset("text/javascript; charset=utf-8", queueScript))
	mux.HandleFunc("GET /queue", func(w http.ResponseWriter, r *http.Request) {
		words := localize(r)
		labels := make(map[string]string)
		for key, label := range words.Words {
			if code, ok := strings.CutPrefix(key, "category_"); ok {
				labels[code] = label
			}
		}
		for _, key := range []string{"chat", "chat_token_count", "decision", "embeddings", "bge_encode", "running", "waiting"} {
			labels[key] = words.Label(key)
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Language", words.Lang)
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'self' 'unsafe-inline'; script-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		w.Header().Set("Referrer-Policy", "same-origin")
		queuePage.Execute(w, queueView{locale: words, PanelRoot: cmp.Or(panelRoot, "./"), Labels: labels})
	})
}
