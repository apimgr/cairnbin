package httputil

import (
	"context"
	"net/http"
)

type headRequestContextKey struct{}

func WithHeadRequest(ctx context.Context) context.Context {
	return context.WithValue(ctx, headRequestContextKey{}, true)
}

func IsHeadRequest(r *http.Request) bool {
	isHead, _ := r.Context().Value(headRequestContextKey{}).(bool)
	return isHead
}
