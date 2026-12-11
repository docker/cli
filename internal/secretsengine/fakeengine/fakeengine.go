// Package fakeengine provides an in-memory Docker secrets engine for tests.
package fakeengine

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	seclient "github.com/docker/secrets-engine/client"
	healthv1 "github.com/docker/secrets-engine/client/api/health/v1"
	"github.com/docker/secrets-engine/client/api/health/v1/healthv1rpc"
	resolverv1 "github.com/docker/secrets-engine/client/api/resolver/v1"
	"github.com/docker/secrets-engine/client/api/resolver/v1/resolverv1rpc"
	"github.com/docker/secrets-engine/client/dockerhub"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
	"gotest.tools/v3/assert"
)

// Access tokens of the sessions stored by [Engine.SignInToHub] and
// [Engine.SignInToStaging].
var (
	HubToken     = AccessToken("hubuser")
	StagingToken = AccessToken("stageuser")
)

// Engine answers the requests of a secrets engine client in memory. It opens
// no socket and makes no connection.
//
// Change the exported fields through [Engine.Update].
type Engine struct {
	// Refuse fails every request like a socket that nothing listens on.
	Refuse bool
	// Decision is the answer to an Authorize request.
	Decision resolverv1.Decision
	// DecisionExpiry is the expiry sent with Decision, if set.
	DecisionExpiry time.Time
	// AuthorizeCode makes Authorize fail with this error code.
	AuthorizeCode string
	// HangVersion leaves Version requests unanswered.
	HangVersion bool
	// HangAuthorize leaves Authorize requests unanswered.
	HangAuthorize bool

	mux *http.ServeMux

	mu             sync.Mutex
	secrets        map[string][]byte
	roundTrips     int
	versionCalls   int
	authorizeCalls int
	authorized     []string
	reads          []string
}

// New returns an Engine that allows access and holds no session.
func New() *Engine {
	e := &Engine{
		secrets:  map[string][]byte{},
		Decision: resolverv1.Decision_DECISION_ALLOW,
		mux:      http.NewServeMux(),
	}
	e.mux.HandleFunc(healthv1rpc.VersionServiceGetVersionProcedure, e.version)
	e.mux.HandleFunc(resolverv1rpc.AuthorizerServiceAuthorizeProcedure, e.authorize)
	e.mux.HandleFunc(resolverv1rpc.ResolverServiceGetSecretsProcedure, e.getSecrets)
	return e
}

// Client returns a secrets engine client whose requests the Engine answers.
func (e *Engine) Client() seclient.Client {
	c, err := seclient.New(seclient.WithHTTPClient(&http.Client{Transport: roundTripFunc(e.roundTrip)}))
	if err != nil {
		// seclient.New fails only without an HTTP client.
		panic(err)
	}
	return c
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func (e *Engine) roundTrip(req *http.Request) (*http.Response, error) {
	e.mu.Lock()
	e.roundTrips++
	refuse := e.Refuse
	e.mu.Unlock()
	if refuse {
		return nil, &net.OpError{Op: "dial", Net: "unix", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}
	}
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	if err := req.Context().Err(); err != nil {
		return nil, err
	}
	return rec.Result(), nil
}

// Update calls f with the Engine locked.
func (e *Engine) Update(f func(e *Engine)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	f(e)
}

func (e *Engine) version(w http.ResponseWriter, r *http.Request) {
	e.mu.Lock()
	e.versionCalls++
	hang := e.HangVersion
	e.mu.Unlock()
	if hang {
		<-r.Context().Done()
		return
	}
	writeProto(w, healthv1.GetVersionResponse_builder{Version: proto.String("v1.0.0")}.Build())
}

func (e *Engine) authorize(w http.ResponseWriter, r *http.Request) {
	req := &resolverv1.AuthorizeRequest{}
	if !readProto(w, r, req) {
		return
	}
	e.mu.Lock()
	e.authorizeCalls++
	e.authorized = append(e.authorized, req.GetPatterns()...)
	hang, code, decision, expiry := e.HangAuthorize, e.AuthorizeCode, e.Decision, e.DecisionExpiry
	e.mu.Unlock()

	switch {
	case hang:
		<-r.Context().Done()
	case code != "":
		writeError(w, http.StatusForbidden, code)
	default:
		resp := resolverv1.AuthorizeResponse_builder{Decision: &decision}
		if !expiry.IsZero() {
			resp.ExpiresAt = timestamppb.New(expiry)
		}
		writeProto(w, resp.Build())
	}
}

func (e *Engine) getSecrets(w http.ResponseWriter, r *http.Request) {
	req := &resolverv1.GetSecretsRequest{}
	if !readProto(w, r, req) {
		return
	}
	pattern, err := seclient.ParsePattern(req.GetPattern())
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_argument")
		return
	}
	e.mu.Lock()
	e.reads = append(e.reads, req.GetPattern())
	var envelopes []*resolverv1.GetSecretsResponse_Envelope
	for id, value := range e.secrets {
		if pattern.Match(seclient.MustParseID(id)) {
			envelopes = append(envelopes, resolverv1.GetSecretsResponse_Envelope_builder{Id: proto.String(id), Value: value}.Build())
		}
	}
	e.mu.Unlock()
	if len(envelopes) == 0 {
		writeError(w, http.StatusNotFound, "not_found")
		return
	}
	writeProto(w, resolverv1.GetSecretsResponse_builder{Envelopes: envelopes}.Build())
}

