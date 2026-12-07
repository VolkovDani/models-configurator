package main

import (
	"net"
	"net/http"
	"strings"
)

// Host checks also apply to API routes because they can trigger provider calls.
func localAccess(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if name, _, err := net.SplitHostPort(host); err == nil {
			host = name
		}
		ip := net.ParseIP(strings.Trim(host, "[]"))
		trusted := strings.EqualFold(host, "localhost") || strings.EqualFold(host, "models-configurator") || ip.IsLoopback()
		origins := r.Header.Values("Origin")
		origin := r.Header.Get("Origin")
		site := r.Header.Get("Sec-Fetch-Site")
		var reason, message string
		switch {
		case !trusted:
			reason, message = "untrusted_host", "Host must be localhost, models-configurator, or a loopback address"
		case len(origins) > 1:
			reason, message = "duplicate_origin", "at most one Origin header is allowed"
		case origin != "" && !strings.EqualFold(origin, "http://"+r.Host):
			reason, message = "origin_mismatch", "Origin must match http://<Host>, including any port"
		case site != "" && site != "same-origin" && site != "none":
			reason, message = "invalid_fetch_site", "Sec-Fetch-Site must be same-origin or none when present"
		}
		if reason != "" {
			if logged, ok := w.(*requestLogWriter); ok {
				logged.reason = reason
			}
			http.Error(w, "Forbidden: "+message, http.StatusForbidden)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}
