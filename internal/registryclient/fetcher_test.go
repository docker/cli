package registryclient

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/distribution/reference"
	"github.com/docker/distribution/manifest/manifestlist"
	distributionclient "github.com/docker/distribution/registry/client"
	"github.com/opencontainers/go-digest"
	"gotest.tools/v3/assert"
	is "gotest.tools/v3/assert/cmp"
)

func TestGetManifestTagAndDigest(t *testing.T) {
	const (
		// The tag moved: "latest" now points to a different manifest than
		// the one that was pinned.
		pinned  = `{"schemaVersion":2,"mediaType":"application/vnd.docker.distribution.manifest.list.v2+json","manifests":[]}`
		current = `{"schemaVersion":2,"mediaType":"application/vnd.docker.distribution.manifest.list.v2+json","manifests":[ ]}`
	)
	pinnedDigest := digest.FromString(pinned)
	manifests := map[string]string{
		"latest":              current,
		pinnedDigest.String(): pinned,
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mfst, ok := manifests[strings.TrimPrefix(r.URL.Path, "/v2/test/image/manifests/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", manifestlist.MediaTypeManifestList)
		_, _ = w.Write([]byte(mfst))
	}))
	defer srv.Close()

	name, err := reference.WithName("test/image")
	assert.NilError(t, err)
	repo, err := distributionclient.NewRepository(name, srv.URL, http.DefaultTransport)
	assert.NilError(t, err)

	tests := []struct {
		doc      string
		ref      string
		expected string
	}{
		{doc: "tag", ref: "example.com/test/image:latest", expected: current},
		{doc: "digest", ref: "example.com/test/image@" + pinnedDigest.String(), expected: pinned},
		{doc: "tag that moved, and digest", ref: "example.com/test/image:latest@" + pinnedDigest.String(), expected: pinned},
		{doc: "tag that does not exist, and digest", ref: "example.com/test/image:nosuchtag@" + pinnedDigest.String(), expected: pinned},
	}
	for _, tc := range tests {
		t.Run(tc.doc, func(t *testing.T) {
			ref, err := reference.ParseNormalizedNamed(tc.ref)
			assert.NilError(t, err)
			mfst, err := getManifest(t.Context(), repo, ref)
			assert.NilError(t, err)
			_, payload, err := mfst.Payload()
			assert.NilError(t, err)
			assert.Check(t, is.Equal(string(payload), tc.expected))
		})
	}
}
