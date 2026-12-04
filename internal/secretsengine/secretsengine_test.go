//go:build go1.26

package secretsengine

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/docker/cli/cli/config/types"
	seclient "github.com/docker/secrets-engine/client"
	healthv1 "github.com/docker/secrets-engine/client/api/health/v1"
	"github.com/docker/secrets-engine/client/api/health/v1/healthv1rpc"
	resolverv1 "github.com/docker/secrets-engine/client/api/resolver/v1"
	"github.com/docker/secrets-engine/client/api/resolver/v1/resolverv1rpc"
	seconfig "github.com/docker/secrets-engine/client/config"
	"github.com/docker/secrets-engine/client/dockerhub"
	"github.com/docker/secrets-engine/client/realms"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
	"gotest.tools/v3/assert"
)

type fakeEngine struct {
	mux *http.ServeMux

	mu             sync.Mutex
	refuse         bool
	secrets        map[string][]byte
	decision       resolverv1.Decision
	decisionExpiry time.Time
	authorizeCode  string
	hangVersion    bool
	hangAuthorize  bool
	roundTrips     int
	versionCalls   int
	authorizeCalls int
	authorized     []string
	reads          []string
}

func newEngine() *fakeEngine {
	e := &fakeEngine{
		secrets:  map[string][]byte{},
		decision: resolverv1.Decision_DECISION_ALLOW,
		mux:      http.NewServeMux(),
	}
	e.mux.HandleFunc(healthv1rpc.VersionServiceGetVersionProcedure, e.version)
	e.mux.HandleFunc(resolverv1rpc.AuthorizerServiceAuthorizeProcedure, e.authorize)
	e.mux.HandleFunc(resolverv1rpc.ResolverServiceGetSecretsProcedure, e.getSecrets)
	return e
}

func (e *fakeEngine) connect() (seclient.Client, string, error) {
	c, err := seclient.New(seclient.WithHTTPClient(&http.Client{Transport: e}))
	return c, "/run/secrets-engine.sock", err
}

func (e *fakeEngine) RoundTrip(req *http.Request) (*http.Response, error) {
	e.mu.Lock()
	e.roundTrips++
	refuse := e.refuse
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

func (e *fakeEngine) update(f func(e *fakeEngine)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	f(e)
}

func (e *fakeEngine) version(w http.ResponseWriter, r *http.Request) {
	e.mu.Lock()
	e.versionCalls++
	hang := e.hangVersion
	e.mu.Unlock()
	if hang {
		<-r.Context().Done()
		return
	}
	writeProto(w, healthv1.GetVersionResponse_builder{Version: proto.String("v1.0.0")}.Build())
}

func (e *fakeEngine) authorize(w http.ResponseWriter, r *http.Request) {
	req := &resolverv1.AuthorizeRequest{}
	if !readProto(w, r, req) {
		return
	}
	e.mu.Lock()
	e.authorizeCalls++
	e.authorized = append(e.authorized, req.GetPatterns()...)
	hang, code, decision, expiry := e.hangAuthorize, e.authorizeCode, e.decision, e.decisionExpiry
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

func (e *fakeEngine) getSecrets(w http.ResponseWriter, r *http.Request) {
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

func (e *fakeEngine) signIn(t *testing.T, realm, username string, s dockerhub.UserSession) {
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
	e.update(func(e *fakeEngine) {
		e.secrets["docker/auth/metadata/"+realm+"/default"] = profile
		e.secrets[userID] = value
	})
}

func (e *fakeEngine) signInToHub(t *testing.T) {
	t.Helper()
	e.signIn(t, "hub", "hubuser", hubSession("hubuser", hubToken, inAnHour()))
}

func (e *fakeEngine) signInToStaging(t *testing.T) {
	t.Helper()
	e.signIn(t, "hub-staging", "stageuser", hubSession("stageuser", stagingToken, inAnHour()))
}

func (e *fakeEngine) sessionReads(realm string) int {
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

func (e *fakeEngine) requests() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.roundTrips
}

func (e *fakeEngine) calls() (version, authorize int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.versionCalls, e.authorizeCalls
}

func accessToken(subject string) string {
	enc := base64.RawURLEncoding.EncodeToString
	return enc([]byte(`{"alg":"RS256","typ":"JWT"}`)) + "." + enc([]byte(`{"sub":"`+subject+`"}`)) + "." + enc([]byte("signature"))
}

var (
	hubToken     = accessToken("hubuser")
	stagingToken = accessToken("stageuser")
)

func hubSession(username, token string, expiresAt time.Time) dockerhub.UserSession {
	s := dockerhub.UserSession{AccessToken: token}
	s.Claims.Username = username
	if !expiresAt.IsZero() {
		s.Claims.ExpiresAt = &dockerhub.NumericDate{Time: expiresAt}
	}
	return s
}

func inAnHour() time.Time {
	return time.Now().Add(time.Hour)
}

func hubCredentials() types.AuthConfig {
	return types.AuthConfig{Username: "hubuser", Password: hubToken, ServerAddress: "https://index.docker.io/v1/"}
}

func stagingCredentials() types.AuthConfig {
	return types.AuthConfig{Username: "stageuser", Password: stagingToken, ServerAddress: "registry-1-stage.docker.io"}
}

func assertSession(t *testing.T, p *Provider, host string, want types.AuthConfig) {
	t.Helper()
	got, ok := p.AuthConfig(t.Context(), host)
	assert.Assert(t, ok, "no session for %s", host)
	assert.DeepEqual(t, got, want)
}

func assertNoSession(t *testing.T, p *Provider, host string) {
	t.Helper()
	got, ok := p.AuthConfig(t.Context(), host)
	assert.Assert(t, !ok, "unexpected session for %s: %+v", host, got)
}

func TestDockerHubUsesSecretsEngineSession(t *testing.T) {
	t.Parallel()
	for _, host := range []string{"docker.io", "index.docker.io", "registry-1.docker.io", "https://index.docker.io/v1/"} {
		t.Run(host, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				e := newEngine()
				e.signInToHub(t)
				p := newProvider(e.connect)

				assertSession(t, p, host, hubCredentials())
			})
		})
	}
}

