//go:build go1.26

package secretsengine

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/docker/cli/cli/config/credentials"
	"github.com/docker/cli/cli/config/types"
	"github.com/docker/cli/internal/registry"
	seclient "github.com/docker/secrets-engine/client"
	seconfig "github.com/docker/secrets-engine/client/config"
	"github.com/docker/secrets-engine/client/dockerhub"
	"github.com/sirupsen/logrus"
)

const (
	pingTimeout       = time.Second
	authorizeTimeout  = time.Minute
	lookupTimeout     = 5 * time.Second
	sessionTTL        = time.Minute
	sessionExpirySkew = 30 * time.Second
	retryInterval     = time.Minute

	stagingRegistryHost = "registry-1-stage.docker.io"
	dhiRegistryHost     = "dhi.io"
)

var (
	errSessionExpired = errors.New("the Docker Hub session has expired")
	dockerAuthRealm   = seclient.MustParsePattern("docker/auth/**")
)

type connectFunc func() (client seclient.Client, socketPath string, err error)

func engineSocket() (string, error) {
	desktop := seconfig.DesktopSocketPath()
	if _, err := os.Lstat(desktop); !errors.Is(err, fs.ErrNotExist) {
		return desktop, nil
	}
	standalone := seconfig.StandaloneSocketPath()
	if strings.HasPrefix(standalone, "@") {
		return standalone, nil
	}
	if _, err := os.Lstat(standalone); errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	return standalone, nil
}

func connectEngine() (seclient.Client, string, error) {
	socketPath, err := engineSocket()
	if err != nil {
		return nil, "", err
	}
	c, err := seclient.New(seclient.WithSocketPath(socketPath))
	if err != nil {
		return nil, "", err
	}
	return c, socketPath, nil
}

func ping(ctx context.Context, c seclient.Client, socketPath string) error {
	_, err := c.Version(ctx)
	if err == nil {
		return nil
	}
	if _, ok := errors.AsType[*seclient.ConnectError](err); ok {
		return err
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return &seclient.ConnectError{Reason: seclient.ReasonTimeout, SocketPath: socketPath, Err: err}
	}
	return err
}

type Provider struct {
	hub     *session
	staging *session
}

type options struct {
	client seclient.Client
}

// Option configures a [Provider].
type Option func(*options)

// WithClient makes the Provider use c instead of connecting to the socket of a
// secrets engine.
func WithClient(c seclient.Client) Option {
	return func(o *options) {
		o.client = c
	}
}

func New(opts ...Option) *Provider {
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	connect := connectFunc(connectEngine)
	if o.client != nil {
		connect = useClient(o.client)
	}
	return newProvider(connect)
}

// useClient returns c. It returns no socket path, because the Provider did not
// choose the socket that c connects to.
func useClient(c seclient.Client) connectFunc {
	return func() (seclient.Client, string, error) {
		return c, "", nil
	}
}

func newProvider(connect connectFunc) *Provider {
	return &Provider{
		hub:     &session{name: "Docker Hub", connect: connect},
		staging: &session{name: "Docker Hub staging", connect: connect, hubOpts: []dockerhub.Option{dockerhub.Staging()}},
	}
}

func (p *Provider) AuthConfig(ctx context.Context, registryHostname string) (types.AuthConfig, bool) {
	s, serverAddress := p.sessionFor(registryHostname)
	if s == nil {
		return types.AuthConfig{}, false
	}
	auth, ok := s.auth(ctx)
	if !ok {
		return types.AuthConfig{}, false
	}
	auth.ServerAddress = serverAddress
	return auth, true
}

func (p *Provider) sessionFor(registryHostname string) (*session, string) {
	switch credentials.ConvertToHostname(registryHostname) {
	case registry.IndexName, registry.IndexHostname, registry.DefaultRegistryHost:
		return p.hub, registry.IndexServer
	case dhiRegistryHost:
		return p.hub, dhiRegistryHost
	case stagingRegistryHost:
		return p.staging, stagingRegistryHost
	default:
		return nil, ""
	}
}

