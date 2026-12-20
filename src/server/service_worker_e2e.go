//go:build e2e

package server

import (
	"fmt"
	"net/http"
	"os"
	"sync"
)

var previousWorkerForE2E sync.Once

func servePreviousWorkerForE2E(w http.ResponseWriter) bool {
	if os.Getenv("CAIRNBIN_E2E_PREVIOUS_WORKER") != "1" {
		return false
	}
	servePrevious := false
	previousWorkerForE2E.Do(func() { servePrevious = true })
	if !servePrevious {
		return false
	}
	w.Header().Set("Content-Type", "application/javascript")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("ETag", `"previous-build"`)
	_, _ = fmt.Fprint(w, `const CACHE_NAME = 'cairnbin-cache-root-previous-build';
self.addEventListener('install', event => event.waitUntil(
  caches.open(CACHE_NAME)
    .then(cache => cache.put('/stale', new Response('previous build')))
    .then(() => self.skipWaiting())
));
self.addEventListener('activate', event => event.waitUntil(self.clients.claim()));
self.addEventListener('fetch', event => {
  if (event.request.mode === 'navigate') event.respondWith(fetch(event.request));
});`)
	return true
}
