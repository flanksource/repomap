package imageupdate

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/go-containerregistry/pkg/authn"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == "docker-credential-fixture" {
		input, err := io.ReadAll(os.Stdin)
		if err != nil || len(os.Args) != 2 || os.Args[1] != "get" || strings.TrimSpace(string(input)) != os.Getenv("REPOMAP_TEST_REGISTRY") {
			os.Exit(1)
		}
		if err := json.NewEncoder(os.Stdout).Encode(map[string]string{"Username": "<token>", "Secret": "fixture-identity-token"}); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestRegistryAuthentication(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Docker registry authentication")
}

func writeDockerConfig(config map[string]any) {
	dir := GinkgoT().TempDir()
	data, err := json.Marshal(config)
	Expect(err).NotTo(HaveOccurred())
	Expect(os.WriteFile(filepath.Join(dir, "config.json"), data, 0o600)).To(Succeed())
	GinkgoT().Setenv("DOCKER_CONFIG", dir)
}

func installDockerHelper(host string) {
	dir := GinkgoT().TempDir()
	executable, err := os.Executable()
	Expect(err).NotTo(HaveOccurred())
	Expect(os.Symlink(executable, filepath.Join(dir, "docker-credential-fixture"))).To(Succeed())
	GinkgoT().Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	GinkgoT().Setenv("REPOMAP_TEST_REGISTRY", host)
}