func TestOtherRegistriesAreNotLookedUp(t *testing.T) {
	t.Parallel()
	hosts := []string{
		"ghcr.io", "localhost:5000", "registry.example.com", "",
		"registry-1-stage.docker.io.example.com", "example.com/registry-1-stage.docker.io",
		"dhi.io.example.com", "example.com/dhi.io", "registry.dhi.io",
		"docker.io.example.com",
	}
	for _, host := range hosts {
		t.Run(host, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				e := newEngine()
				e.signInToHub(t)
				e.signInToStaging(t)
				p := newProvider(e.connect)

				assertNoSession(t, p, host)
				assert.Equal(t, e.requests(), 0, "the secrets engine must only be contacted for Docker Hub")
			})
		})
	}
}

func TestDHIUsesDockerHubSession(t *testing.T) {
	t.Parallel()
	for _, host := range []string{"dhi.io", "https://dhi.io", "https://dhi.io/"} {
		t.Run(host, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				e := newEngine()
				e.signInToHub(t)
				e.signInToStaging(t)
				p := newProvider(e.connect)

				want := hubCredentials()
				want.ServerAddress = "dhi.io"
				assertSession(t, p, host, want)
				assertSession(t, p, "docker.io", hubCredentials())
				assert.Equal(t, e.sessionReads("hub"), 1, "DHI and Docker Hub share one cached session")
				assert.Equal(t, e.sessionReads("hub-staging"), 0, "the staging session must not be read for DHI")
			})
		})
	}
}

func TestStagingRegistryUsesStagingSession(t *testing.T) {
	t.Parallel()
	for _, host := range []string{"registry-1-stage.docker.io", "https://registry-1-stage.docker.io/"} {
		t.Run(host, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				e := newEngine()
				e.signInToHub(t)
				e.signInToStaging(t)
				p := newProvider(e.connect)

				assertSession(t, p, host, stagingCredentials())
				assert.Equal(t, e.sessionReads("hub"), 0, "the production session must not be read for the staging registry")
			})
		})
	}
}

func TestEnvironmentsDoNotMix(t *testing.T) {
	t.Parallel()
	t.Run("staging session is not used for docker.io", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			e := newEngine()
			e.signInToStaging(t)
			p := newProvider(e.connect)

			assertNoSession(t, p, "docker.io")
			assertSession(t, p, "registry-1-stage.docker.io", stagingCredentials())
		})
	})

	t.Run("production session is not used for the staging registry", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			e := newEngine()
			e.signInToHub(t)
			p := newProvider(e.connect)

			assertNoSession(t, p, "registry-1-stage.docker.io")
			assertSession(t, p, "docker.io", hubCredentials())
		})
	})
}