type session struct {
	name    string
	hubOpts []dockerhub.Option
	connect connectFunc

	mu              sync.Mutex
	client          seclient.Client
	socketPath      string
	authorized      bool
	authorizedUntil time.Time
	retryAt         time.Time
	cached          *types.AuthConfig
	validUntil      time.Time
}

func (s *session) auth(ctx context.Context) (types.AuthConfig, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()
	if now.Before(s.retryAt) {
		return types.AuthConfig{}, false
	}
	if s.cached != nil && now.Before(s.validUntil) {
		return *s.cached, true
	}
	auth, validUntil, err := s.fetch(ctx)
	if err != nil {
		s.retryAt = time.Now().Add(retryInterval)
		s.cached = nil
		logFallback(s.name, err)
		return types.AuthConfig{}, false
	}
	logrus.Debugf("using the %s session of %q from the secrets engine", s.name, auth.Username)
	s.cached, s.validUntil = &auth, validUntil
	return auth, true
}

func (s *session) authorize(ctx context.Context) error {
	if s.authorized && (s.authorizedUntil.IsZero() || time.Now().Before(s.authorizedUntil)) {
		return nil
	}
	s.authorized, s.authorizedUntil = false, time.Time{}

	pingCtx, cancelPing := context.WithTimeout(ctx, pingTimeout)
	err := ping(pingCtx, s.client, s.socketPath)
	cancelPing()
	if err != nil {
		return fmt.Errorf("checking the secrets engine: %w", err)
	}

	authorizeCtx, cancel := context.WithTimeout(ctx, authorizeTimeout)
	defer cancel()

	resp, err := s.client.Authorize(authorizeCtx, dockerAuthRealm)
	if err != nil {
		return fmt.Errorf("authorizing access to the session: %w", err)
	}
	if !resp.Allow {
		return seclient.ErrAccessDenied
	}
	s.authorized, s.authorizedUntil = true, resp.Expiry
	return nil
}

func (s *session) fetch(ctx context.Context) (types.AuthConfig, time.Time, error) {
	if s.client == nil {
		client, socketPath, err := s.connect()
		if err != nil {
			return types.AuthConfig{}, time.Time{}, err
		}
		s.client, s.socketPath = client, socketPath
	}

	if err := s.authorize(ctx); err != nil {
		return types.AuthConfig{}, time.Time{}, err
	}

	lookupCtx, cancel := context.WithTimeout(ctx, lookupTimeout)
	defer cancel()

	hub := s.client.HubAuth(s.hubOpts...)
	userSession, err := hub.GetDefaultSession(lookupCtx)
	if err != nil {
		return types.AuthConfig{}, time.Time{}, err
	}

	username := userSession.Claims.Username
	if username == "" {
		profile, err := hub.GetDefaultProfile(lookupCtx)
		if err != nil {
			return types.AuthConfig{}, time.Time{}, fmt.Errorf("resolving the Docker Hub username: %w", err)
		}
		username = profile.Username
	}
	if username == "" {
		return types.AuthConfig{}, time.Time{}, errors.New("no username for the session")
	}

	now := time.Now()
	validUntil := now.Add(sessionTTL)
	if exp := userSession.Claims.ExpiresAt; exp != nil {
		validUntil = exp.Add(-sessionExpirySkew)
		if !now.Before(validUntil) {
			return types.AuthConfig{}, time.Time{}, errSessionExpired
		}
	}

	return types.AuthConfig{
		Username: username,
		Password: userSession.AccessToken,
	}, validUntil, nil
}

func logFallback(name string, err error) {
	if isSessionUnavailable(err) {
		logrus.Debugf("no %s session available from the secrets engine, using Docker CLI credentials: %v", name, err)
		return
	}
	logrus.Warnf("could not use the %s session from the secrets engine, using Docker CLI credentials instead: %v", name, err)
}

func isSessionUnavailable(err error) bool {
	if _, ok := errors.AsType[*seclient.ConnectError](err); ok {
		return true
	}
	return errors.Is(err, fs.ErrNotExist) ||
		errors.Is(err, context.Canceled) ||
		errors.Is(err, dockerhub.ErrNoSession) ||
		errors.Is(err, errSessionExpired)
}
