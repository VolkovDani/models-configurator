package main

import (
	"errors"
	"net"
	"net/http"
	"regexp"
	"strings"
)

var hostnamePattern = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?)*$`)

func parseAllowedHosts(value string) (map[string]struct{}, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, nil
	}
	hosts := make(map[string]struct{})
	for _, entry := range strings.Split(value, ",") {
		host := strings.TrimSpace(entry)
		if len(host) > 253 || !hostnamePattern.MatchString(host) {
			return nil, errors.New("MODELS_ALLOWED_HOSTS must contain comma-separated exact hostnames without schemes, ports, paths, or wildcards")
		}
		hosts[strings.ToLower(host)] = struct{}{}
	}
	return hosts, nil
}

// Host checks also apply to API routes because they can trigger provider calls.
func localAccess(next http.Handler, allowedHosts map[string]struct{}) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if name, _, err := net.SplitHostPort(host); err == nil {
			host = name
		}
		ip := net.ParseIP(strings.Trim(host, "[]"))
		trusted := strings.EqualFold(host, "localhost") || strings.EqualFold(host, "models-configurator") || ip.IsLoopback()
		_, configured := allowedHosts[strings.ToLower(host)]
		origins := r.Header.Values("Origin")
		origin := r.Header.Get("Origin")
		originMatches := origin == "" || strings.EqualFold(origin, "http://"+r.Host) ||
			(configured && strings.EqualFold(origin, "https://"+r.Host))
		site := r.Header.Get("Sec-Fetch-Site")
		var reason, message string
		switch {
		case !trusted && !configured:
			reason, message = "untrusted_host", "Host must be localhost, models-configurator, a loopback address, or a configured hostname"
		case len(origins) > 1:
			reason, message = "duplicate_origin", "at most one Origin header is allowed"
		case !originMatches:
			reason, message = "origin_mismatch", "Origin must match Host, including any port, and HTTPS requires a configured hostname"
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