func readProto(w http.ResponseWriter, r *http.Request, m proto.Message) bool {
	body, err := io.ReadAll(r.Body)
	if err == nil {
		err = proto.Unmarshal(body, m)
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_argument")
		return false
	}
	return true
}

func writeProto(w http.ResponseWriter, m proto.Message) {
	data, err := proto.Marshal(m)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal")
		return
	}
	w.Header().Set("Content-Type", "application/proto")
	_, _ = w.Write(data)
}

func writeError(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `{"code":%q}`, code)
}

// SignIn stores s as the default session of realm ("hub" or "hub-staging").
// The profile of the session has the given username.
func (e *Engine) SignIn(t *testing.T, realm, username string, s dockerhub.UserSession) {
	t.Helper()
	account := username
	if account == "" {
		account = "account"
	}
	userID := "docker/auth/" + realm + "/" + account
	profile, err := json.Marshal(dockerhub.Profile{UserID: userID, Username: username})
	assert.NilError(t, err)
	value, err := json.Marshal(s)
	assert.NilError(t, err)
	e.Update(func(e *Engine) {
		e.secrets["docker/auth/metadata/"+realm+"/default"] = profile
		e.secrets[userID] = value
	})
}

// SignInToHub stores a Docker Hub session of "hubuser" with [HubToken],
// valid for an hour.
func (e *Engine) SignInToHub(t *testing.T) {
	t.Helper()
	e.SignIn(t, "hub", "hubuser", Session("hubuser", HubToken, time.Now().Add(time.Hour)))
}

// SignInToStaging stores a Docker Hub staging session of "stageuser" with
// [StagingToken], valid for an hour.
func (e *Engine) SignInToStaging(t *testing.T) {
	t.Helper()
	e.SignIn(t, "hub-staging", "stageuser", Session("stageuser", StagingToken, time.Now().Add(time.Hour)))
}

// SessionReads returns the number of session reads received for realm.
func (e *Engine) SessionReads(realm string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	n := 0
	for _, read := range e.reads {
		if strings.HasPrefix(read, "docker/auth/"+realm+"/") {
			n++
		}
	}
	return n
}

// Authorized returns the patterns of the Authorize requests received.
func (e *Engine) Authorized() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.authorized)
}

// Requests returns the number of requests received.
func (e *Engine) Requests() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.roundTrips
}

// Calls returns the number of Version and Authorize requests received.
func (e *Engine) Calls() (version, authorize int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.versionCalls, e.authorizeCalls
}

// AccessToken returns an unsigned JWT for subject.
func AccessToken(subject string) string {
	enc := base64.RawURLEncoding.EncodeToString
	return enc([]byte(`{"alg":"RS256","typ":"JWT"}`)) + "." + enc([]byte(`{"sub":"`+subject+`"}`)) + "." + enc([]byte("signature"))
}

// Session returns a session of username with the given access token. A zero
// expiresAt leaves the session without an expiry.
func Session(username, token string, expiresAt time.Time) dockerhub.UserSession {
	s := dockerhub.UserSession{AccessToken: token}
	s.Claims.Username = username
	if !expiresAt.IsZero() {
		s.Claims.ExpiresAt = &dockerhub.NumericDate{Time: expiresAt}
	}
	return s
}
