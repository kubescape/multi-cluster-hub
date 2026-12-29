package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/kubescape/go-logger"
	"github.com/kubescape/go-logger/helpers"
	"github.com/kubescape/multi-cluster-hub/internal/hub"
)

// HubToken is the one credential of the UI, the API and /metrics. The first
// visitor or the secret config sets it, and the hub keeps only a hash of it.
// A token may carry a mark: it must be changed before the hub serves data.
type HubToken interface {
	Status(ctx context.Context) (set, mustChange bool, err error)
	// Verify returns hub.ErrUnauthorized unless token is the hub token.
	Verify(ctx context.Context, token string) (mustChange bool, err error)
	// SetFirst gives a hub without a token its token, or returns hub.ErrAlreadyExists.
	SetFirst(ctx context.Context, token string, mustChange bool) error
	// Replace puts a new token in place of the current one.
	Replace(ctx context.Context, token string, mustChange bool) error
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

// CheckHubToken returns an error unless the hub would take token as its token.
func CheckHubToken(token string) error {
	if len(token) < minHubTokenLength || len(token) > maxHubTokenLength || !hubTokenFormat.MatchString(token) {
		return fmt.Errorf("use %d to %d letters, digits and the characters - . _ ~ + /", minHubTokenLength, maxHubTokenLength)
	}
	return nil
}

// bearerToken returns the token of the request, or "".
func bearerToken(r *http.Request) string {
	scheme, token, found := strings.Cut(r.Header.Get("Authorization"), " ")
	if !found || !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return strings.TrimSpace(token)
}

// hasHubToken reports whether the request carries the hub token, and whether
// that token must be changed. When it does not carry it, it answers the
// request itself. A hub without a token refuses every request.
func hasHubToken(w http.ResponseWriter, r *http.Request, tokens HubToken) (ok, mustChange bool) {
	err := hub.ErrUnauthorized
	if token := bearerToken(r); token != "" && tokens != nil {
		mustChange, err = tokens.Verify(r.Context(), token)
	}
	if err == nil {
		return true, mustChange
	}
	if errors.Is(err, hub.ErrUnauthorized) {
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeError(w, http.StatusUnauthorized, "the hub token is missing or wrong")
		return false, false
	}
	logger.L().Error("cannot check the hub token", helpers.Error(err))
	writeError(w, http.StatusInternalServerError, "cannot check the hub token")
	return false, false
}

// requireHubToken serves only the requests that carry the hub token, once
// that token no longer must be changed.
func requireHubToken(tokens HubToken, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ok, mustChange := hasHubToken(w, r, tokens)
		if ok && mustChange {
			writeError(w, http.StatusForbidden, "the hub token must be changed first: PUT /api/v1/token")
			return
		}
		if ok {
			next.ServeHTTP(w, r)
		}
	})
}

// getHubTokenStatus tells the UI whether to ask for the token, to set it, or to change it.
func getHubTokenStatus(tokens HubToken) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		set, mustChange, err := tokens.Status(r.Context())
		if err != nil {
			logger.L().Error("cannot read the hub token", helpers.Error(err))
			writeError(w, http.StatusInternalServerError, "cannot read the hub token")
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"set": set, "mustChange": mustChange})
	}
}

// setHubToken takes the first token from anyone. After that, only a request
// with the current token may change it, even a token that must be changed.
func setHubToken(tokens HubToken) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Token      string `json:"token"`
			MustChange bool   `json:"mustChange"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxTokenBody))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&request); err != nil {
			writeError(w, http.StatusBadRequest, "the body is not a valid token object")
			return
		}
		if err := CheckHubToken(request.Token); err != nil {
			writeError(w, http.StatusBadRequest, "token: "+err.Error())
			return
		}

		err := tokens.SetFirst(r.Context(), request.Token, request.MustChange)
		if errors.Is(err, hub.ErrAlreadyExists) {
			ok, mustChange := hasHubToken(w, r, tokens)
			if !ok {
				return
			}
			if mustChange && request.Token == bearerToken(r) {
				writeError(w, http.StatusBadRequest, "token: the current token must be changed, choose another one")
				return
			}
			err = tokens.Replace(r.Context(), request.Token, request.MustChange)
		}
		if err != nil {
			logger.L().Error("cannot store the hub token", helpers.Error(err))
			writeError(w, http.StatusInternalServerError, "cannot store the hub token")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}
