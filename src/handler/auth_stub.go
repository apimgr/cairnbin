package handler

import "net/http"

// AuthStubRedirect redirects any auth web route (login/register/logout/settings) to /.
func AuthStubRedirect(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		w.Header().Set("Cache-Control", "no-store")
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/", http.StatusFound)
}
