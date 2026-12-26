package doctor

import "net/http"

type hangHandler struct{}

func (hangHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	<-r.Context().Done()
}

// statusHandler answers every call to /policy with the real thing and everything else with this status and body.
func statusHandler(code int, body string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/policy" {
			w.Header().Set("x-foxsync-policy-sig", "")
			_, _ = w.Write([]byte("{}"))
			return
		}
		w.Header().Set("content-type", "application/json")
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	})
}
