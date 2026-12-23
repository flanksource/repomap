package imageupdate

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
)

// CredentialResolver resolves Docker credentials, including identity and registry
// tokens, without reducing credential-helper results to a username/password.
type CredentialResolver interface {
	Resolve(ctx context.Context, host string) (authn.Authenticator, error)
}

// KeychainResolver resolves credentials via go-containerregistry's keychain,
// which reads ~/.docker/config.json and runs credential helpers
// (docker-credential-ecr-login, osxkeychain, ...) exactly like docker/crane.
type KeychainResolver struct {
	keychain authn.Keychain
}

// NewKeychainResolver returns a resolver backed by the default Docker keychain.
func NewKeychainResolver() *KeychainResolver {
	return &KeychainResolver{keychain: authn.DefaultKeychain}
}

// Resolve preserves the keychain's authenticator. Unknown hosts use anonymous access.
func (r *KeychainResolver) Resolve(ctx context.Context, host string) (authn.Authenticator, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	host = registryHost(host)
	if host == "" {
		return authn.Anonymous, nil
	}
	reg, err := name.NewRegistry(host)
	if err != nil {
		return nil, fmt.Errorf("invalid registry host %q: %w", host, err)
	}
	authenticator, err := authn.Resolve(ctx, r.keychain, reg)
	if err != nil {
		return nil, fmt.Errorf("resolve credentials for %q: %w", host, err)
	}
	return authenticator, nil
}

// registryHost normalises a registry reference to a bare host: it strips any
// scheme (oci://, https://) and trailing path so the keychain can key on it.
func registryHost(ref string) string {
	ref = strings.TrimSpace(ref)
	if i := strings.Index(ref, "://"); i >= 0 {
		ref = ref[i+3:]
	}
	if i := strings.Index(ref, "/"); i >= 0 {
		ref = ref[:i]
	}
	return ref
}