var _ = Describe("Docker registry authentication", func() {
	DescribeTable("preserves existing Docker login credentials", func(config map[string]any, expected authn.AuthConfig) {
		writeDockerConfig(config)
		client, err := newRemoteRegistryClient(context.Background(), NewContainerImage("registry.example.com/team/app"), NewKeychainResolver())
		Expect(err).NotTo(HaveOccurred())
		credentials, err := client.(*remoteRegistryClient).auth.Authorization()
		Expect(err).NotTo(HaveOccurred())
		Expect(*credentials).To(Equal(expected))
	},
		Entry("identity token", map[string]any{"auths": map[string]any{"registry.example.com": map[string]string{"identitytoken": "fixture-identity-token"}}}, authn.AuthConfig{IdentityToken: "fixture-identity-token"}),
		Entry("registry bearer token", map[string]any{"auths": map[string]any{"registry.example.com": map[string]string{"registrytoken": "fixture-registry-token"}}}, authn.AuthConfig{RegistryToken: "fixture-registry-token"}),
	)

	DescribeTable("uses Docker credential helpers", func(perRegistry bool) {
		installDockerHelper("registry.example.com")
		config := map[string]any{"credsStore": "fixture"}
		if perRegistry {
			config = map[string]any{"credsStore": "missing-fixture", "credHelpers": map[string]string{"registry.example.com": "fixture"}}
		}
		writeDockerConfig(config)
		client, err := newRemoteRegistryClient(context.Background(), NewContainerImage("registry.example.com/team/app"), NewKeychainResolver())
		Expect(err).NotTo(HaveOccurred())
		credentials, err := client.(*remoteRegistryClient).auth.Authorization()
		Expect(err).NotTo(HaveOccurred())
		Expect(credentials.IdentityToken).To(Equal("fixture-identity-token"))
	}, Entry("global store", false), Entry("per-registry helper before global store", true))

	It("exchanges a credential helper identity token when listing a private registry index", func() {
		var registryURL string
		var exchanged atomic.Bool
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/token" {
				if err := r.ParseForm(); err != nil || r.Method != http.MethodPost || r.Form.Get("grant_type") != "refresh_token" || r.Form.Get("refresh_token") != "fixture-identity-token" {
					w.WriteHeader(http.StatusForbidden)
					return
				}
				exchanged.Store(true)
				_, _ = io.WriteString(w, `{"access_token":"fixture-access-token","expires_in":3600}`)
				return
			}
			if r.Header.Get("Authorization") != "Bearer fixture-access-token" {
				w.Header().Set("WWW-Authenticate", `Bearer realm="`+registryURL+`/token",service="fixture-registry"`)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = io.WriteString(w, `{"name":"team/app","tags":["2.0.0"]}`)
		}))
		DeferCleanup(server.Close)
		registryURL = server.URL
		host := strings.TrimPrefix(server.URL, "http://")
		installDockerHelper(host)
		writeDockerConfig(map[string]any{"credHelpers": map[string]string{host: "fixture"}})
		versions, err := NewResolver().Available(context.Background(), UpdateTarget{Kind: TargetImage, CurrentValue: host + "/team/app:1.0.0"})
		Expect(err).NotTo(HaveOccurred())
		Expect(versions).To(Equal([]string{"2.0.0"}))
		Expect(exchanged.Load()).To(BeTrue())
	})

	It("reports a configured missing credential helper instead of using anonymous access", func() {
		writeDockerConfig(map[string]any{"credHelpers": map[string]string{"registry.example.com": "repomap-missing-fixture"}})
		_, err := newRemoteRegistryClient(context.Background(), NewContainerImage("registry.example.com/team/app"), NewKeychainResolver())
		Expect(err).To(MatchError(ContainSubstring("resolve credentials")))
	})

	It("rejects invalid Docker config instead of using anonymous access", func() {
		dir := GinkgoT().TempDir()
		Expect(os.WriteFile(filepath.Join(dir, "config.json"), []byte("{"), 0o600)).To(Succeed())
		GinkgoT().Setenv("DOCKER_CONFIG", dir)
		_, err := newRemoteRegistryClient(context.Background(), NewContainerImage("registry.example.com/team/app"), NewKeychainResolver())
		Expect(err).To(MatchError(ContainSubstring("resolve credentials")))
	})

	It("authenticates tag and digest index lookups with a saved registry token", func() {
		digest := "sha256:" + strings.Repeat("a", 64)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer fixture-registry-token" {
				w.Header().Set("WWW-Authenticate", `Basic realm="registry"`)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			switch r.URL.Path {
			case "/v2/":
				w.WriteHeader(http.StatusOK)
			case "/v2/team/app/tags/list":
				_, _ = io.WriteString(w, `{"name":"team/app","tags":["1.0.0","2.0.0"]}`)
			case "/v2/team/app/manifests/2.0.0":
				w.Header().Set("Docker-Content-Digest", digest)
				w.Header().Set("Content-Type", "application/vnd.oci.image.index.v1+json")
				w.Header().Set("Content-Length", "2")
			default:
				http.NotFound(w, r)
			}
		}))
		DeferCleanup(server.Close)
		host := strings.TrimPrefix(server.URL, "http://")
		writeDockerConfig(map[string]any{"auths": map[string]any{host: map[string]string{"registrytoken": "fixture-registry-token"}}})
		resolver := NewResolver()
		target := UpdateTarget{Kind: TargetImage, CurrentValue: host + "/team/app:1.0.0"}
		versions, err := resolver.Available(context.Background(), target)
		Expect(err).NotTo(HaveOccurred())
		Expect(versions).To(Equal([]string{"2.0.0", "1.0.0"}))
		resolved, err := resolver.ResolveDigest(context.Background(), target, "2.0.0")
		Expect(err).NotTo(HaveOccurred())
		Expect(resolved).To(Equal(digest))
	})

	It("reuses Docker Hub credentials for normalized image names", func() {
		writeDockerConfig(map[string]any{"auths": map[string]any{authn.DefaultAuthKey: map[string]string{"auth": base64.StdEncoding.EncodeToString([]byte("fixture-user:fixture-password"))}}})
		for _, image := range []string{"alpine", "docker.io/library/alpine", "index.docker.io/library/alpine"} {
			client, err := newRemoteRegistryClient(context.Background(), NewContainerImage(image), NewKeychainResolver())
			Expect(err).NotTo(HaveOccurred())
			credentials, err := client.(*remoteRegistryClient).auth.Authorization()
			Expect(err).NotTo(HaveOccurred())
			Expect([]string{credentials.Username, credentials.Password}).To(Equal([]string{"fixture-user", "fixture-password"}))
		}
	})
})