func TestUsernameFromProfile(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEngine()
		e.signIn(t, "hub", "hubuser", hubSession("", hubToken, inAnHour()))
		p := newProvider(e.connect)

		assertSession(t, p, "docker.io", hubCredentials())
	})
}

func TestNoSessionWithoutAUsableOne(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		setup func(t *testing.T, e *fakeEngine)
	}{
		{name: "nothing listening", setup: func(_ *testing.T, e *fakeEngine) {
			e.update(func(e *fakeEngine) { e.refuse = true })
		}},
		{name: "nobody signed in", setup: func(*testing.T, *fakeEngine) {}},
		{name: "no username", setup: func(t *testing.T, e *fakeEngine) {
			t.Helper()
			e.signIn(t, "hub", "", hubSession("", hubToken, inAnHour()))
		}},
		{name: "expired", setup: func(t *testing.T, e *fakeEngine) {
			t.Helper()
			e.signIn(t, "hub", "hubuser", hubSession("hubuser", hubToken, time.Now().Add(-time.Minute)))
		}},
		{name: "expires within the skew", setup: func(t *testing.T, e *fakeEngine) {
			t.Helper()
			e.signIn(t, "hub", "hubuser", hubSession("hubuser", hubToken, time.Now().Add(sessionExpirySkew/2)))
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				e := newEngine()
				tc.setup(t, e)
				p := newProvider(e.connect)

				assertNoSession(t, p, "docker.io")
				asked := e.requests()
				assertNoSession(t, p, "docker.io")
				assert.Equal(t, e.requests(), asked, "the secrets engine must not be asked again before the retry interval")
			})
		})
	}
}

func TestNoSessionWhenTheClientCannotBeCreated(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		connects := 0
		p := newProvider(func() (seclient.Client, string, error) {
			connects++
			return nil, "", fs.ErrNotExist
		})

		assertNoSession(t, p, "docker.io")
		assertNoSession(t, p, "docker.io")
		assert.Equal(t, connects, 1)
	})
}

func TestRetriesAfterInterval(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEngine()
		p := newProvider(e.connect)

		assertNoSession(t, p, "docker.io")
		e.signInToHub(t)
		time.Sleep(retryInterval - time.Second)
		assertNoSession(t, p, "docker.io")

		time.Sleep(time.Second)
		assertSession(t, p, "docker.io", hubCredentials())
	})
}

func TestReusesSessionUntilExpiry(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		expiresAt := time.Now().Add(10 * time.Minute)
		e := newEngine()
		e.signIn(t, "hub", "hubuser", hubSession("hubuser", hubToken, expiresAt))
		p := newProvider(e.connect)

		assertSession(t, p, "docker.io", hubCredentials())
		time.Sleep(5 * time.Minute)
		assertSession(t, p, "docker.io", hubCredentials())
		assert.Equal(t, e.sessionReads("hub"), 1)

		refreshed := accessToken("refreshed")
		e.signIn(t, "hub", "hubuser", hubSession("hubuser", refreshed, expiresAt.Add(time.Hour)))
		time.Sleep(5*time.Minute - sessionExpirySkew)

		got, ok := p.AuthConfig(t.Context(), "docker.io")
		assert.Assert(t, ok)
		assert.Equal(t, got.Password, refreshed)
		assert.Equal(t, e.sessionReads("hub"), 2)
	})
}

func TestRefetchesSessionWithoutExpiry(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEngine()
		e.signIn(t, "hub", "hubuser", hubSession("hubuser", hubToken, time.Time{}))
		p := newProvider(e.connect)

		assertSession(t, p, "docker.io", hubCredentials())
		time.Sleep(sessionTTL - time.Second)
		assertSession(t, p, "docker.io", hubCredentials())
		assert.Equal(t, e.sessionReads("hub"), 1)

		time.Sleep(time.Second)
		assertSession(t, p, "docker.io", hubCredentials())
		assert.Equal(t, e.sessionReads("hub"), 2)
	})
}

func TestConcurrentLookupsShareOneFetch(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEngine()
		e.signInToHub(t)
		p := newProvider(e.connect)

		const lookups = 20
		results := make([]types.AuthConfig, lookups)
		var wg sync.WaitGroup
		for i := range lookups {
			wg.Go(func() {
				auth, ok := p.AuthConfig(t.Context(), "docker.io")
				assert.Check(t, ok)
				results[i] = auth
			})
		}
		wg.Wait()

		for _, auth := range results {
			assert.DeepEqual(t, auth, hubCredentials())
		}
		_, authorize := e.calls()
		assert.Equal(t, authorize, 1)
		assert.Equal(t, e.sessionReads("hub"), 1)
	})
}

