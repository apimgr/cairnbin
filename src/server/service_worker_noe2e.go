//go:build !e2e

package server

import "net/http"

func servePreviousWorkerForE2E(http.ResponseWriter, *http.Request) bool {
	return false
}
