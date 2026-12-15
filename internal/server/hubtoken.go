package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"

	"github.com/kubescape/go-logger"
	"github.com/kubescape/go-logger/helpers"
	"github.com/kubescape/multi-cluster-hub/internal/hub"
)

// HubToken is the one credential of the UI, the API and /metrics. The first
// visitor sets it, and the hub keeps only a hash of it.
type HubToken interface {
	IsSet(ctx context.Context) (bool, error)
	// Verify returns hub.ErrUnauthorized unless token is the hub token.
	Verify(ctx context.Context, token string) error
	// SetFirst gives a hub without a token its token, or returns hub.ErrAlreadyExists.
	SetFirst(ctx context.Context, token string) error
	// Replace puts a new token in place of the current one.
	Replace(ctx context.Context, token string) error
}

const (
	maxTokenBody = 4 << 10
	// People type the token, so it must be long enough to resist guessing.
	minHubTokenLength = 16
	maxHubTokenLength = 128
)

// hubTokenFormat is what a bearer token may hold (RFC 6750), so that every
// token the hub takes can travel in a header.
var hubTokenFormat = regexp.MustCompile(`^[A-Za-z0-9._~+/-]+=*$`)

// bearerToken returns the token of the request, or "".
func bearerToken(r *http.Request) string {
	scheme, token, found := strings.Cut(r.Header.Get("Authorization"), " ")
	if !found || !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return strings.TrimSpace(token)
}

// hasHubToken reports whether the request carries the hub token. When it does
// not, it answers the request itself. A hub without a token refuses every request.
func hasHubToken(w http.ResponseWriter, r *http.Request, tokens HubToken) bool {
	err := hub.ErrUnauthorized
	if token := bearerToken(r); token != "" && tokens != nil {
		err = tokens.Verify(r.Context(), token)
	}
	if err == nil {
		return true
	}
	if errors.Is(err, hub.ErrUnauthorized) {
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeError(w, http.StatusUnauthorized, "the hub token is missing or wrong")
		return false
	}
	logger.L().Error("cannot check the hub token", helpers.Error(err))
	writeError(w, http.StatusInternalServerError, "cannot check the hub token")
	return false
}

// requireHubToken serves only the requests that carry the hub token.
func requireHubToken(tokens HubToken, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hasHubToken(w, r, tokens) {
			next.ServeHTTP(w, r)
		}
	})
}

// getHubTokenStatus tells the UI whether to ask for the token or to set it.
func getHubTokenStatus(tokens HubToken) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		set, err := tokens.IsSet(r.Context())
		if err != nil {
			logger.L().Error("cannot read the hub token", helpers.Error(err))
			writeError(w, http.StatusInternalServerError, "cannot read the hub token")
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"set": set})
	}
}

// setHubToken takes the first token from anyone. After that, only a request
// with the current token may change it.
func setHubToken(tokens HubToken) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Token string `json:"token"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxTokenBody))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&request); err != nil {
			writeError(w, http.StatusBadRequest, "the body is not a valid token object")
			return
		}
		if len(request.Token) < minHubTokenLength || len(request.Token) > maxHubTokenLength || !hubTokenFormat.MatchString(request.Token) {
			writeError(w, http.StatusBadRequest, "token: use 16 to 128 letters, digits and the characters - . _ ~ + /")
			return
		}

		err := tokens.SetFirst(r.Context(), request.Token)
		if errors.Is(err, hub.ErrAlreadyExists) {
			if !hasHubToken(w, r, tokens) {
				return
			}
			err = tokens.Replace(r.Context(), request.Token)
		}
		if err != nil {
			logger.L().Error("cannot store the hub token", helpers.Error(err))
			writeError(w, http.StatusInternalServerError, "cannot store the hub token")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}