func TestAuthorizesDockerAuthRealm(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEngine()
		e.signInToHub(t)
		p := newProvider(e.connect)

		assertSession(t, p, "docker.io", hubCredentials())

		e.mu.Lock()
		authorized := e.authorized
		e.mu.Unlock()
		assert.Equal(t, len(authorized), 1)
		pattern, err := seclient.ParsePattern(authorized[0])
		assert.NilError(t, err)
		for _, realm := range []seclient.Pattern{
			realms.DockerHubAuthentication,
			realms.DockerHubAuthenticationMetadata,
			realms.DockerHubStagingAuthentication,
			realms.DockerHubStagingAuthenticationMetadata,
		} {
			assert.Assert(t, pattern.Contains(realm), "%s must cover %s", pattern, realm)
		}
	})
}

func TestAuthorizesOnceBeforeReadingSessions(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEngine()
		e.signIn(t, "hub", "hubuser", hubSession("hubuser", hubToken, time.Time{}))
		p := newProvider(e.connect)

		for range 3 {
			assertSession(t, p, "docker.io", hubCredentials())
			time.Sleep(sessionTTL)
		}
		version, authorize := e.calls()
		assert.Equal(t, e.sessionReads("hub"), 3)
		assert.Equal(t, authorize, 1)
		assert.Equal(t, version, 1)
	})
}

func TestDoesNotPromptWhenTheEngineHangs(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEngine()
		e.signInToHub(t)
		e.update(func(e *fakeEngine) { e.hangVersion = true })
		p := newProvider(e.connect)

		start := time.Now()
		assertNoSession(t, p, "docker.io")
		assert.Assert(t, time.Since(start) < authorizeTimeout, "a hung engine must not hold the command for as long as a prompt")
		_, authorize := e.calls()
		assert.Equal(t, authorize, 0, "the prompt must not be shown when the engine does not answer")
		assert.Equal(t, e.sessionReads("hub"), 0)

		start = time.Now()
		assertNoSession(t, p, "docker.io")
		assert.Equal(t, time.Since(start), time.Duration(0), "a second lookup must not wait on the engine again")
	})
}

func TestGivesUpWhenThePromptIsNotAnswered(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEngine()
		e.signInToHub(t)
		e.update(func(e *fakeEngine) { e.hangAuthorize = true })
		p := newProvider(e.connect)

		assertNoSession(t, p, "docker.io")
		assert.Equal(t, e.sessionReads("hub"), 0, "the session must not be read without authorization")

		start := time.Now()
		assertNoSession(t, p, "docker.io")
		assert.Equal(t, time.Since(start), time.Duration(0), "a second lookup must not wait on the prompt again")
		_, authorize := e.calls()
		assert.Equal(t, authorize, 1)
	})
}

func TestStopsWaitingForThePromptWhenCanceled(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEngine()
		e.signInToHub(t)
		e.update(func(e *fakeEngine) { e.hangAuthorize = true })
		p := newProvider(e.connect)

		ctx, cancel := context.WithCancel(t.Context())
		go func() {
			time.Sleep(5 * time.Second)
			cancel()
		}()

		start := time.Now()
		_, ok := p.AuthConfig(ctx, "docker.io")
		assert.Assert(t, !ok)
		assert.Equal(t, time.Since(start), 5*time.Second, "the lookup must stop waiting as soon as the caller cancels")
		assert.Equal(t, e.sessionReads("hub"), 0)
	})
}

func TestAuthorizesAgainAfterDecisionExpires(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEngine()
		e.signIn(t, "hub", "hubuser", hubSession("hubuser", hubToken, time.Time{}))
		e.update(func(e *fakeEngine) { e.decisionExpiry = time.Now().Add(sessionTTL + time.Second) })
		p := newProvider(e.connect)

		assertSession(t, p, "docker.io", hubCredentials())
		time.Sleep(sessionTTL)
		assertSession(t, p, "docker.io", hubCredentials())
		_, authorize := e.calls()
		assert.Equal(t, authorize, 1)

		time.Sleep(sessionTTL)
		assertSession(t, p, "docker.io", hubCredentials())
		version, authorize := e.calls()
		assert.Equal(t, authorize, 2)
		assert.Equal(t, version, 2)
		assert.Equal(t, e.sessionReads("hub"), 3)
	})
}

func TestNoSessionWhenNotAuthorized(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		deny func(e *fakeEngine)
	}{
		{name: "denied", deny: func(e *fakeEngine) { e.decision = resolverv1.Decision_DECISION_DENY }},
		{name: "access denied error", deny: func(e *fakeEngine) { e.authorizeCode = "permission_denied" }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				e := newEngine()
				e.signInToHub(t)
				e.update(tc.deny)
				p := newProvider(e.connect)

				assertNoSession(t, p, "docker.io")
				assertNoSession(t, p, "docker.io")
				version, authorize := e.calls()
				assert.Equal(t, version, 1, "the secrets engine must not be asked again before the retry interval")
				assert.Equal(t, authorize, 1, "the secrets engine must not be asked again before the retry interval")
				assert.Equal(t, e.sessionReads("hub"), 0, "the session must not be read without authorization")
			})
		})
	}
}

func TestPingReportsATimeoutAsTheEngineNotResponding(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newEngine()
		e.update(func(e *fakeEngine) { e.hangVersion = true })
		c, socketPath, err := e.connect()
		assert.NilError(t, err)

		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		err = ping(ctx, c, socketPath)

		assert.ErrorIs(t, err, seclient.ErrSecretsEngineTimeout)
		assert.ErrorIs(t, err, context.DeadlineExceeded)
		assert.ErrorContains(t, err, "secrets engine did not respond in time at "+socketPath)
		assert.Assert(t, isSessionUnavailable(err), err)
	})
}

func useCacheDir(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(dir, "cache"))
	t.Setenv("LOCALAPPDATA", filepath.Join(dir, "cache"))
}

func createFile(t *testing.T, path string) {
	t.Helper()
	assert.NilError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	assert.NilError(t, os.WriteFile(path, nil, 0o600))
}

func TestEngineSocketPrefersDockerDesktop(t *testing.T) {
	useCacheDir(t)
	createFile(t, seconfig.DesktopSocketPath())
	if standalone := seconfig.StandaloneSocketPath(); !strings.HasPrefix(standalone, "@") {
		createFile(t, standalone)
	}

	got, err := engineSocket()
	assert.NilError(t, err)
	assert.Equal(t, got, seconfig.DesktopSocketPath())
}

func TestEngineSocketFallsBackToStandalone(t *testing.T) {
	useCacheDir(t)
	standalone := seconfig.StandaloneSocketPath()
	if !strings.HasPrefix(standalone, "@") {
		createFile(t, standalone)
	}

	got, err := engineSocket()
	assert.NilError(t, err)
	assert.Equal(t, got, standalone)
}

func TestEngineSocketWithoutEngine(t *testing.T) {
	useCacheDir(t)
	if strings.HasPrefix(seconfig.StandaloneSocketPath(), "@") {
		t.Skip("the standalone secrets engine listens on an abstract socket, which cannot be checked without dialing it")
	}

	_, err := engineSocket()
	assert.Assert(t, errors.Is(err, fs.ErrNotExist), err)
	assert.Assert(t, isSessionUnavailable(err))
}

func connectError(reason seclient.ConnectReason) error {
	return &seclient.ConnectError{
		Reason:     reason,
		SocketPath: "/run/secrets-engine.sock",
		Err:        errors.New("dial unix /run/secrets-engine.sock"),
	}
}

func TestIsSessionUnavailable(t *testing.T) {
	t.Parallel()
	for _, err := range []error{
		connectError(seclient.ReasonNotRunning),
		fmt.Errorf("get session: %w", connectError(seclient.ReasonNotRunning)),
		connectError(seclient.ReasonPermissionDenied),
		connectError(seclient.ReasonTimeout),
		connectError(seclient.ReasonUnknown),
		dockerhub.ErrNoSession,
		dockerhub.ErrNoDefaultProfile,
		errSessionExpired,
		fs.ErrNotExist,
		context.Canceled,
	} {
		assert.Assert(t, isSessionUnavailable(err), err)
	}
	for _, err := range []error{
		seclient.ErrAccessDenied,
		errors.New("no username for the session"),
		context.DeadlineExceeded,
	} {
		assert.Assert(t, !isSessionUnavailable(err), err)
	}
}
